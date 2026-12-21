package kube_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/percona/pds/adapter/internal/client/kube"
	"github.com/percona/pds/adapter/internal/platform"
)

func node(name, cpu, memory string, labels map[string]string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
		Status: corev1.NodeStatus{Allocatable: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse(cpu),
			corev1.ResourceMemory: resource.MustParse(memory),
		}},
	}
}

func requests(cpu, memory string) corev1.ResourceRequirements {
	list := corev1.ResourceList{}
	if cpu != "" {
		list[corev1.ResourceCPU] = resource.MustParse(cpu)
	}
	if memory != "" {
		list[corev1.ResourceMemory] = resource.MustParse(memory)
	}

	return corev1.ResourceRequirements{Requests: list}
}

func podOn(name, nodeName string, phase corev1.PodPhase, containers ...corev1.ResourceRequirements) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "pds"},
		Spec:       corev1.PodSpec{NodeName: nodeName},
		Status:     corev1.PodStatus{Phase: phase},
	}
	for _, c := range containers {
		pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: "c", Resources: c})
	}

	return pod
}

var awsLabels = map[string]string{
	"node.kubernetes.io/instance-type": "m6i.xlarge",
	"topology.kubernetes.io/region":    "eu-west-1",
}

func TestNodeCapacityReportsTypeRegionAndAllocatableOfEachNode(t *testing.T) {
	client := kube.New(clientfake.NewClientset(
		node("b", "3920m", "14Gi", awsLabels),
		node("a", "3920m", "14Gi", awsLabels),
	))

	got, err := client.NodeCapacity(t.Context())

	require.NoError(t, err)
	want := platform.NodeCapacity{
		InstanceType: "m6i.xlarge", Region: "eu-west-1",
		AllocatableCPUMillis: 3920, AllocatableMemoryBytes: 14 << 30,
	}
	assert.Equal(t, []platform.NodeCapacity{want, want}, got)
}

func TestNodeCapacityLeavesTheLabelsEmptyOnANodeWithoutThem(t *testing.T) {
	client := kube.New(clientfake.NewClientset(node("kind-worker", "8", "16Gi", nil)))

	got, err := client.NodeCapacity(t.Context())

	require.NoError(t, err)
	assert.Equal(t, []platform.NodeCapacity{{AllocatableCPUMillis: 8000, AllocatableMemoryBytes: 16 << 30}}, got)
}

func TestNodeCapacityOrdersNodesByName(t *testing.T) {
	small := map[string]string{"node.kubernetes.io/instance-type": "m6i.large"}
	client := kube.New(clientfake.NewClientset(
		node("z-node", "8", "16Gi", awsLabels),
		node("a-node", "2", "8Gi", small),
	))

	got, err := client.NodeCapacity(t.Context())

	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "m6i.large", got[0].InstanceType)
	assert.Equal(t, "m6i.xlarge", got[1].InstanceType)
}

func TestNodeCapacitySumsTheRequestsOfThePodsOnEachNode(t *testing.T) {
	client := kube.New(clientfake.NewClientset(
		node("a", "4", "16Gi", awsLabels),
		node("b", "4", "16Gi", awsLabels),
		podOn("one", "a", corev1.PodRunning, requests("500m", "1Gi"), requests("250m", "512Mi")),
		podOn("two", "a", corev1.PodPending, requests("1", "")),
		podOn("three", "b", corev1.PodRunning, requests("", "2Gi")),
	))

	got, err := client.NodeCapacity(t.Context())

	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, int64(1750), got[0].RequestedCPUMillis)
	assert.Equal(t, int64(1536<<20), got[0].RequestedMemoryBytes)
	assert.Equal(t, int64(0), got[1].RequestedCPUMillis)
	assert.Equal(t, int64(2<<30), got[1].RequestedMemoryBytes)
}

func TestNodeCapacityCountsTheLargerOfInitAndAppContainersAndPodOverhead(t *testing.T) {
	pod := podOn("init", "a", corev1.PodRunning, requests("500m", "1Gi"))
	pod.Spec.InitContainers = []corev1.Container{
		{Name: "big", Resources: requests("2", "256Mi")},
		{Name: "small", Resources: requests("100m", "128Mi")},
	}
	pod.Spec.Overhead = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")}
	client := kube.New(clientfake.NewClientset(node("a", "4", "16Gi", awsLabels), pod))

	got, err := client.NodeCapacity(t.Context())

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, int64(2100), got[0].RequestedCPUMillis, "the init container's 2 CPU outweighs the app's 500m, plus 100m overhead")
	assert.Equal(t, int64(1<<30), got[0].RequestedMemoryBytes, "the app's 1Gi outweighs the init container's 256Mi")
}

func TestNodeCapacityIgnoresPodsThatHoldNoRoom(t *testing.T) {
	client := kube.New(clientfake.NewClientset(
		node("a", "4", "16Gi", awsLabels),
		podOn("done", "a", corev1.PodSucceeded, requests("1", "1Gi")),
		podOn("failed", "a", corev1.PodFailed, requests("1", "1Gi")),
		podOn("unscheduled", "", corev1.PodPending, requests("1", "1Gi")),
		podOn("elsewhere", "gone", corev1.PodRunning, requests("1", "1Gi")),
	))

	got, err := client.NodeCapacity(t.Context())

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Zero(t, got[0].RequestedCPUMillis)
	assert.Zero(t, got[0].RequestedMemoryBytes)
}

func TestNodeCapacityCountsASidecarWithTheContainersNotAsAnInitContainer(t *testing.T) {
	always := corev1.ContainerRestartPolicyAlways
	pod := podOn("sidecar", "a", corev1.PodRunning, requests("500m", "1Gi"))
	pod.Spec.InitContainers = []corev1.Container{{Name: "proxy", RestartPolicy: &always, Resources: requests("250m", "256Mi")}}
	client := kube.New(clientfake.NewClientset(node("a", "4", "16Gi", awsLabels), pod))

	got, err := client.NodeCapacity(t.Context())

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, int64(750), got[0].RequestedCPUMillis)
	assert.Equal(t, int64(1280<<20), got[0].RequestedMemoryBytes)
}

func TestNodeCapacityReadsEveryPageOfPods(t *testing.T) {
	clientset := clientfake.NewClientset(node("a", "4", "16Gi", awsLabels))
	pages := 0
	clientset.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		pages++
		list := &corev1.PodList{Items: []corev1.Pod{*podOn("p", "a", corev1.PodRunning, requests("1", "1Gi"))}}
		if pages == 1 {
			list.Continue = "next"
		}

		return true, list, nil
	})

	got, err := kube.New(clientset).NodeCapacity(t.Context())

	require.NoError(t, err)
	assert.Equal(t, 2, pages)
	assert.Equal(t, int64(2000), got[0].RequestedCPUMillis)
}

func TestNodeCapacityOfAnEnvironmentWithNoNodesIsEmptyNotNil(t *testing.T) {
	got, err := kube.New(clientfake.NewClientset()).NodeCapacity(t.Context())

	require.NoError(t, err)
	assert.NotNil(t, got)
	assert.Empty(t, got)
}

func TestNodeCapacityWithoutKubernetesAccessIsUnavailable(t *testing.T) {
	_, err := (*kube.Client)(nil).NodeCapacity(t.Context())

	assert.ErrorIs(t, err, platform.ErrUnavailable)
}
