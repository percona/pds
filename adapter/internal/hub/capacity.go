package hub

import (
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/percona/pds/adapter/internal/platform"
)

// EnvironmentCapacity is what an environment's agent last read of its nodes,
// and when it read it. An environment whose agent does not report capacity has
// none, which is not the same as one with no nodes: Nodes is then an empty list
// and the report is still there.
type EnvironmentCapacity struct {
	At    time.Time               `json:"at"`
	Nodes []platform.NodeCapacity `json:"nodes"`
}

// boundedCapacity is the report as the hub keeps it. The agent's body is
// trusted no further than its environment: a negative figure becomes zero, and
// a label value Kubernetes would refuse is dropped, so nothing the console
// shows or sums can be made up of garbage.
func boundedCapacity(in *EnvironmentCapacity) *EnvironmentCapacity {
	if in == nil {
		return nil
	}
	out := &EnvironmentCapacity{At: in.At, Nodes: make([]platform.NodeCapacity, 0, len(in.Nodes))}
	for _, node := range in.Nodes {
		node.AllocatableCPUMillis = max(node.AllocatableCPUMillis, 0)
		node.AllocatableMemoryBytes = max(node.AllocatableMemoryBytes, 0)
		node.RequestedCPUMillis = max(node.RequestedCPUMillis, 0)
		node.RequestedMemoryBytes = max(node.RequestedMemoryBytes, 0)
		if len(validation.IsValidLabelValue(node.InstanceType)) > 0 {
			node.InstanceType = ""
		}
		if len(validation.IsValidLabelValue(node.Region)) > 0 {
			node.Region = ""
		}
		out.Nodes = append(out.Nodes, node)
	}

	return out
}
