package hub_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/platform"
)

var capacityAt = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

func xlarge() platform.NodeCapacity {
	return platform.NodeCapacity{
		InstanceType: "m6i.xlarge", Region: "eu-west-1",
		AllocatableCPUMillis: 3920, AllocatableMemoryBytes: 14 << 30,
		RequestedCPUMillis: 1200, RequestedMemoryBytes: 3 << 30,
	}
}

func TestAnEnvironmentCarriesTheCapacityItsLastBeatReported(t *testing.T) {
	inv := hub.NewInventory(time.Minute)
	inv.ApplyHeartbeat(hub.Heartbeat{
		Environment: "eks-prod", Namespace: "pds", At: capacityAt,
		Capacity: &hub.EnvironmentCapacity{At: capacityAt, Nodes: []platform.NodeCapacity{xlarge(), xlarge()}},
	})

	got, ok := inv.Get("eks-prod", capacityAt)

	require.True(t, ok)
	require.NotNil(t, got.Capacity)
	assert.Equal(t, capacityAt, got.Capacity.At)
	assert.Equal(t, []platform.NodeCapacity{xlarge(), xlarge()}, got.Capacity.Nodes)
}

func TestAnEnvironmentWhoseAgentReportsNoCapacityHasNone(t *testing.T) {
	inv := hub.NewInventory(time.Minute)
	inv.ApplyHeartbeat(hub.Heartbeat{Environment: "eks-prod", Namespace: "pds", At: capacityAt})

	got, ok := inv.Get("eks-prod", capacityAt)

	require.True(t, ok)
	assert.Nil(t, got.Capacity, "an agent that predates the report leaves it unknown, not empty")
}

func TestANewerBeatReplacesTheCapacityAndOneWithoutItClearsIt(t *testing.T) {
	inv := hub.NewInventory(time.Minute)
	beat := func(capacity *hub.EnvironmentCapacity) {
		inv.ApplyHeartbeat(hub.Heartbeat{Environment: "eks-prod", Namespace: "pds", At: capacityAt, Capacity: capacity})
	}
	beat(&hub.EnvironmentCapacity{At: capacityAt, Nodes: []platform.NodeCapacity{xlarge()}})
	beat(&hub.EnvironmentCapacity{At: capacityAt.Add(time.Minute), Nodes: []platform.NodeCapacity{xlarge(), xlarge(), xlarge()}})

	got, _ := inv.Get("eks-prod", capacityAt)
	require.NotNil(t, got.Capacity)
	assert.Len(t, got.Capacity.Nodes, 3)

	beat(nil)
	got, _ = inv.Get("eks-prod", capacityAt)
	assert.Nil(t, got.Capacity)
}

func TestAReportOfNoNodesIsKeptAsEmptyNotAsUnknown(t *testing.T) {
	inv := hub.NewInventory(time.Minute)
	inv.ApplyHeartbeat(hub.Heartbeat{
		Environment: "eks-prod", Namespace: "pds", At: capacityAt,
		Capacity: &hub.EnvironmentCapacity{At: capacityAt},
	})

	got, _ := inv.Get("eks-prod", capacityAt)

	require.NotNil(t, got.Capacity)
	assert.NotNil(t, got.Capacity.Nodes, "it serializes as an empty list, not null")
	assert.Empty(t, got.Capacity.Nodes)
}

func TestCapacityTheAgentSendsIsBoundedBeforeItIsKept(t *testing.T) {
	odd := xlarge()
	odd.InstanceType = strings.Repeat("x", 64)
	odd.Region = "eu west"
	odd.AllocatableCPUMillis = -1
	odd.RequestedMemoryBytes = -5
	inv := hub.NewInventory(time.Minute)
	inv.ApplyHeartbeat(hub.Heartbeat{
		Environment: "eks-prod", Namespace: "pds", At: capacityAt,
		Capacity: &hub.EnvironmentCapacity{At: capacityAt, Nodes: []platform.NodeCapacity{odd}},
	})

	got, _ := inv.Get("eks-prod", capacityAt)

	require.NotNil(t, got.Capacity)
	require.Len(t, got.Capacity.Nodes, 1)
	node := got.Capacity.Nodes[0]
	assert.Empty(t, node.InstanceType, "a label value Kubernetes would refuse is not kept")
	assert.Empty(t, node.Region)
	assert.Zero(t, node.AllocatableCPUMillis)
	assert.Zero(t, node.RequestedMemoryBytes)
	assert.Equal(t, xlarge().AllocatableMemoryBytes, node.AllocatableMemoryBytes)
}

func TestTheCapacityAnEnvironmentReportedSurvivesARestart(t *testing.T) {
	persists := objectPersists()
	inv := hub.NewInventory(time.Minute)
	inv.SetPersist(persists.Inventory)
	inv.ApplyHeartbeat(hub.Heartbeat{
		Environment: "eks-prod", Namespace: "pds", At: capacityAt,
		Capacity: &hub.EnvironmentCapacity{At: capacityAt, Nodes: []platform.NodeCapacity{xlarge()}},
	})

	restarted := hub.NewInventory(time.Minute)
	restarted.SetPersist(persists.Inventory)
	require.NoError(t, restarted.Load(t.Context()))

	got, ok := restarted.Get("eks-prod", capacityAt)
	require.True(t, ok)
	require.NotNil(t, got.Capacity)
	assert.Equal(t, []platform.NodeCapacity{xlarge()}, got.Capacity.Nodes)
}
