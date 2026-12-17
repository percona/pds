package service

import (
	"strconv"
	"strings"

	"github.com/percona/pds/adapter/internal/client/sixta"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

// The Connect tools of the daily digest besides the health check, which is the
// health read's own call, and the arguments each reads. An argument is named
// after the output of sixtainputs it carries, so the text a collector made goes
// to Sixta unchanged, and every call also names the engine. The tool and
// argument names are the control plane's reading of Sixta's guide and change
// here and in sixta_health.go and nowhere else.
const (
	sixtaToolAnalyzeWorkload = "sixta_analyze_workload"
	sixtaToolReviewIndexes   = "sixta_review_indexes"
	sixtaToolDetectNPlusOne  = "sixta_detect_n_plus_one"
)

// SixtaQuietStatementCalls is the fewest statement calls a database must have
// in its statement statistics to be worth a digest. Below it the database is
// quiet and nothing is sent, which is Sixta's own rule for a read worth making.
const SixtaQuietStatementCalls = 300

// sixtaDigestInputs is the outputs each call of the digest besides the health
// check reads. An output the collector did not return, or could not collect, is
// left out of the call.
var sixtaDigestInputs = []struct {
	tool    string
	outputs []string
}{
	{sixtaToolAnalyzeWorkload, []string{sixtainputs.OutputStatementStats}},
	{sixtaToolReviewIndexes, []string{
		sixtainputs.OutputStatementStats, sixtainputs.OutputCatalogDDL, sixtainputs.OutputTableStats,
	}},
	{sixtaToolDetectNPlusOne, []string{sixtainputs.OutputStatementStats}},
}

// SixtaDigestCalls is the plan of the daily read: the health check with the
// table statistics, the workload, the index review and the N+1 detection, whose
// findings the pipeline merges into one read. It returns no calls, which skips
// the read, for a database whose statement statistics were not collected, such
// as a PostgreSQL database without pg_stat_statements, and for a quiet one.
// It reads only the inputs it is given.
func SixtaDigestCalls(in *sixtainputs.Inputs) []sixta.ToolCall {
	if in == nil || sixtaStatementCalls(in) < SixtaQuietStatementCalls {
		return nil
	}

	calls := make([]sixta.ToolCall, 0, len(sixtaDigestInputs)+1)
	for _, health := range SixtaHealthCalls(in) {
		for _, name := range []string{sixtainputs.OutputTableStats, sixtainputs.OutputInnoDBStatus} {
			if text, ok := sixtaOutput(in, name); ok {
				health.Arguments[name] = text
			}
		}
		calls = append(calls, health)
	}
	for _, plan := range sixtaDigestInputs {
		args := map[string]any{sixtaArgEngine: in.Engine}
		for _, name := range plan.outputs {
			if text, ok := sixtaOutput(in, name); ok {
				args[name] = text
			}
		}
		calls = append(calls, sixta.ToolCall{Name: plan.tool, Arguments: args})
	}

	return calls
}

// sixtaStatementCalls adds up the calls column of the collected statement
// statistics. It is zero when the statistics were not collected, or have no
// such column, so a database whose traffic cannot be seen is read as quiet.
// Statistics that lost rows to a size cap, or to the retry a too large payload
// earns, are not quiet: they were too big to send, and the rows that were cut
// only add to the total.
func sixtaStatementCalls(in *sixtainputs.Inputs) int {
	var out sixtainputs.Output
	for _, o := range in.Outputs {
		if o.Name == sixtainputs.OutputStatementStats && o.Status == sixtainputs.StatusOK {
			out = o
		}
	}
	if out.Name == "" {
		return 0
	}
	if out.Truncated {
		return SixtaQuietStatementCalls
	}

	lines := strings.Split(out.Text, "\n")
	column := -1
	for i, name := range strings.Split(lines[0], "\t") {
		if name == "calls" {
			column = i
		}
	}
	if column < 0 {
		return 0
	}

	total := 0
	for _, line := range lines[1:] {
		fields := strings.Split(line, "\t")
		if column >= len(fields) {
			continue
		}
		if n, err := strconv.Atoi(fields[column]); err == nil {
			total += n
		}
	}

	return total
}
