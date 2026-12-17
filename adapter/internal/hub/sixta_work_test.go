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

func TestTwoReadsOfOneDatabaseAreTwoItems(t *testing.T) {
	q := hub.NewWorkQueue()

	require.NoError(t, q.Push("spoke-a", hub.Work{Kind: hub.WorkSixtaCollect, Database: "pds.orders", Read: sixtainputs.ReadHealth}))
	require.NoError(t, q.Push("spoke-a", hub.Work{Kind: hub.WorkSixtaCollect, Database: "pds.orders", Read: sixtainputs.ReadDigest}))
	require.NoError(t, q.Push("spoke-a", hub.Work{Kind: hub.WorkSixtaCollect, Database: "pds.orders", Read: sixtainputs.ReadDigest}))

	items := q.Take("spoke-a")
	require.Len(t, items, 2, "the same read of the same database is queued once")
	assert.Equal(t, sixtainputs.ReadHealth, items[0].Read)
	assert.Equal(t, sixtainputs.ReadDigest, items[1].Read)
}

func TestTheReadSurvivesTheQueueAndTheWire(t *testing.T) {
	raw, err := json.Marshal(hub.Work{ID: "wrk_1", Kind: hub.WorkSixtaCollect, Database: "pds.orders", Read: sixtainputs.ReadDigest})
	require.NoError(t, err)

	var back hub.Work
	require.NoError(t, json.Unmarshal(raw, &back))

	assert.Equal(t, hub.WorkSixtaCollect, back.Kind)
	assert.Equal(t, sixtainputs.ReadDigest, back.Read)
}

func TestAResultCarriesItsInputsAndAcknowledgesItsItem(t *testing.T) {
	q := hub.NewWorkQueue()
	require.NoError(t, q.Push("spoke-a", hub.Work{ID: "wrk_1", Kind: hub.WorkSixtaCollect, Database: "pds.orders", Read: sixtainputs.ReadHealth}))
	q.Take("spoke-a")

	raw, err := json.Marshal(hub.WorkResult{ID: "wrk_1", Inputs: &sixtainputs.Inputs{Engine: "postgresql", Read: sixtainputs.ReadHealth}})
	require.NoError(t, err)
	var result hub.WorkResult
	require.NoError(t, json.Unmarshal(raw, &result))
	require.NotNil(t, result.Inputs)
	assert.Equal(t, "postgresql", result.Inputs.Engine)

	require.NoError(t, q.Ack("spoke-a", []hub.WorkResult{result}))
	assert.Zero(t, q.Pending("spoke-a"))
}

// The inventory keeps the last beat in memory and in its row. Inputs can hold
// 256 KB of a customer's schema and statement shapes, which that snapshot is no
// place for.
func TestTheInventoryDoesNotKeepSixtaInputs(t *testing.T) {
	inv := hub.NewInventory(90 * time.Second)
	inv.Register("spoke-a", "pds")

	inv.ApplyHeartbeat(hub.Heartbeat{
		Environment: "spoke-a", Namespace: "pds", At: time.Now(),
		Results: []hub.WorkResult{
			{ID: "wrk_1", Inputs: &sixtainputs.Inputs{Engine: "postgresql", Outputs: []sixtainputs.Output{{Name: "catalog_ddl", Text: "CREATE TABLE a ();"}}}},
			{ID: "wrk_2", Error: "the database could not be reached"},
		},
	})

	snapshot, ok := inv.Snapshot("spoke-a")
	require.True(t, ok)
	require.Len(t, snapshot.Results, 2)
	assert.Nil(t, snapshot.Results[0].Inputs)
	assert.Equal(t, "the database could not be reached", snapshot.Results[1].Error, "the rest of a result is kept")
}

func TestQueueSixtaCollectAsksTheEnvironmentOnceForEachRead(t *testing.T) {
	svc, _, _ := newHub(t)

	require.NoError(t, svc.QueueSixtaCollect("spoke-a/pds.orders", sixtainputs.ReadDigest))
	require.NoError(t, svc.QueueSixtaCollect("spoke-a/pds.orders", sixtainputs.ReadDigest))
	require.NoError(t, svc.QueueSixtaCollect("spoke-a/pds.orders", sixtainputs.ReadHealth))

	work := svc.TakeWork("spoke-a")
	require.Len(t, work, 2)
	for _, item := range work {
		assert.Equal(t, hub.WorkSixtaCollect, item.Kind)
		assert.Equal(t, "pds.orders", item.Database, "the agent finds the instance by namespace.name")
	}
	assert.Equal(t, sixtainputs.ReadDigest, work[0].Read)
	assert.Equal(t, sixtainputs.ReadHealth, work[1].Read)
}

func TestQueueSixtaCollectRefusesAnIdWithNoEnvironmentAndAReadNobodyKnows(t *testing.T) {
	svc, _, _ := newHub(t)

	require.Error(t, svc.QueueSixtaCollect("pds.orders", sixtainputs.ReadHealth))
	require.Error(t, svc.QueueSixtaCollect("spoke-a/pds.orders", sixtainputs.Read("investigate")))
	assert.Empty(t, svc.TakeWork("spoke-a"))
}

func collectResult(id string, read sixtainputs.Read) hub.WorkResult {
	return hub.WorkResult{ID: id, Inputs: &sixtainputs.Inputs{Engine: "postgresql", Read: read}}
}

func TestSixtaCollectionsNamesTheDatabaseAndReadFromTheQueuedItem(t *testing.T) {
	svc, _, _ := newHub(t)
	require.NoError(t, svc.QueueSixtaCollect("spoke-a/pds.orders", sixtainputs.ReadDigest))
	work := svc.TakeWork("spoke-a")
	require.Len(t, work, 1)

	got := svc.SixtaCollections("spoke-a", []hub.WorkResult{collectResult(work[0].ID, sixtainputs.ReadDigest)})

	require.Len(t, got, 1)
	assert.Equal(t, "spoke-a/pds.orders", got[0].DatabaseID)
	assert.Equal(t, sixtainputs.ReadDigest, got[0].Read)
	assert.Equal(t, "postgresql", got[0].Inputs.Engine)
}

func TestSixtaCollectionsTrustsTheQueueAndNotTheAgentsAnswer(t *testing.T) {
	svc, _, _ := newHub(t)
	require.NoError(t, svc.QueueSixtaCollect("spoke-a/pds.orders", sixtainputs.ReadDigest))
	require.NoError(t, svc.QueueSixtaCollect("spoke-a/pds.users", sixtainputs.ReadHealth))
	work := svc.TakeWork("spoke-a")
	require.Len(t, work, 2)

	failed := collectResult(work[1].ID, sixtainputs.ReadHealth)
	failed.Error = "the database could not be reached"
	results := []hub.WorkResult{
		collectResult(work[0].ID, sixtainputs.ReadHealth), // not the read that was asked for
		failed, // the agent said it failed
		collectResult("wrk_unknown", sixtainputs.ReadDigest), // never queued here
		{ID: work[0].ID}, // no inputs
	}

	assert.Empty(t, svc.SixtaCollections("spoke-a", results))
	assert.Empty(t, svc.SixtaCollections("spoke-b", []hub.WorkResult{collectResult(work[0].ID, sixtainputs.ReadDigest)}),
		"another environment's queue is not searched")
}

func TestSixtaCollectionsIgnoresAnItemOfAnotherKind(t *testing.T) {
	svc, _, inv := newHub(t)
	inv.ApplyHeartbeat(hub.Heartbeat{
		Environment: "spoke-a", Namespace: "pds", At: time.Date(2026, 9, 8, 12, 0, 0, 0, time.UTC),
		Instances: []engine.Instance{{ID: "spoke-a/pds.orders", Name: "orders", Namespace: "pds", Environment: "spoke-a"}},
	})
	_, err := svc.Backup(t.Context(), "spoke-a/pds.orders")
	require.NoError(t, err)
	work := svc.TakeWork("spoke-a")
	require.Len(t, work, 1)

	assert.Empty(t, svc.SixtaCollections("spoke-a", []hub.WorkResult{collectResult(work[0].ID, sixtainputs.ReadHealth)}))
}

func TestSixtaCollectionsTakesEachItemOnceWhenTheSameResultArrivesTwice(t *testing.T) {
	svc, _, _ := newHub(t)
	require.NoError(t, svc.QueueSixtaCollect("spoke-a/pds.orders", sixtainputs.ReadDigest))
	work := svc.TakeWork("spoke-a")
	require.Len(t, work, 1)
	result := collectResult(work[0].ID, sixtainputs.ReadDigest)

	got := svc.SixtaCollections("spoke-a", []hub.WorkResult{result, result, result})

	assert.Len(t, got, 1, "an agent that sends one item's result three times is read once")
}
