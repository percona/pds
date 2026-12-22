package kube

import (
	"context"
	"fmt"
	"sort"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/percona/pds/adapter/internal/platform"
)

const (
	labelInstanceType = "node.kubernetes.io/instance-type"
	labelRegion       = "topology.kubernetes.io/region"

	// podPage is how many pods one list call asks for, so a large cluster is
	// read in pieces rather than as one response.
	podPage = 500
	// livePods leaves out pods that finished. They hold no room on a node, and
	// a busy cluster keeps many of them around.
	livePods = "status.phase!=Succeeded,status.phase!=Failed"
)

// NodeCapacity reads every node's instance type, region and allocatable CPU
// and memory, and the CPU and memory the pods scheduled on it request. Nodes
// come back ordered by name. A node without the labels reports them empty. A
// pod that is not scheduled yet, or that finished, requests nothing here.
func (c *Client) NodeCapacity(ctx context.Context) ([]platform.NodeCapacity, error) {
	if err := c.available(); err != nil {
		return nil, err
	}

	nodes, err := c.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	requested, err := c.requestedByNode(ctx)
	if err != nil {
		return nil, err
	}

	sort.Slice(nodes.Items, func(i, j int) bool { return nodes.Items[i].Name < nodes.Items[j].Name })
	out := make([]platform.NodeCapacity, 0, len(nodes.Items))
	for _, item := range nodes.Items {
		used := requested[item.Name]
		out = append(out, platform.NodeCapacity{
			InstanceType:           item.Labels[labelInstanceType],
			Region:                 item.Labels[labelRegion],
			AllocatableCPUMillis:   item.Status.Allocatable.Cpu().MilliValue(),
			AllocatableMemoryBytes: item.Status.Allocatable.Memory().Value(),
			RequestedCPUMillis:     used.cpuMillis,
			RequestedMemoryBytes:   used.memoryBytes,
		})
	}

	return out, nil
}

type requestedResources struct {
	cpuMillis   int64
	memoryBytes int64
}

func (c *Client) requestedByNode(ctx context.Context) (map[string]requestedResources, error) {
	out := map[string]requestedResources{}
	options := metav1.ListOptions{FieldSelector: livePods, Limit: podPage}
	for {
		pods, err := c.clientset.CoreV1().Pods(metav1.NamespaceAll).List(ctx, options)
		if err != nil {
			return nil, fmt.Errorf("list pods: %w", err)
		}
		for i := range pods.Items {
			pod := &pods.Items[i]
			if pod.Spec.NodeName == "" || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
				continue
			}
			cpu, memory := podRequests(pod)
			total := out[pod.Spec.NodeName]
			total.cpuMillis += cpu
			total.memoryBytes += memory
			out[pod.Spec.NodeName] = total
		}
		if pods.Continue == "" {
			return out, nil
		}
		options.Continue = pods.Continue
	}
}

// podRequests is what the scheduler holds back for a pod: the larger of its
// containers' requests together and its biggest init container's, plus the
// pod's overhead. A sidecar, an init container that keeps running, counts with
// the containers.
func podRequests(pod *corev1.Pod) (cpuMillis, memoryBytes int64) {
	for _, container := range pod.Spec.Containers {
		cpuMillis += container.Resources.Requests.Cpu().MilliValue()
		memoryBytes += container.Resources.Requests.Memory().Value()
	}
	var initCPU, initMemory int64
	for _, container := range pod.Spec.InitContainers {
		cpu := container.Resources.Requests.Cpu().MilliValue()
		memory := container.Resources.Requests.Memory().Value()
		if container.RestartPolicy != nil && *container.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			cpuMillis += cpu
			memoryBytes += memory

			continue
		}
		initCPU = max(initCPU, cpu)
		initMemory = max(initMemory, memory)
	}

	return max(cpuMillis, initCPU) + pod.Spec.Overhead.Cpu().MilliValue(),
		max(memoryBytes, initMemory) + pod.Spec.Overhead.Memory().Value()
}
