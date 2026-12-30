package service_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/client/pmm"
	"github.com/percona/pds/adapter/internal/client/sixta"
	"github.com/percona/pds/adapter/internal/client/sixta/sixtatest"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

func diagnoseInputs(outputs ...sixtainputs.Output) *sixtainputs.Inputs {
	return &sixtainputs.Inputs{Engine: "postgresql", Read: sixtainputs.ReadDiagnose, Outputs: outputs}
}

func okOutput(name, text string) sixtainputs.Output {
	return sixtainputs.Output{Name: name, Status: sixtainputs.StatusOK, Text: text}
}

func TestTheDiagnosePlanCallsSixtaWithTheSymptomAndTheSeries(t *testing.T) {
	calls := service.SixtaDiagnoseCalls(diagnoseInputs(
		okOutput(sixtainputs.OutputSymptom, "Alert disk_used"),
		okOutput(sixtainputs.OutputMetricSeries, "time\tcpu_percent\n"),
	))

	require.Len(t, calls, 1)
	assert.Equal(t, "sixta_diagnose", calls[0].Name)
	assert.Equal(t, map[string]any{"engine": "postgresql", "symptom": "Alert disk_used", "diagnostics": "time\tcpu_percent\n"}, calls[0].Arguments)
}

func TestTheDiagnosePlanSendsTheSymptomAloneWhenThereAreNoSeries(t *testing.T) {
	reasons := map[string][]sixtainputs.Output{
		"no monitoring on the environment": nil,
		"monitoring unavailable":           {{Name: sixtainputs.OutputMetricSeries, Status: sixtainputs.StatusUnavailable, Reason: "Monitoring is not connected yet."}},
		"monitoring failed":                {{Name: sixtainputs.OutputMetricSeries, Status: sixtainputs.StatusError, Reason: "Monitoring could not be read."}},
		"an empty table":                   {okOutput(sixtainputs.OutputMetricSeries, "  \n")},
	}
	for name, series := range reasons {
		t.Run(name, func(t *testing.T) {
			in := diagnoseInputs(append([]sixtainputs.Output{okOutput(sixtainputs.OutputSymptom, "Alert disk_used")}, series...)...)

			calls := service.SixtaDiagnoseCalls(in)

			require.Len(t, calls, 1)
			assert.Equal(t, map[string]any{"engine": "postgresql", "symptom": "Alert disk_used"}, calls[0].Arguments)
		})
	}
}

func TestTheDiagnosePlanMakesNoCallWithoutASymptom(t *testing.T) {
	assert.Empty(t, service.SixtaDiagnoseCalls(diagnoseInputs(okOutput(sixtainputs.OutputMetricSeries, "time\n"))))
	assert.Empty(t, service.SixtaDiagnoseCalls(diagnoseInputs(okOutput(sixtainputs.OutputSymptom, " \n"))))
	assert.Empty(t, service.SixtaDiagnoseCalls(diagnoseInputs(sixtainputs.Output{Name: sixtainputs.OutputSymptom, Status: sixtainputs.StatusError})))
	assert.Empty(t, service.SixtaDiagnoseCalls(nil))
}

func TestTheDiagnosePlanNamesAMySQLEngine(t *testing.T) {
	in := diagnoseInputs(okOutput(sixtainputs.OutputSymptom, "Alert disk_used"))
	in.Engine = "mysql"

	calls := service.SixtaDiagnoseCalls(in)

	require.Len(t, calls, 1)
	assert.Equal(t, "mysql", calls[0].Arguments["engine"])
}

func TestTheDiagnosePlanMakesNoCallForAnEngineSixtaDoesNotRead(t *testing.T) {
	for _, name := range []string{"mongodb", ""} {
		in := diagnoseInputs(okOutput(sixtainputs.OutputSymptom, "Alert disk_used"))
		in.Engine = name

		assert.Empty(t, service.SixtaDiagnoseCalls(in), name)
	}
}

func TestTheDiagnosePlanCutsASymptomOverTheLimit(t *testing.T) {
	calls := service.SixtaDiagnoseCalls(diagnoseInputs(okOutput(sixtainputs.OutputSymptom, strings.Repeat("é", 2500))))

	require.Len(t, calls, 1)
	assert.Len(t, []rune(calls[0].Arguments["symptom"].(string)), sixta.MaxSymptomChars)
}

type seriesQuerier struct {
	err    error
	empty  bool
	cursor float64
}

func (q *seriesQuerier) QueryRange(_ context.Context, r pmm.RangeQuery) ([]pmm.Series, error) {
	if q.err != nil {
		return nil, q.err
	}
	if q.empty {
		return nil, nil
	}
	var samples []pmm.Sample
	for at := r.Start; !at.After(r.End); at = at.Add(r.Step) {
		q.cursor++
		samples = append(samples, pmm.Sample{At: at, Value: q.cursor})
	}

	return []pmm.Series{{Samples: samples}}, nil
}

func seriesFor(t *testing.T, q service.RangeQuerier) sixtainputs.Output {
	t.Helper()

	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	metrics := service.NewMetrics(q, service.WithMetricsClock(func() time.Time { return now }))

	out, _ := metrics.SixtaSeries(t.Context(), engine.Instance{Name: "orders", Namespace: "pds", Engine: "postgresql"})

	return out
}

func TestTheAlertSeriesAreTheLastHourAtAOneMinuteStepAsOneTable(t *testing.T) {
	out := seriesFor(t, &seriesQuerier{})

	require.Equal(t, sixtainputs.StatusOK, out.Status)
	assert.Equal(t, sixtainputs.OutputMetricSeries, out.Name)
	rows := strings.Split(strings.TrimSuffix(out.Text, "\n"), "\n")
	assert.Equal(t, "time\tcpu_percent\tmemory_percent\tconnections\treplication_lag_seconds\tstorage_percent", rows[0])
	assert.Len(t, rows, 1+61, "an hour of minutes, both ends included")
	assert.True(t, strings.HasPrefix(rows[1], "2026-12-09T09:00:00Z\t"))
	assert.True(t, strings.HasPrefix(rows[len(rows)-1], "2026-12-09T10:00:00Z\t"))
	for _, row := range rows {
		assert.Equal(t, 5, strings.Count(row, "\t"), "a value never holds a tab, and every row has every column")
	}
}

func TestMonitoringThatIsNotThereIsAnOutputStatusWithAFixedReason(t *testing.T) {
	cases := []struct {
		name   string
		client service.RangeQuerier
		status sixtainputs.Status
		reason string
	}{
		{"no monitoring configured", nil, sixtainputs.StatusUnavailable, "Monitoring has no readings for this database."},
		{"no target for the database", &seriesQuerier{empty: true}, sixtainputs.StatusUnavailable, "Monitoring has no readings for this database."},
		{"monitoring unreachable", &seriesQuerier{err: pmm.ErrUnreachable}, sixtainputs.StatusUnavailable, "Monitoring has no readings for this database."},
		{"monitoring rejects the query", &seriesQuerier{err: errors.New("token s3cret was refused")}, sixtainputs.StatusError, "Monitoring could not be read."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := seriesFor(t, c.client)

			assert.Equal(t, c.status, out.Status)
			assert.Equal(t, c.reason, out.Reason)
			assert.Empty(t, out.Text)
			assert.NotContains(t, out.Reason, "s3cret")
		})
	}
}

func TestADatabaseNameMonitoringCannotBeAskedAboutIsUnavailable(t *testing.T) {
	metrics := service.NewMetrics(&seriesQuerier{})

	out, err := metrics.SixtaSeries(t.Context(), engine.Instance{Name: `or"ders`, Namespace: "pds", Engine: "postgresql"})

	require.NoError(t, err)

	assert.Equal(t, sixtainputs.StatusUnavailable, out.Status)
}

// diagnoseWorld is the pipeline with the alert plan, Sixta enabled for one
// Organization of one Team, and the fake Connect behind it.
type diagnoseWorld struct {
	*readsWorld
	hub *hub.Service
}

func newDiagnoseWorld(t *testing.T) *diagnoseWorld {
	t.Helper()

	w := &diagnoseWorld{readsWorld: newReadsWorld(t)}
	activity := service.NewActivity(nil, service.ActivityOptions{})
	activity.UseBook(w.book)
	w.pipeline = service.NewSixtaReads(w.svc, w.reads, activity, service.SixtaReadsOptions{
		Calls:   map[sixtainputs.Read]service.SixtaCalls{sixtainputs.ReadDiagnose: service.SixtaDiagnoseCalls},
		Enabled: func(context.Context) bool { return w.flagOn },
	})

	w.freshHub(orders())

	return w
}

// freshHub is a hub whose queue is empty and whose environment lists this database.
func (w *diagnoseWorld) freshHub(instance engine.Instance) {
	inv := hub.NewInventory(time.Hour)
	inv.Register("spoke-a", "pds")
	w.hub = hub.NewService(hub.NewMemoryStore(), inv, hub.Options{Namespace: "pds"})
	inv.ApplyHeartbeat(hub.Heartbeat{Environment: "spoke-a", Namespace: "pds", At: time.Now(), Instances: []engine.Instance{instance}})
}

// fire puts an alert on the watcher and returns what the agent would be asked
// for and answers it with the given series.
func (w *diagnoseWorld) fire(t *testing.T, series ...sixtainputs.Output) []hub.SixtaCollection {
	t.Helper()

	now := time.Now()
	watch := service.NewSixtaAlerts(w.pipeline, nil, func() time.Time { return now })
	beat := hub.Heartbeat{
		Environment: "spoke-a", Namespace: "pds", At: now, Instances: []engine.Instance{orders()},
		Alerts: &hub.HeartbeatAlerts{At: now, Total: 1, Items: []hub.HeartbeatAlert{diskAlert(now)}},
	}
	watch.Observe(w.ctx, w.hub, beat)

	work := w.hub.TakeWork("spoke-a")
	if len(work) == 0 {
		return nil
	}
	require.Len(t, work, 1)
	result := hub.WorkResult{ID: work[0].ID, Inputs: &sixtainputs.Inputs{Engine: "postgresql", Read: sixtainputs.ReadDiagnose, Outputs: series}}

	return w.hub.SixtaCollections("spoke-a", []hub.WorkResult{result})
}

func diagnosis(allowance *sixta.Allowance, report string, findings ...sixta.Finding) sixtatest.Reply {
	result := sixta.Result{
		Report: report, Engine: "postgresql", Severity: "warning", FindingCount: len(findings),
		ReadAt: day(9), Findings: findings, Allowance: allowance,
	}

	return sixtatest.Reply{Result: &result}
}

func TestAnAlertDiagnosisIsStoredAsTheAlertReadWithItsHistoryLine(t *testing.T) {
	w := newDiagnoseWorld(t)
	w.fake.OnTool("sixta_diagnose", func(sixtatest.Call) sixtatest.Reply {
		return diagnosis(&sixta.Allowance{Used: 3, Limit: 30}, "The data volume is filling.", finding("disk_filling", "warning"))
	})

	collections := w.fire(t, okOutput(sixtainputs.OutputMetricSeries, "time\tstorage_percent\n2026-12-09T09:00:00Z\t88.00\n"))
	require.Len(t, collections, 1)
	require.NoError(t, w.pipeline.Record(w.ctx, collections[0]))

	calls := w.fake.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, "sixta_diagnose", calls[0].Tool)
	assert.Equal(t, w.token, calls[0].Token)
	assert.Contains(t, calls[0].Arguments["symptom"], "Alert disk_used (warning) on orders-pg-db-0")
	assert.Equal(t, "time\tstorage_percent\n2026-12-09T09:00:00Z\t88.00\n", calls[0].Arguments["diagnostics"])
	assert.Equal(t, "postgresql", calls[0].Arguments["engine"])
	assert.Equal(t, map[string]string{"event": "alert", "environment": "spoke-a", "database": readsDatabase}, calls[0].Meta)

	got := w.latest(t, readsTeam)
	require.Len(t, got.Reads, 1)
	assert.Equal(t, service.SixtaKindAlert, got.Reads[0].Kind)
	assert.True(t, got.Reads[0].Synthesis)
	assert.Equal(t, "The data volume is filling.", got.Reads[0].Report)
	require.Len(t, got.Findings, 1)
	assert.Equal(t, service.SixtaKindAlert, got.Findings[0].Kind)
	assert.Equal(t, []string{"Sixta: alert read, 1 finding (warning)"}, w.lines(t))
	w.assertNoToken(t)
}

func TestAnAlertDiagnosisWithNoSeriesSendsOnlyTheSymptom(t *testing.T) {
	w := newDiagnoseWorld(t)
	w.fake.OnTool("sixta_diagnose", func(sixtatest.Call) sixtatest.Reply { return diagnosis(nil, "", finding("a", "info")) })

	collections := w.fire(t)
	require.Len(t, collections, 1)
	require.NoError(t, w.pipeline.Record(w.ctx, collections[0]))

	calls := w.fake.Calls()
	require.Len(t, calls, 1)
	assert.NotContains(t, calls[0].Arguments, "diagnostics")
	assert.Contains(t, calls[0].Arguments["symptom"], "Alert disk_used")
}

func TestADiagnosisWithNoFullReadsLeftIsStoredWithItsFindingsAndWhenFullReadsResume(t *testing.T) {
	w := newDiagnoseWorld(t)
	resumes := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	w.fake.OnTool("sixta_diagnose", func(sixtatest.Call) sixtatest.Reply {
		return diagnosis(&sixta.Allowance{
			Used: 30, Limit: 30, ResetsAt: resumes, TalkToSixtaURL: "https://sixta.example/talk", Synthesis: sixta.SynthesisExhausted,
		}, "",
			finding("disk_filling", "warning"))
	})

	collections := w.fire(t)
	require.Len(t, collections, 1)
	require.NoError(t, w.pipeline.Record(w.ctx, collections[0]))

	got := w.latest(t, readsTeam)
	require.Len(t, got.Reads, 1)
	assert.False(t, got.Reads[0].Synthesis)
	require.NotNil(t, got.Reads[0].ResumesAt)
	assert.True(t, resumes.Equal(*got.Reads[0].ResumesAt))
	assert.Equal(t, "https://sixta.example/talk", got.Reads[0].TalkToSixtaURL)
	require.Len(t, got.Findings, 1, "the deterministic finding is still shown")
	assert.Equal(t, "disk_filling", got.Findings[0].ID)
}

func TestADiagnosisSixtaCouldNotSynthesiseIsStoredWithoutAReport(t *testing.T) {
	w := newDiagnoseWorld(t)
	w.fake.OnTool("sixta_diagnose", func(sixtatest.Call) sixtatest.Reply {
		return diagnosis(&sixta.Allowance{Used: 3, Limit: 30, Synthesis: sixta.SynthesisUnavailable}, "", finding("disk_filling", "warning"))
	})

	collections := w.fire(t)
	require.Len(t, collections, 1)
	require.NoError(t, w.pipeline.Record(w.ctx, collections[0]))

	got := w.latest(t, readsTeam)
	require.Len(t, got.Reads, 1)
	assert.Empty(t, got.Reads[0].Report)
	assert.Nil(t, got.Reads[0].ResumesAt, "nothing ran out, so nothing resumes")
	require.Len(t, got.Findings, 1)
}

func TestTheDiagnosisThatUsesTheLastOfTheAllowanceIsAFullRead(t *testing.T) {
	w := newDiagnoseWorld(t)
	w.fake.OnTool("sixta_diagnose", func(sixtatest.Call) sixtatest.Reply {
		return diagnosis(&sixta.Allowance{Used: 30, Limit: 30, Synthesis: sixta.SynthesisOK}, "The data volume is filling.",
			finding("diagnose.synthesis", "warning"))
	})

	collections := w.fire(t)
	require.Len(t, collections, 1)
	require.NoError(t, w.pipeline.Record(w.ctx, collections[0]))

	got := w.latest(t, readsTeam)
	require.Len(t, got.Reads, 1)
	assert.True(t, got.Reads[0].Synthesis)
	assert.Nil(t, got.Reads[0].ResumesAt)
	assert.Equal(t, "The data volume is filling.", got.Reads[0].Report)
}

func TestAFailedDiagnosisKeepsTheLastFindingsAndShowsNoError(t *testing.T) {
	w := newDiagnoseWorld(t)
	w.fake.OnTool("sixta_diagnose", func(sixtatest.Call) sixtatest.Reply {
		return diagnosis(nil, "Last good read.", finding("kept", "warning"))
	})
	first := w.fire(t)
	require.Len(t, first, 1)
	require.NoError(t, w.pipeline.Record(w.ctx, first[0]))
	w.fake.OnTool("sixta_diagnose", func(sixtatest.Call) sixtatest.Reply {
		return sixtatest.Reply{Status: http.StatusBadGateway}
	})
	w.freshHub(orders())

	second := w.fire(t)
	require.Len(t, second, 1)
	err := w.pipeline.Record(w.ctx, second[0])

	require.ErrorIs(t, err, sixta.ErrUnavailable)
	got := w.latest(t, readsTeam)
	require.Len(t, got.Findings, 1)
	assert.Equal(t, "kept", got.Findings[0].ID)
	assert.Equal(t, "Last good read.", got.Reads[0].Report)
	assert.Len(t, w.lines(t), 1, "the failed read leaves no line")
}

func TestNoAlertReadIsQueuedForAPausedOrDisabledOrganizationOrAMongoDBDatabase(t *testing.T) {
	t.Run("paused", func(t *testing.T) {
		w := newDiagnoseWorld(t)
		require.NoError(t, w.svc.Pause(w.ctx, sixtaOrganization))

		assert.Empty(t, w.fire(t))
		assert.Empty(t, w.fake.Calls())
	})
	t.Run("disabled", func(t *testing.T) {
		w := newDiagnoseWorld(t)
		require.NoError(t, w.svc.Disable(w.ctx, sixtaOrganization))

		assert.Empty(t, w.fire(t))
	})
	t.Run("the preview is off", func(t *testing.T) {
		w := newDiagnoseWorld(t)
		w.flagOn = false

		assert.Empty(t, w.fire(t))
	})
	t.Run("a MongoDB database", func(t *testing.T) {
		w := newDiagnoseWorld(t)
		mongo := orders()
		mongo.Engine = "mongodb"
		w.freshHub(mongo)
		now := time.Now()
		watch := service.NewSixtaAlerts(w.pipeline, nil, func() time.Time { return now })

		watch.Observe(w.ctx, w.hub, hub.Heartbeat{
			Environment: "spoke-a", Namespace: "pds", At: now,
			Alerts: &hub.HeartbeatAlerts{At: now, Total: 1, Items: []hub.HeartbeatAlert{diskAlert(now)}},
		})

		assert.Empty(t, w.hub.TakeWork("spoke-a"))
	})
}

func TestAnAlertReadOfAnotherTeamsEnvironmentIsRecordedUnderThatTeam(t *testing.T) {
	w := newDiagnoseWorld(t)
	w.fake.OnTool("sixta_diagnose", func(sixtatest.Call) sixtatest.Reply { return diagnosis(nil, "r", finding("a", "info")) })

	collections := w.fire(t)
	require.Len(t, collections, 1)
	require.NoError(t, w.pipeline.Record(w.ctx, collections[0]))

	assert.Len(t, w.latest(t, readsTeam).Reads, 1)
	assert.Empty(t, w.latest(t, readsOtherTeam).Reads)
}
