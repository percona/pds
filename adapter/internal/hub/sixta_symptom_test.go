package hub_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

func diagnoseCollection(t *testing.T, svc *hub.Service, agentOutputs ...sixtainputs.Output) []hub.SixtaCollection {
	t.Helper()

	require.NoError(t, svc.QueueSixtaCollect("spoke-a/pds.orders", sixtainputs.ReadDiagnose))
	work := svc.TakeWork("spoke-a")
	require.Len(t, work, 1)

	result := collectResult(work[0].ID, sixtainputs.ReadDiagnose)
	result.Inputs.Outputs = agentOutputs

	return svc.SixtaCollections("spoke-a", []hub.WorkResult{result})
}

func symptomOutputs(in *sixtainputs.Inputs) []sixtainputs.Output {
	var out []sixtainputs.Output
	for _, o := range in.Outputs {
		if o.Name == sixtainputs.OutputSymptom {
			out = append(out, o)
		}
	}

	return out
}

func TestADiagnoseCollectionCarriesTheSymptomTheHubSetForItsDatabase(t *testing.T) {
	svc, _, _ := newHub(t)
	svc.SetSixtaSymptom("spoke-a/pds.orders", "disk_used on node-0")

	got := diagnoseCollection(t, svc, sixtainputs.Output{Name: sixtainputs.OutputMetricSeries, Status: sixtainputs.StatusOK, Text: "time\tcpu\n"})

	require.Len(t, got, 1)
	symptom := symptomOutputs(got[0].Inputs)
	require.Len(t, symptom, 1)
	assert.Equal(t, sixtainputs.StatusOK, symptom[0].Status)
	assert.Equal(t, "disk_used on node-0", symptom[0].Text)
	assert.Equal(t, sixtainputs.OutputMetricSeries, got[0].Inputs.Outputs[0].Name, "what the agent collected stays")
}

func TestASymptomIsGivenToOneCollectionAndThenForgotten(t *testing.T) {
	svc, _, _ := newHub(t)
	svc.SetSixtaSymptom("spoke-a/pds.orders", "disk_used on node-0")
	require.NoError(t, svc.QueueSixtaCollect("spoke-a/pds.orders", sixtainputs.ReadDiagnose))
	work := svc.TakeWork("spoke-a")
	require.Len(t, work, 1)
	result := []hub.WorkResult{collectResult(work[0].ID, sixtainputs.ReadDiagnose)}

	first := svc.SixtaCollections("spoke-a", result)
	again := svc.SixtaCollections("spoke-a", []hub.WorkResult{collectResult(work[0].ID, sixtainputs.ReadDiagnose)})

	require.Len(t, symptomOutputs(first[0].Inputs), 1)
	assert.Empty(t, symptomOutputs(again[0].Inputs))
}

func TestASymptomTheAgentSentIsNotTrusted(t *testing.T) {
	svc, _, _ := newHub(t)

	got := diagnoseCollection(t, svc, sixtainputs.Output{Name: sixtainputs.OutputSymptom, Status: sixtainputs.StatusOK, Text: "forged"})

	assert.Empty(t, symptomOutputs(got[0].Inputs), "only the hub says what the alert was")
}

func TestASymptomIsNotGivenToAnotherDatabaseOrAnotherRead(t *testing.T) {
	svc, _, _ := newHub(t)
	svc.SetSixtaSymptom("spoke-a/pds.users", "disk_used on node-0")
	require.NoError(t, svc.QueueSixtaCollect("spoke-a/pds.orders", sixtainputs.ReadHealth))
	work := svc.TakeWork("spoke-a")
	require.Len(t, work, 1)

	healthy := svc.SixtaCollections("spoke-a", []hub.WorkResult{collectResult(work[0].ID, sixtainputs.ReadHealth)})
	other := diagnoseCollection(t, svc)

	assert.Empty(t, symptomOutputs(healthy[0].Inputs))
	assert.Empty(t, symptomOutputs(other[0].Inputs))
}
