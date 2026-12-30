package service_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/client/sixta"
	"github.com/percona/pds/adapter/internal/client/sixta/sixtatest"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

// statements is a statement_stats output whose calls add up to total.
func statements(total int) sixtainputs.Output {
	half := total / 2

	return sixtainputs.Output{
		Name: sixtainputs.OutputStatementStats, Status: sixtainputs.StatusOK,
		Text: fmt.Sprintf("queryid\tcalls\ttotal_ms\tquery\n1\t%d\t9.5\tSELECT 1\n2\t%d\t4.5\tSELECT 2\n", half, total-half),
	}
}

func digestOkOutput(name string) sixtainputs.Output {
	return sixtainputs.Output{Name: name, Status: sixtainputs.StatusOK, Text: "header\n" + name + "-row\n"}
}

func digestInputs(engine string, outputs ...sixtainputs.Output) *sixtainputs.Inputs {
	return &sixtainputs.Inputs{Engine: engine, Read: sixtainputs.ReadDigest, Outputs: outputs}
}

func busyPostgreSQL() *sixtainputs.Inputs {
	return digestInputs(sixtainputs.EnginePostgreSQL,
		digestOkOutput(sixtainputs.OutputSettings),
		sixtainputs.Output{Name: sixtainputs.OutputTransactionIDAge, Status: sixtainputs.StatusOK, Text: "max_age\n123456\n"},
		digestOkOutput(sixtainputs.OutputTableStats), statements(service.SixtaQuietStatementCalls*10), digestOkOutput(sixtainputs.OutputCatalogDDL))
}

func digestToolNames(calls []sixta.ToolCall) []string {
	names := make([]string, 0, len(calls))
	for _, call := range calls {
		names = append(names, call.Name)
	}

	return names
}

func TestSixtaDigestCallsMakesTheFourCallsOfTheDigest(t *testing.T) {
	calls := service.SixtaDigestCalls(busyPostgreSQL())

	require.Equal(t, []string{
		"sixta_health_check", "sixta_analyze_workload", "sixta_review_indexes", "sixta_detect_n_plus_one",
	}, digestToolNames(calls))
	assert.NotContains(t, digestToolNames(calls), "sixta_analyze_query", "the digest never reads a query shape on its own")
}

func TestSixtaDigestCallsSendEachToolTheOutputsItReads(t *testing.T) {
	calls := service.SixtaDigestCalls(busyPostgreSQL())
	byTool := map[string]map[string]any{}
	for _, call := range calls {
		byTool[call.Name] = call.Arguments
	}

	keys := func(tool string) []string {
		var out []string
		for key := range byTool[tool] {
			out = append(out, key)
		}

		return out
	}
	assert.ElementsMatch(t, []string{"engine", "workload", "settings", "table_stats", "transaction_id_age"}, keys("sixta_health_check"),
		"the health read's own call, with the table statistics")
	assert.Equal(t, int64(123456), byTool["sixta_health_check"]["transaction_id_age"])
	assert.ElementsMatch(t, []string{"engine", "statement_stats"}, keys("sixta_analyze_workload"))
	assert.ElementsMatch(t, []string{"engine", "statement_stats", "catalog_ddl", "table_stats"}, keys("sixta_review_indexes"))
	assert.ElementsMatch(t, []string{"engine", "statement_stats"}, keys("sixta_detect_n_plus_one"))
	assert.Equal(t, "postgresql", byTool["sixta_health_check"]["engine"])
	assert.Equal(t, "table_stats-row", strings.Fields(byTool["sixta_health_check"]["table_stats"].(string))[1])
}

func TestSixtaDigestCallsSendMySQLItsOwnHealthOutput(t *testing.T) {
	in := digestInputs(sixtainputs.EngineMySQL,
		digestOkOutput(sixtainputs.OutputSettings), digestOkOutput(sixtainputs.OutputInnoDBStatus), digestOkOutput(sixtainputs.OutputTableStats),
		statements(service.SixtaQuietStatementCalls), digestOkOutput(sixtainputs.OutputCatalogDDL))

	calls := service.SixtaDigestCalls(in)

	require.Len(t, calls, 4)
	assert.Contains(t, calls[0].Arguments, "innodb_status")
	assert.NotContains(t, calls[0].Arguments, "transaction_id_age")
	assert.Equal(t, "mysql", calls[0].Arguments["engine"])
}

func TestSixtaDigestCallsLeaveOutWhatWasNotCollected(t *testing.T) {
	in := digestInputs(sixtainputs.EnginePostgreSQL, digestOkOutput(sixtainputs.OutputSettings), statements(service.SixtaQuietStatementCalls))
	in.Outputs = append(in.Outputs, sixtainputs.Output{Name: sixtainputs.OutputTableStats, Status: sixtainputs.StatusError, Reason: "failed"})

	calls := service.SixtaDigestCalls(in)

	require.Len(t, calls, 4)
	assert.NotContains(t, calls[0].Arguments, "table_stats", "an output that failed is not sent as empty text")
	assert.NotContains(t, calls[2].Arguments, "catalog_ddl")
}

func TestSixtaDigestCallsSkipADatabaseWithoutStatementStatistics(t *testing.T) {
	cases := map[string]sixtainputs.Output{
		"extension missing": {
			Name: sixtainputs.OutputStatementStats, Status: sixtainputs.StatusUnavailable,
			Reason: "the pg_stat_statements extension is not installed in this database",
		},
		"query failed": {Name: sixtainputs.OutputStatementStats, Status: sixtainputs.StatusError, Reason: "the query failed"},
	}
	for name, out := range cases {
		t.Run(name, func(t *testing.T) {
			in := digestInputs(sixtainputs.EnginePostgreSQL, digestOkOutput(sixtainputs.OutputSettings), out)

			assert.Empty(t, service.SixtaDigestCalls(in))
		})
	}
	t.Run("no statement output", func(t *testing.T) {
		assert.Empty(t, service.SixtaDigestCalls(digestInputs(sixtainputs.EnginePostgreSQL, digestOkOutput(sixtainputs.OutputSettings))))
	})
}

func TestSixtaDigestCallsSkipAQuietDatabase(t *testing.T) {
	quiet := service.SixtaQuietStatementCalls - 1

	assert.Empty(t, service.SixtaDigestCalls(digestInputs(sixtainputs.EnginePostgreSQL, digestOkOutput(sixtainputs.OutputSettings), statements(quiet))))
	assert.NotEmpty(t, service.SixtaDigestCalls(digestInputs(sixtainputs.EnginePostgreSQL, digestOkOutput(sixtainputs.OutputSettings), statements(quiet+1))),
		"the threshold itself is a busy database")
}

func TestSixtaDigestCallsCountTheCallsColumnWhereverItIs(t *testing.T) {
	text := fmt.Sprintf("queryid\ttotal_ms\trows\tcalls\tquery\n1\t1.0\t5\t%d\tSELECT 1\n", service.SixtaQuietStatementCalls)
	in := digestInputs(sixtainputs.EngineMySQL, digestOkOutput(sixtainputs.OutputSettings),
		sixtainputs.Output{Name: sixtainputs.OutputStatementStats, Status: sixtainputs.StatusOK, Text: text})

	assert.NotEmpty(t, service.SixtaDigestCalls(in))

	in.Outputs[1].Text = "queryid\ttotal_ms\tquery\n1\t1.0\tSELECT 1\n"
	assert.Empty(t, service.SixtaDigestCalls(in), "no calls column is no traffic we can see")
}

func TestSixtaDigestCallsDoNotCallATruncatedDatabaseQuiet(t *testing.T) {
	in := digestInputs(sixtainputs.EnginePostgreSQL, digestOkOutput(sixtainputs.OutputSettings), statements(1))
	in.Outputs[1].Truncated = true

	assert.NotEmpty(t, service.SixtaDigestCalls(in), "the rows cut away were busy too")
}

func TestSixtaDigestCallsReadOnlyTheInputsTheyAreGiven(t *testing.T) {
	in := busyPostgreSQL()
	before := service.SixtaDigestCalls(in)
	in.Halve()

	after := service.SixtaDigestCalls(in)

	require.Len(t, after, len(before))
	assert.LessOrEqual(t, len(after[1].Arguments["statement_stats"].(string)), len(before[1].Arguments["statement_stats"].(string)))
}

// digestWorld is the reads world with the daily digest as the only plan, so
// what it asserts is what the real plan does through the whole pipeline.
func newDigestWorld(t *testing.T) *readsWorld {
	t.Helper()

	w := newReadsWorld(t)
	activity := service.NewActivity(nil, service.ActivityOptions{})
	activity.UseBook(w.book)
	w.pipeline = service.NewSixtaReads(w.svc, w.reads, activity, service.SixtaReadsOptions{
		Calls:   map[sixtainputs.Read]service.SixtaCalls{sixtainputs.ReadDigest: service.SixtaDigestCalls},
		Enabled: func(context.Context) bool { return true },
	})

	return w
}

func collectDigest(in *sixtainputs.Inputs) hub.SixtaCollection {
	return hub.SixtaCollection{DatabaseID: readsDatabase, Read: sixtainputs.ReadDigest, Inputs: in}
}

func TestSixtaDigestMergesTheFourCallsIntoOneRead(t *testing.T) {
	w := newDigestWorld(t)
	w.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply {
		return answer(day(9), "Health.", "info", finding("h1", "info"))
	})
	w.fake.OnTool("sixta_analyze_workload", func(sixtatest.Call) sixtatest.Reply {
		return answer(day(9), "Workload.", "warning", finding("w1", "warning"), finding("w2", "info"))
	})
	w.fake.OnTool("sixta_review_indexes", func(sixtatest.Call) sixtatest.Reply {
		return answer(day(9), "Indexes.", "info", finding("i1", "info"))
	})
	w.fake.OnTool("sixta_detect_n_plus_one", func(sixtatest.Call) sixtatest.Reply { return answer(day(9), "", "info") })

	require.NoError(t, w.pipeline.Record(w.ctx, collectDigest(busyPostgreSQL())))

	calls := w.fake.Calls()
	require.Len(t, calls, 4)
	assert.Equal(t, []string{"sixta_health_check", "sixta_analyze_workload", "sixta_review_indexes", "sixta_detect_n_plus_one"},
		[]string{calls[0].Tool, calls[1].Tool, calls[2].Tool, calls[3].Tool})
	for _, call := range calls {
		assert.Equal(t, map[string]string{"event": "digest", "environment": "spoke-a", "database": readsDatabase}, call.Meta)
	}
	got := w.latest(t, readsTeam)
	require.Len(t, got.Reads, 1, "the four calls are one read")
	assert.Equal(t, "digest", got.Reads[0].Kind)
	assert.Equal(t, 4, got.Reads[0].FindingCount)
	assert.Equal(t, "warning", got.Reads[0].Severity, "the worst severity among the calls")
	assert.Equal(t, "Health.\n\nWorkload.\n\nIndexes.", got.Reads[0].Report)
	assert.Equal(t, []string{"Sixta: daily read, 4 findings (warning)"}, w.lines(t))
}

func TestSixtaDigestOfADatabaseWithoutStatementStatisticsIsSkippedQuietly(t *testing.T) {
	w := newDigestWorld(t)
	in := digestInputs(sixtainputs.EnginePostgreSQL, digestOkOutput(sixtainputs.OutputSettings), sixtainputs.Output{
		Name: sixtainputs.OutputStatementStats, Status: sixtainputs.StatusUnavailable,
		Reason: "the pg_stat_statements extension is not installed in this database",
	})

	err := w.pipeline.Record(w.ctx, collectDigest(in))

	require.NoError(t, err, "a database that cannot give a digest is not an error")
	assert.Empty(t, w.fake.Calls(), "nothing is sent to Sixta")
	assert.Empty(t, w.latest(t, readsTeam).Reads)
	assert.Empty(t, w.lines(t), "no History line")
	assert.NotContains(t, w.logs.String(), "skipped", "a skip is not a warning")
}

func TestSixtaDigestOfAQuietDatabaseKeepsTheLastFindings(t *testing.T) {
	w := newDigestWorld(t)
	w.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply {
		return answer(day(9), "Health.", "info", finding("h1", "info"))
	})
	w.fake.OnTool("sixta_analyze_workload", func(sixtatest.Call) sixtatest.Reply { return answer(day(9), "", "info") })
	w.fake.OnTool("sixta_review_indexes", func(sixtatest.Call) sixtatest.Reply { return answer(day(9), "", "info") })
	w.fake.OnTool("sixta_detect_n_plus_one", func(sixtatest.Call) sixtatest.Reply { return answer(day(9), "", "info") })
	require.NoError(t, w.pipeline.Record(w.ctx, collectDigest(busyPostgreSQL())))
	calls := len(w.fake.Calls())
	quiet := digestInputs(sixtainputs.EnginePostgreSQL, digestOkOutput(sixtainputs.OutputSettings), statements(1))

	require.NoError(t, w.pipeline.Record(w.ctx, collectDigest(quiet)))

	assert.Len(t, w.fake.Calls(), calls, "a quiet database makes no call")
	got := w.latest(t, readsTeam)
	require.Len(t, got.Findings, 1)
	assert.Equal(t, "h1", got.Findings[0].ID)
	assert.Len(t, w.lines(t), 1, "the quiet day writes no line")
}
