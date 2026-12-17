package service_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

func settingsOutput(text string) sixtainputs.Output {
	return sixtainputs.Output{Name: sixtainputs.OutputSettings, Status: sixtainputs.StatusOK, Text: text}
}

const postgresSettingsText = "name\tsetting\tunit\tsource\n" +
	"max_connections\t100\t\tconfiguration file\n" +
	"server_version\t16.4 (Debian 16.4-1.pgdg120+1)\t\tdefault\n" +
	"shared_buffers\t16384\t8kB\tconfiguration file\n"

const mysqlSettingsText = "name\tvalue\n" +
	"innodb_buffer_pool_size\t134217728\n" +
	"max_connections\t151\n" +
	"version\t8.0.36-28\n"

func postgresHealth() *sixtainputs.Inputs {
	return &sixtainputs.Inputs{
		Engine: "postgresql", Read: sixtainputs.ReadHealth,
		Sizing: sixtainputs.Sizing{Members: 3, CPUCores: 2, MemoryGB: 8},
		Outputs: []sixtainputs.Output{
			settingsOutput(postgresSettingsText),
			{Name: sixtainputs.OutputTransactionIDAge, Status: sixtainputs.StatusOK, Text: "max_datfrozenxid_age\n48213\n"},
		},
	}
}

func TestSixtaHealthCallsAskForTheHealthCheckWithWhatTheDatabaseIs(t *testing.T) {
	calls := service.SixtaHealthCalls(postgresHealth())

	require.Len(t, calls, 1)
	assert.Equal(t, "sixta_health_check", calls[0].Name)
	assert.Equal(t, map[string]any{
		"engine":             "postgresql",
		"version":            "16.4",
		"cpu_cores":          2.0,
		"ram_gb":             8.0,
		"workload":           "mixed",
		"settings":           postgresSettingsText,
		"transaction_id_age": int64(48213),
	}, calls[0].Arguments)
}

func TestSixtaHealthCallsReadAMySQLVersionAndSendTheInnoDBStatusInPlaceOfTheTransactionIDAge(t *testing.T) {
	in := &sixtainputs.Inputs{
		Engine: "mysql", Read: sixtainputs.ReadHealth, Sizing: sixtainputs.Sizing{Members: 1, CPUCores: 1, MemoryGB: 2},
		Outputs: []sixtainputs.Output{
			settingsOutput(mysqlSettingsText),
			{Name: sixtainputs.OutputInnoDBStatus, Status: sixtainputs.StatusOK, Text: "section\tline\nLOG\tx\n"},
		},
	}

	calls := service.SixtaHealthCalls(in)

	require.Len(t, calls, 1)
	assert.Equal(t, "8.0", calls[0].Arguments["version"])
	assert.Equal(t, "mysql", calls[0].Arguments["engine"])
	assert.NotContains(t, calls[0].Arguments, "transaction_id_age")
	assert.Equal(t, "section\tline\nLOG\tx\n", calls[0].Arguments["innodb_status"])
}

func TestSixtaHealthCallsSendNoInnoDBStatusWithoutItsLines(t *testing.T) {
	statuses := map[string]sixtainputs.Output{
		"failed":      {Name: sixtainputs.OutputInnoDBStatus, Status: sixtainputs.StatusError, Reason: "The status could not be read."},
		"header only": {Name: sixtainputs.OutputInnoDBStatus, Status: sixtainputs.StatusOK, Text: "section\tline\n"},
	}
	for name, status := range statuses {
		t.Run(name, func(t *testing.T) {
			in := &sixtainputs.Inputs{
				Engine: "mysql", Read: sixtainputs.ReadHealth,
				Outputs: []sixtainputs.Output{settingsOutput(mysqlSettingsText), status},
			}

			calls := service.SixtaHealthCalls(in)

			require.Len(t, calls, 1)
			assert.NotContains(t, calls[0].Arguments, "innodb_status")
		})
	}
}

func TestSixtaHealthCallsAreMixedWhenNoWorkloadIsRecorded(t *testing.T) {
	calls := service.SixtaHealthCalls(postgresHealth())

	assert.Equal(t, "mixed", calls[0].Arguments["workload"])
}

func TestSixtaHealthCallsLeaveOutWhatTheControlPlaneDoesNotKnow(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(in *sixtainputs.Inputs)
		missing []string
	}{
		{"no size", func(in *sixtainputs.Inputs) { in.Sizing = sixtainputs.Sizing{} }, []string{"cpu_cores", "ram_gb"}},
		{"no version in the settings", func(in *sixtainputs.Inputs) {
			in.Outputs[0].Text = "name\tsetting\nmax_connections\t100\n"
		}, []string{"version"}},
		{"a version that is not numbers", func(in *sixtainputs.Inputs) {
			in.Outputs[0].Text = "name\tsetting\nserver_version\tdevel\n"
		}, []string{"version"}},
		{"the age could not be read", func(in *sixtainputs.Inputs) {
			in.Outputs[1] = sixtainputs.Output{Name: sixtainputs.OutputTransactionIDAge, Status: sixtainputs.StatusError, Reason: "the query failed with SQLSTATE 42501"}
		}, []string{"transaction_id_age"}},
		{"an age that is not a number", func(in *sixtainputs.Inputs) { in.Outputs[1].Text = "max_datfrozenxid_age\nmany\n" }, []string{"transaction_id_age"}},
		{"no age output", func(in *sixtainputs.Inputs) { in.Outputs = in.Outputs[:1] }, []string{"transaction_id_age"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := postgresHealth()
			c.mutate(in)

			calls := service.SixtaHealthCalls(in)

			require.Len(t, calls, 1)
			for _, name := range c.missing {
				assert.NotContains(t, calls[0].Arguments, name)
			}
			assert.Contains(t, calls[0].Arguments, "settings")
		})
	}
}

func TestSixtaHealthCallsMakeNoCallWithoutSettings(t *testing.T) {
	cases := map[string][]sixtainputs.Output{
		"no outputs":           nil,
		"settings failed":      {{Name: sixtainputs.OutputSettings, Status: sixtainputs.StatusError, Reason: "the query failed with SQLSTATE 42501"}},
		"settings unavailable": {{Name: sixtainputs.OutputSettings, Status: sixtainputs.StatusUnavailable}},
		"only an age":          {{Name: sixtainputs.OutputTransactionIDAge, Status: sixtainputs.StatusOK, Text: "a\n1\n"}},
	}
	for name, outputs := range cases {
		t.Run(name, func(t *testing.T) {
			in := postgresHealth()
			in.Outputs = outputs

			assert.Empty(t, service.SixtaHealthCalls(in))
		})
	}
}

func TestSixtaHealthCallsRebuildFromHalvedInputs(t *testing.T) {
	in := postgresHealth()
	in.Halve()

	calls := service.SixtaHealthCalls(in)

	require.Len(t, calls, 1)
	assert.Equal(t, in.Outputs[0].Text, calls[0].Arguments["settings"], "the plan reads the inputs it is given")
}

type healthWorld struct {
	*readsWorld
	health *service.SixtaHealth
	hub    *hub.Service
	clock  time.Time
}

func newHealthWorld(t *testing.T, instanceEngine string) *healthWorld {
	t.Helper()

	w := &healthWorld{readsWorld: newReadsWorld(t), clock: day(9)}
	w.health = service.NewSixtaHealth(w.pipeline, func() time.Time { return w.clock })
	w.hub = queueHub(t, instanceEngine)

	return w
}

func ordersAt(phase string) []engine.Instance {
	return []engine.Instance{{
		ID: readsDatabase, Name: "orders", Namespace: "pds", Environment: "spoke-a", Engine: "postgresql",
		Status: engine.Status{Phase: phase},
	}}
}

// beat is one heartbeat that moves orders from one phase to the next.
func (w *healthWorld) beat(from, to string) {
	var prev []engine.Instance
	if from != "" {
		prev = ordersAt(from)
	}
	w.health.Observe(w.ctx, w.hub, "spoke-a", prev, ordersAt(to))
}

func (w *healthWorld) reads(t *testing.T) []sixtainputs.Read {
	t.Helper()

	var out []sixtainputs.Read
	for _, item := range w.hub.TakeWork("spoke-a") {
		require.Equal(t, hub.WorkSixtaCollect, item.Kind)
		assert.Equal(t, "pds.orders", item.Database)
		out = append(out, item.Read)
	}

	return out
}

func TestADatabaseCreatedThroughPDSIsReadOnceWhenItIsReady(t *testing.T) {
	w := newHealthWorld(t, "postgresql")
	w.health.Expect(w.ctx, readsDatabase, service.SixtaHealthCreated)

	w.beat("", engine.PhasePending)
	w.beat(engine.PhasePending, engine.PhaseProvisioning)
	w.beat(engine.PhaseProvisioning, engine.PhaseInitializing)
	assert.Empty(t, w.reads(t), "nothing is read before the database is ready")

	w.beat(engine.PhaseInitializing, engine.PhaseReady)
	assert.Equal(t, []sixtainputs.Read{sixtainputs.ReadHealth}, w.reads(t))

	w.beat(engine.PhaseReady, engine.PhaseReady)
	w.beat(engine.PhaseReady, engine.PhaseUpdating)
	w.beat(engine.PhaseUpdating, engine.PhaseReady)
	assert.Empty(t, w.reads(t), "the create is read once, not on every later transition")
}

func TestADatabaseRestoredThroughPDSIsReadOnceWhenItIsReady(t *testing.T) {
	w := newHealthWorld(t, "postgresql")
	w.health.Expect(w.ctx, readsDatabase, service.SixtaHealthRestored)

	w.beat(engine.PhaseProvisioning, engine.PhaseRestoring)
	assert.Empty(t, w.reads(t))

	w.beat(engine.PhaseRestoring, engine.PhaseReady)
	assert.Equal(t, []sixtainputs.Read{sixtainputs.ReadHealth}, w.reads(t))
}

func TestAScaleThroughPDSIsReadWhenTheDatabaseIsReadyAgain(t *testing.T) {
	w := newHealthWorld(t, "postgresql")
	w.health.Expect(w.ctx, readsDatabase, service.SixtaHealthScaled)

	w.beat(engine.PhaseReady, engine.PhaseReady)
	assert.Empty(t, w.reads(t), "the database is ready before the change starts, and that is not the scale finishing")

	w.beat(engine.PhaseReady, engine.PhaseUpdating)
	assert.Empty(t, w.reads(t), "nothing is read while it updates")

	w.beat(engine.PhaseUpdating, engine.PhaseReady)
	assert.Equal(t, []sixtainputs.Read{sixtainputs.ReadHealth}, w.reads(t))
}

func TestADatabaseThatBecomesReadyWithoutAChangeThroughPDSIsNotRead(t *testing.T) {
	cases := []struct {
		name     string
		from, to string
	}{
		{"first seen ready, as after the control plane restarts", "", engine.PhaseReady},
		{"a member restarts or the operator reconciles", engine.PhaseUpdating, engine.PhaseReady},
		{"it comes back from a failure", engine.PhaseFailed, engine.PhaseReady},
		{"it is resumed", engine.PhaseResuming, engine.PhaseReady},
		{"it provisions with no create through PDS, as when it was created beside PDS", engine.PhaseProvisioning, engine.PhaseReady},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newHealthWorld(t, "postgresql")

			w.beat(c.from, c.to)

			assert.Empty(t, w.reads(t))
		})
	}
}

func TestAChangeThroughPDSThatNeverFinishesIsNotReadForever(t *testing.T) {
	cases := map[string]service.SixtaHealthCause{
		"create": service.SixtaHealthCreated, "scale": service.SixtaHealthScaled, "restore": service.SixtaHealthRestored,
	}
	for name, cause := range cases {
		t.Run(name, func(t *testing.T) {
			w := newHealthWorld(t, "postgresql")
			w.health.Expect(w.ctx, readsDatabase, cause)
			w.clock = w.clock.Add(7 * 24 * time.Hour)

			w.beat(engine.PhaseUpdating, engine.PhaseReady)

			assert.Empty(t, w.reads(t), "a later restart is not this change")
		})
	}
}

func TestAnotherDatabaseBecomingReadyDoesNotSpendTheMark(t *testing.T) {
	w := newHealthWorld(t, "postgresql")
	w.health.Expect(w.ctx, readsDatabase, service.SixtaHealthCreated)
	other := []engine.Instance{{ID: "spoke-a/pds.users", Name: "users", Namespace: "pds", Environment: "spoke-a", Engine: "postgresql", Status: engine.Status{Phase: engine.PhaseReady}}}

	w.health.Observe(w.ctx, w.hub, "spoke-a", []engine.Instance{{ID: "spoke-a/pds.users", Status: engine.Status{Phase: engine.PhaseUpdating}}}, other)
	assert.Empty(t, w.reads(t))

	w.beat(engine.PhaseInitializing, engine.PhaseReady)
	assert.Equal(t, []sixtainputs.Read{sixtainputs.ReadHealth}, w.reads(t))
}

func TestADatabaseThatFailsIsNotReadAndKeepsItsMarkForTheRetry(t *testing.T) {
	w := newHealthWorld(t, "postgresql")
	w.health.Expect(w.ctx, readsDatabase, service.SixtaHealthCreated)

	w.beat(engine.PhaseInitializing, engine.PhaseFailed)
	assert.Empty(t, w.reads(t))

	w.beat(engine.PhaseFailed, engine.PhaseReady)
	assert.Equal(t, []sixtainputs.Read{sixtainputs.ReadHealth}, w.reads(t))
}

func TestAHealthCheckIsQueuedOnlyWhereSixtaWouldRead(t *testing.T) {
	cases := []struct {
		name    string
		engine  string
		arrange func(w *healthWorld)
	}{
		{"MongoDB database", "mongodb", func(*healthWorld) {}},
		{"connection paused", "postgresql", func(w *healthWorld) { require.NoError(t, w.svc.Pause(w.ctx, sixtaOrganization)) }},
		{"connection disabled", "postgresql", func(w *healthWorld) { require.NoError(t, w.svc.Disable(w.ctx, sixtaOrganization)) }},
		{"flag off", "postgresql", func(w *healthWorld) { w.flagOn = false }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newHealthWorld(t, c.engine)
			c.arrange(w)
			w.health.Expect(w.ctx, readsDatabase, service.SixtaHealthCreated)

			w.beat(engine.PhaseInitializing, engine.PhaseReady)

			assert.Empty(t, w.reads(t))
		})
	}
}

func TestAMarkBelongsToTheTeamThatMadeTheChange(t *testing.T) {
	w := newHealthWorld(t, "postgresql")
	w.health.Expect(w.as(readsOtherTeam), readsDatabase, service.SixtaHealthCreated)

	w.beat(engine.PhaseInitializing, engine.PhaseReady)
	assert.Empty(t, w.reads(t), "a heartbeat of another Team's environment does not spend it")

	w.health.Observe(w.as(readsOtherTeam), w.hub, "spoke-a", ordersAt(engine.PhaseInitializing), ordersAt(engine.PhaseReady))
	assert.Equal(t, []sixtainputs.Read{sixtainputs.ReadHealth}, w.reads(t))
}

func TestAChangeNamedOutsideAnyTeamIsNotRemembered(t *testing.T) {
	w := newHealthWorld(t, "postgresql")
	_, ok := auth.TeamFromContext(t.Context())
	require.False(t, ok)
	w.health.Expect(t.Context(), readsDatabase, service.SixtaHealthCreated)

	w.beat(engine.PhaseInitializing, engine.PhaseReady)

	assert.Empty(t, w.reads(t))
}

func TestTheHealthTriggerIsInertWithoutAPipeline(t *testing.T) {
	var none *service.SixtaHealth
	assert.NotPanics(t, func() {
		none.Expect(t.Context(), readsDatabase, service.SixtaHealthCreated)
		none.Observe(t.Context(), nil, "spoke-a", nil, ordersAt(engine.PhaseReady))
	})

	assert.NotPanics(t, func() {
		unwired := service.NewSixtaHealth(nil, nil)
		unwired.Expect(t.Context(), readsDatabase, service.SixtaHealthCreated)
		unwired.Observe(t.Context(), nil, "spoke-a", nil, ordersAt(engine.PhaseReady))
	})
}
