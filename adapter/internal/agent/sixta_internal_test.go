package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

func inputsResult(id, text string) hub.WorkResult {
	return hub.WorkResult{ID: id, Inputs: &sixtainputs.Inputs{
		Engine: "postgresql", Read: sixtainputs.ReadDigest,
		Outputs: []sixtainputs.Output{{Name: sixtainputs.OutputCatalogDDL, Status: sixtainputs.StatusOK, Text: text}},
	}}
}

// JSON writes <, > and & as six bytes each, so text that fits the inputs' own
// limit can be several times that on the wire.
func TestAResultThatCanNeverFitABeatIsSentAsATooLargeErrorSoTheHubLetsGoOfItsItem(t *testing.T) {
	huge := inputsResult("wrk_big", strings.Repeat("<", sixtainputs.MaxInputsBytes))
	body, err := json.Marshal(huge)
	require.NoError(t, err)
	require.Greater(t, len(body), maxBeatBytes, "the fixture is over the beat on the wire though it is within the inputs' limit")
	small := inputsResult("wrk_small", "CREATE TABLE a ();")

	send, held := fitResults(hub.Heartbeat{Environment: "spoke-a"}, []hub.WorkResult{huge, small})

	require.Len(t, send, 2)
	assert.Equal(t, "wrk_big", send[0].ID)
	assert.Nil(t, send[0].Inputs, "the inputs do not ride")
	assert.Equal(t, "the collected inputs were too large to send", send[0].Error)
	assert.Equal(t, "wrk_small", send[1].ID)
	assert.NotNil(t, send[1].Inputs)
	assert.Empty(t, held, "nothing waits for a beat it can never ride")
}

func TestAResultThatFitsAnEmptyBeatButNotThisOneWaits(t *testing.T) {
	text := strings.Repeat("x", sixtainputs.MaxInputsBytes)
	results := []hub.WorkResult{inputsResult("wrk_1", text), inputsResult("wrk_2", text), inputsResult("wrk_3", text), inputsResult("wrk_4", text)}

	send, held := fitResults(hub.Heartbeat{Environment: "spoke-a"}, results)

	assert.NotEmpty(t, send)
	require.NotEmpty(t, held, "four results of 256 KiB are more than one beat holds")
	for _, result := range append(send, held...) {
		assert.Empty(t, result.Error)
		assert.NotNil(t, result.Inputs)
	}
	assert.Len(t, send, len(results)-len(held))
}

func TestAHeldResultCollectedAgainIsHeldOnce(t *testing.T) {
	first := inputsResult("wrk_1", "first")
	again := inputsResult("wrk_1", "again")
	other := hub.WorkResult{ID: "wrk_2", Error: "the database could not be reached"}

	got := withoutRepeats([]hub.WorkResult{first, other, again, other})

	require.Len(t, got, 2)
	assert.Equal(t, "wrk_1", got[0].ID)
	assert.Equal(t, "first", got[0].Inputs.Outputs[0].Text, "the first answer to an item is the one kept")
	assert.Equal(t, "wrk_2", got[1].ID)
}
