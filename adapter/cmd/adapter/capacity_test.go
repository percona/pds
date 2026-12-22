package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientfake "k8s.io/client-go/kubernetes/fake"

	"github.com/percona/pds/adapter/internal/agent"
	"github.com/percona/pds/adapter/internal/client/kube"
	"github.com/percona/pds/adapter/internal/config"
	"github.com/percona/pds/adapter/internal/platform"
)

// An agent with Kubernetes access reports its environment's nodes.
func TestAnAgentWithKubernetesAccessReadsItsEnvironmentsNodes(t *testing.T) {
	nodes := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Labels: map[string]string{"node.kubernetes.io/instance-type": "m6i.xlarge"}},
		Status: corev1.NodeStatus{Allocatable: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("3920m"),
			corev1.ResourceMemory: resource.MustParse("14Gi"),
		}},
	}

	opts, err := environmentOptions(t.Context(), config.Config{}, nil, kube.New(clientfake.NewClientset(nodes)), testLogger(), agent.Options{})

	require.NoError(t, err)
	require.NotNil(t, opts.Capacity)
	got, err := opts.Capacity(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []platform.NodeCapacity{{InstanceType: "m6i.xlarge", AllocatableCPUMillis: 3920, AllocatableMemoryBytes: 14 << 30}}, got)
}
