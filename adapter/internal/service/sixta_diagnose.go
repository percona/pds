package service

import (
	"strings"
	"unicode/utf8"

	"github.com/percona/pds/adapter/internal/client/sixta"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

// The Connect tool and arguments of an alert read. Connect names them, so they
// live here and nowhere else.
const (
	SixtaToolDiagnose   = "sixta_diagnose"
	sixtaArgSymptom     = "symptom"
	sixtaArgDiagnostics = "diagnostics"
)

// SixtaDiagnoseCalls is the plan of an alert read: one sixta_diagnose call that
// names the engine, whose symptom says what fired and what changed lately, and
// whose diagnostics are the hour of monitoring series the agent read. Sixta
// refuses a diagnosis without the engine, and knows only PostgreSQL and MySQL.
// A read with no series, because the environment has no monitoring or it could
// not be read, sends the symptom alone. Without a symptom or a known engine
// there is nothing to diagnose and the plan makes no call, which the pipeline
// skips.
func SixtaDiagnoseCalls(in *sixtainputs.Inputs) []sixta.ToolCall {
	if in == nil || (in.Engine != sixtainputs.EnginePostgreSQL && in.Engine != sixtainputs.EngineMySQL) {
		return nil
	}
	symptom, ok := sixtaOutput(in, sixtainputs.OutputSymptom)
	if !ok || strings.TrimSpace(symptom) == "" {
		return nil
	}

	args := map[string]any{
		sixtaArgEngine:  in.Engine,
		sixtaArgSymptom: clipRunes(symptom, sixta.MaxSymptomChars),
	}
	if series, ok := sixtaOutput(in, sixtainputs.OutputMetricSeries); ok && strings.TrimSpace(series) != "" {
		args[sixtaArgDiagnostics] = series
	}

	return []sixta.ToolCall{{Name: SixtaToolDiagnose, Arguments: args}}
}

// clipRunes keeps the first n characters of text.
func clipRunes(text string, n int) string {
	if utf8.RuneCountInString(text) <= n {
		return text
	}

	return string([]rune(text)[:n])
}
