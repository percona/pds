package hub_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

func TestSixtaCollectionsCarriesTheSizeTheHubKnowsForTheDatabase(t *testing.T) {
	svc, _, inv := newHub(t)
	inv.ApplyHeartbeat(hub.Heartbeat{
		Environment: "spoke-a", Namespace: "pds", At: time.Date(2026, 9, 8, 12, 0, 0, 0, time.UTC),
		Instances: []engine.Instance{
			{ID: "spoke-a/pds.orders", Name: "orders", Namespace: "pds", Environment: "spoke-a", Sizing: engine.Sizing{Members: 3, CPUCores: 2, MemoryGB: 8}},
			{ID: "spoke-a/pds.users", Name: "users", Namespace: "pds", Environment: "spoke-a", Sizing: engine.Sizing{Members: 1, CPUCores: 1, MemoryGB: 2}},
		},
	})
	require.NoError(t, svc.QueueSixtaCollect("spoke-a/pds.orders", sixtainputs.ReadHealth))
	work := svc.TakeWork("spoke-a")
	require.Len(t, work, 1)

	got := svc.SixtaCollections("spoke-a", []hub.WorkResult{collectResult(work[0].ID, sixtainputs.ReadHealth)})

	require.Len(t, got, 1)
	assert.Equal(t, sixtainputs.Sizing{Members: 3, CPUCores: 2, MemoryGB: 8}, got[0].Inputs.Sizing)
}

func TestSixtaCollectionsLeavesTheSizeEmptyForADatabaseTheHubDoesNotList(t *testing.T) {
	svc, _, _ := newHub(t)
	require.NoError(t, svc.QueueSixtaCollect("spoke-a/pds.orders", sixtainputs.ReadHealth))
	work := svc.TakeWork("spoke-a")

	got := svc.SixtaCollections("spoke-a", []hub.WorkResult{collectResult(work[0].ID, sixtainputs.ReadHealth)})

	require.Len(t, got, 1)
	assert.Equal(t, sixtainputs.Sizing{}, got[0].Inputs.Sizing)
}

// The size is the hub's to say. An agent that sends one is not believed.
func TestTheSizeOfAnInputsEnvelopeNeverComesFromTheWire(t *testing.T) {
	var in sixtainputs.Inputs

	require.NoError(t, json.Unmarshal([]byte(`{"engine":"postgresql","read":"health","sizing":{"Members":9,"CPUCores":64,"MemoryGB":512}}`), &in))

	assert.Equal(t, sixtainputs.Sizing{}, in.Sizing)
}
