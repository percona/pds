package hub_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
