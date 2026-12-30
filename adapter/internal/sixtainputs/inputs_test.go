package sixtainputs

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func rows(n, width int) string {
	var b strings.Builder
	b.WriteString("header\n")
	for range n {
		b.WriteString(strings.Repeat("x", width-1))
		b.WriteByte('\n')
	}

	return b.String()
}

func TestAnOutputOverItsCapKeepsWholeRowsAndSaysSo(t *testing.T) {
	in := Inputs{Outputs: []Output{{Name: OutputStatementStats, Status: StatusOK, Text: rows(300, 1024)}}}

	in.Cap()

	out := in.Outputs[0]
	assert.True(t, out.Truncated)
	assert.LessOrEqual(t, len(out.Text), MaxOutputBytes)
	assert.True(t, strings.HasSuffix(out.Text, "\n"), "the cut falls on a row boundary")
	assert.True(t, strings.HasPrefix(out.Text, "header\n"), "the header row survives")
}

func TestOutputsTogetherStayWithinTheResultCap(t *testing.T) {
	in := Inputs{Outputs: []Output{
		{Name: OutputSettings, Status: StatusOK, Text: rows(150, 1024)},
		{Name: OutputTableStats, Status: StatusOK, Text: rows(150, 1024)},
		{Name: OutputCatalogDDL, Status: StatusOK, Text: rows(150, 1024)},
	}}

	in.Cap()

	total := 0
	for _, out := range in.Outputs {
		total += len(out.Text)
	}
	assert.LessOrEqual(t, total, MaxInputsBytes)
	assert.False(t, in.Outputs[0].Truncated, "an output that fits is left alone")
	assert.True(t, in.Outputs[1].Truncated)
	assert.True(t, in.Outputs[2].Truncated)
}

func TestAnOutputWithinItsCapIsUntouched(t *testing.T) {
	in := Inputs{Outputs: []Output{{Name: OutputSettings, Status: StatusOK, Text: "name\tsetting\nfsync\ton\n"}}}

	in.Cap()

	assert.False(t, in.Outputs[0].Truncated)
	assert.Equal(t, "name\tsetting\nfsync\ton\n", in.Outputs[0].Text)
}

func TestAnOutputWithNoWholeRowWithinTheCapIsEmptied(t *testing.T) {
	in := Inputs{Outputs: []Output{{Name: OutputCatalogDDL, Status: StatusOK, Text: strings.Repeat("x", MaxOutputBytes+1)}}}

	in.Cap()

	assert.Empty(t, in.Outputs[0].Text)
	assert.True(t, in.Outputs[0].Truncated)
}

func TestHalveKeepsTheFirstWholeRowsOfEachOutputAndSaysSo(t *testing.T) {
	in := Inputs{Outputs: []Output{
		{Name: OutputStatementStats, Status: StatusOK, Text: rows(100, 100)},
		{Name: OutputSettings, Status: StatusUnavailable, Reason: "not installed"},
	}}
	before := len(in.Outputs[0].Text)

	in.Halve()

	out := in.Outputs[0]
	assert.True(t, out.Truncated)
	assert.LessOrEqual(t, len(out.Text), before/2)
	assert.Greater(t, len(out.Text), before/4)
	assert.True(t, strings.HasSuffix(out.Text, "\n"), "the cut falls on a row boundary")
	assert.True(t, strings.HasPrefix(out.Text, "header\n"), "the header row survives")
	assert.False(t, in.Outputs[1].Truncated, "an output with no text has nothing to cut")
}

func TestHalveLeavesAnOutputWithOneRowWhole(t *testing.T) {
	in := Inputs{Outputs: []Output{{Name: OutputSettings, Status: StatusOK, Text: "header\n"}}}

	in.Halve()

	assert.Equal(t, "header\n", in.Outputs[0].Text)
	assert.False(t, in.Outputs[0].Truncated)
}

func TestOnlyTheThreeReadsAreValid(t *testing.T) {
	for _, read := range []Read{ReadHealth, ReadDigest, ReadDiagnose} {
		assert.True(t, read.Valid(), read)
	}
	assert.False(t, Read("").Valid())
	assert.False(t, Read("investigate").Valid())
}

func TestTheEnvelopeKeepsItsWireNames(t *testing.T) {
	raw, err := json.Marshal(Inputs{
		Engine: "postgresql", Read: ReadHealth,
		Outputs: []Output{{Name: OutputSettings, Status: StatusOK, Text: "a\n"}},
	})
	require.NoError(t, err)

	var generic map[string]any
	require.NoError(t, json.Unmarshal(raw, &generic))
	assert.ElementsMatch(t, []string{"engine", "read", "at", "outputs"}, keys(generic))
	output := generic["outputs"].([]any)[0].(map[string]any)
	assert.ElementsMatch(t, []string{"name", "status", "text"}, keys(output))
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}
