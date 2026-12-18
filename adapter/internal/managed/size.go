package managed

import (
	"errors"
	"fmt"
	"slices"

	"github.com/percona/pds/adapter/internal/store"
)

// The node counts a managed environment may have. The template refuses fewer
// than three because it keeps a database's members on different nodes.
const (
	MinNodeCount = 3
	MaxNodeCount = 12
)

// NodeTypes are the instance types a person may choose for the node group. All
// are amd64, because monitoring only runs there.
var NodeTypes = []string{
	"m6i.large", "m6i.xlarge", "m6i.2xlarge", "t3.xlarge", "t3.2xlarge", "m7i-flex.xlarge", "m7i-flex.2xlarge", "r7i.xlarge",
}

// CapacityTypes are the capacity types of the node group, spelled as EKS spells
// them. Spot nodes cost less and AWS may take them back at any time.
var CapacityTypes = []string{store.CapacityOnDemand, store.CapacitySpot}

// vcpusPerNode is what each of NodeTypes takes from the account's Standard vCPU
// quota per node, the On-Demand one or the Spot one by capacity type.
var vcpusPerNode = map[string]int{
	"m6i.large": 2, "m6i.xlarge": 4, "m6i.2xlarge": 8, "t3.xlarge": 4, "t3.2xlarge": 8,
	"m7i-flex.xlarge": 4, "m7i-flex.2xlarge": 8, "r7i.xlarge": 4,
}

// VCPUsPerNode is the vCPUs one node of the type has, and false for a type
// PDS does not offer.
func VCPUsPerNode(nodeType string) (int, bool) {
	vcpus, ok := vcpusPerNode[nodeType]

	return vcpus, ok
}

// What a create refuses about the size beyond ErrInvalid.
var (
	// ErrNodeType means the node type is not one of NodeTypes.
	ErrNodeType = errors.New("the node type is not one PDS offers")
	// ErrNodeCount means the node count is outside MinNodeCount to MaxNodeCount.
	ErrNodeCount = errors.New("the node count is outside the supported range")
	// ErrCapacityType means the capacity type is not one of CapacityTypes.
	ErrCapacityType = errors.New("the capacity type is not one PDS offers")
	// ErrOfferingUnknown means AWS did not say whether the region offers the
	// node type, so the create cannot tell whether the stack would build.
	ErrOfferingUnknown = errors.New("AWS did not say whether the region offers the node type")
)

// NotOfferedError means the region does not offer the node type to the account.
type NotOfferedError struct {
	NodeType string
	Region   string
}

func (e *NotOfferedError) Error() string {
	return fmt.Sprintf("the region %s does not offer the node type %s", e.Region, e.NodeType)
}

// size is the node group a create records: the chosen values, or the default
// for what was left out.
type size struct {
	nodeType     string
	count        int
	capacityType string
	// typeNamed says the person named the node type. Only a named type is put to AWS.
	typeNamed bool
}

// sizeOf checks the shape of the size in a request and fills what it leaves
// out with the template's default. It calls nothing.
func sizeOf(in CreateInput) (size, error) {
	out := size{nodeType: store.DefaultNodeType, count: store.DefaultNodeCount, capacityType: store.DefaultCapacityType}
	if in.NodeType != "" {
		if !slices.Contains(NodeTypes, in.NodeType) {
			return size{}, fmt.Errorf("%w: %q", ErrNodeType, in.NodeType)
		}
		out.nodeType, out.typeNamed = in.NodeType, true
	}
	if in.NodeCount != nil {
		if *in.NodeCount < MinNodeCount || *in.NodeCount > MaxNodeCount {
			return size{}, fmt.Errorf("%w: %d", ErrNodeCount, *in.NodeCount)
		}
		out.count = *in.NodeCount
	}
	if in.CapacityType != "" {
		if !slices.Contains(CapacityTypes, in.CapacityType) {
			return size{}, fmt.Errorf("%w: %q", ErrCapacityType, in.CapacityType)
		}
		out.capacityType = in.CapacityType
	}

	return out, nil
}
