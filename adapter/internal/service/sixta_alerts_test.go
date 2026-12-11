package service_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/client/sixta"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

const (
	alertsTeam     = uint(31)
	alertsOther    = uint(32)
	alertsDatabase = "spoke-a/pds.orders"
)

// queuer plays the pipeline: it records what it was asked and puts the read on
// the hub's queue the way the pipeline does when it queues.
type queuer struct {
	mu     sync.Mutex
	asked  []string
	queued bool
	err    error
	// off says alert reads are not on: the preview is off or the connection is not
	// enabled.
	off bool
}

func (q *queuer) Watching(context.Context) bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	return !q.off
}

func (q *queuer) switchOff(off bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.off = off
}

func (q *queuer) QueueCollect(_ context.Context, h *hub.Service, databaseID string, read sixtainputs.Read) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.asked = append(q.asked, databaseID+" "+string(read))
	if q.err != nil || !q.queued {
		return false, q.err
	}

	return true, h.QueueSixtaCollect(databaseID, read)
}

func (q *queuer) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()

	return len(q.asked)
}

type alertsWorld struct {
	t     *testing.T
	hub   *hub.Service
	inv   *hub.Inventory
	reads *queuer
	book  *service.MemoryBook
	watch *service.SixtaAlerts
	now   time.Time
	ctx   context.Context
}

func newAlertsWorld(t *testing.T) *alertsWorld {
	t.Helper()

	w := &alertsWorld{t: t, reads: &queuer{queued: true}, now: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	w.inv = hub.NewInventory(time.Hour)
	w.inv.Register("spoke-a", "pds")
	w.hub = hub.NewService(hub.NewMemoryStore(), w.inv, hub.Options{Namespace: "pds", Now: func() time.Time { return w.now }})
	w.book = service.NewMemoryBook(nil)
	activity := service.NewActivity(nil, service.ActivityOptions{})
	activity.UseBook(w.book)
	w.watch = service.NewSixtaAlerts(w.reads, activity, func() time.Time { return w.now })
	w.ctx = auth.WithTeam(t.Context(), alertsTeam)

	return w
}

func orders() engine.Instance {
	return engine.Instance{
		ID: alertsDatabase, Name: "orders", Namespace: "pds", Environment: "spoke-a", Engine: "postgresql",
		BackupSchedule: &engine.BackupSchedule{Name: "daily", Cron: "0 2 * * *"},
	}
}

func diskAlert(startsAt time.Time) hub.HeartbeatAlert {
	return hub.HeartbeatAlert{
		Fingerprint: "fp-disk", Rule: "disk_used", Severity: hub.AlertWarning, StartsAt: startsAt,
		Summary: "The data volume on orders-pg-db-0 is over 85% full.",
		Labels:  map[string]string{"cluster": "orders", "namespace": "pds", "node_name": "orders-pg-db-0"},
	}
}

// beat applies and observes one heartbeat that carries these alerts.
func (w *alertsWorld) beat(alerts ...hub.HeartbeatAlert) {
	w.t.Helper()

	w.beatWith(&hub.HeartbeatAlerts{At: w.now, Total: len(alerts), Items: alerts})
}

func (w *alertsWorld) beatWith(reading *hub.HeartbeatAlerts) {
	w.t.Helper()

	beat := hub.Heartbeat{Environment: "spoke-a", Namespace: "pds", At: w.now, Instances: []engine.Instance{orders()}, Alerts: reading}
	w.inv.ApplyHeartbeat(beat)
	w.watch.Observe(w.ctx, w.hub, beat)
}

func (w *alertsWorld) reads_() int { return w.reads.count() }

// symptoms takes the queued alert reads and returns the symptom each carries.
func (w *alertsWorld) symptoms() []string {
	w.t.Helper()

	var out []string
	for _, item := range w.hub.TakeWork("spoke-a") {
		require.Equal(w.t, hub.WorkSixtaCollect, item.Kind)
		require.Equal(w.t, sixtainputs.ReadDiagnose, item.Read)
		result := hub.WorkResult{ID: item.ID, Inputs: &sixtainputs.Inputs{Engine: "postgresql", Read: item.Read}}
		for _, c := range w.hub.SixtaCollections("spoke-a", []hub.WorkResult{result}) {
			text := ""
			for _, o := range c.Inputs.Outputs {
				if o.Name == sixtainputs.OutputSymptom {
					text = o.Text
				}
			}
			out = append(out, text)
		}
	}

	return out
}

func TestAnAlertThatStartsFiringIsReadOnceWithASymptom(t *testing.T) {
	w := newAlertsWorld(t)

	w.beat(diskAlert(w.now.Add(-time.Minute)))

	assert.Equal(t, []string{alertsDatabase + " diagnose"}, w.reads.asked)
	symptoms := w.symptoms()
	require.Len(t, symptoms, 1)
	assert.Contains(t, symptoms[0], "Alert disk_used (warning) on orders-pg-db-0: The data volume on orders-pg-db-0 is over 85% full. Firing since 2026-12-09 09:59 UTC.")
	assert.Contains(t, symptoms[0], "Backup schedule: 0 2 * * * (UTC).")
}

func TestARepeatNotificationOfAFiringAlertIsNotReadAgain(t *testing.T) {
	w := newAlertsWorld(t)
	alert := diskAlert(w.now.Add(-time.Minute))

	w.beat(alert)
	for range 5 {
		w.now = w.now.Add(15 * time.Second)
		w.beat(alert)
	}

	assert.Equal(t, 1, w.reads_())
}

func TestAnAlertThatResolvesIsNotReadAndOneThatFiresAgainIs(t *testing.T) {
	w := newAlertsWorld(t)
	first := diskAlert(w.now.Add(-time.Minute))
	w.beat(first)
	require.Equal(t, 1, w.reads_())

	w.now = w.now.Add(time.Minute)
	w.beat()
	assert.Equal(t, 1, w.reads_(), "a resolve is not a reason to read")

	w.now = w.now.Add(time.Minute)
	flapping := diskAlert(w.now.Add(-30 * time.Second))
	w.beat(flapping)
	assert.Equal(t, 1, w.reads_(), "an alert that flaps is not read each time it fires")

	w.beat()
	w.now = w.now.Add(sixtaCooldown)
	again := diskAlert(w.now.Add(-30 * time.Second))
	w.beat(again)
	assert.Equal(t, 2, w.reads_(), "the same alert with a new start time is a new alert")
}

func TestAnAlertStillFiringAfterAnHourIsReadOnceMore(t *testing.T) {
	w := newAlertsWorld(t)
	startsAt := w.now.Add(-time.Minute)
	alert := diskAlert(startsAt)
	w.beat(alert)
	require.Equal(t, 1, w.reads_())

	w.now = startsAt.Add(time.Hour - time.Second)
	w.beat(alert)
	assert.Equal(t, 1, w.reads_(), "not yet an hour")

	w.now = startsAt.Add(time.Hour)
	w.beat(alert)
	assert.Equal(t, 2, w.reads_(), "an hour after it started")

	for range 4 {
		w.now = w.now.Add(time.Hour)
		w.beat(alert)
	}
	assert.Equal(t, 2, w.reads_(), "there is no third read however long it fires")
}

func TestAnAlertThatResolvesBeforeTheHourIsNotReadAgain(t *testing.T) {
	w := newAlertsWorld(t)
	startsAt := w.now.Add(-time.Minute)
	w.beat(diskAlert(startsAt))

	w.now = startsAt.Add(30 * time.Minute)
	w.beat()
	w.now = startsAt.Add(2 * time.Hour)
	w.beat()

	assert.Equal(t, 1, w.reads_())
}

func TestABeatThatCouldNotReadMonitoringNeitherReadsNorResolves(t *testing.T) {
	w := newAlertsWorld(t)
	startsAt := w.now.Add(-time.Minute)
	alert := diskAlert(startsAt)
	w.beat(alert)

	w.now = w.now.Add(time.Minute)
	w.beatWith(&hub.HeartbeatAlerts{At: w.now, Pending: "unreachable", Items: []hub.HeartbeatAlert{}})
	w.beatWith(nil)
	w.now = w.now.Add(time.Minute)
	w.beat(alert)

	assert.Equal(t, 1, w.reads_(), "the alert never left, so it did not start again")
}

func TestAnAlertTheListLeavesOutIsForgottenWhateverTheListSaysItsTotalIs(t *testing.T) {
	w := newAlertsWorld(t)
	alert := diskAlert(w.now.Add(-time.Minute))
	w.beat(alert)
	require.Equal(t, 1, w.reads_())

	// An agent can claim a total above what it sent to have the watcher keep
	// every alert it left out for ever.
	w.now = w.now.Add(sixtaCooldown + time.Minute)
	w.beatWith(&hub.HeartbeatAlerts{At: w.now, Total: 5000, Items: []hub.HeartbeatAlert{}})
	w.now = w.now.Add(time.Minute)
	w.beat(alert)

	assert.Equal(t, 2, w.reads_(), "it was not remembered, so it starts again")
}

func TestAnAlertAlreadyOldWhenTheControlPlaneFirstSeesItIsNotReadAtFiring(t *testing.T) {
	w := newAlertsWorld(t)
	startsAt := w.now.Add(-3 * time.Hour)
	alert := diskAlert(startsAt)

	w.beat(alert)
	w.now = w.now.Add(time.Hour)
	w.beat(alert)

	assert.Zero(t, w.reads_(), "it started before this process did, and its hour is long gone")
}

func TestAnAlertThatStartedJustBeforeTheControlPlaneRestartedStillGetsItsRecheck(t *testing.T) {
	w := newAlertsWorld(t)
	startsAt := w.now.Add(-30 * time.Minute)
	alert := diskAlert(startsAt)
	w.beat(alert)
	require.Zero(t, w.reads_())

	w.now = startsAt.Add(time.Hour)
	w.beat(alert)

	assert.Equal(t, 1, w.reads_())
}

func TestAnAlertThatAppearsLateAfterTheEnvironmentWasSeenIsReadEvenIfItIsOld(t *testing.T) {
	w := newAlertsWorld(t)
	w.beat()

	w.beat(diskAlert(w.now.Add(-20 * time.Minute)))

	assert.Equal(t, 1, w.reads_(), "an agent that was away reports what fired meanwhile")
}

func TestAnAlertThatMapsToNoDatabaseIsNotRead(t *testing.T) {
	w := newAlertsWorld(t)
	down := hub.HeartbeatAlert{
		Fingerprint: "fp-node", Rule: "node_down", Severity: hub.AlertCritical, StartsAt: w.now,
		Labels: map[string]string{"node_name": "ip-10-0-0-1"},
	}
	other := diskAlert(w.now)
	other.Labels = map[string]string{"cluster": "billing", "namespace": "pds"}

	w.beat(down, other)

	assert.Zero(t, w.reads_())
}

func TestAlertsOnOneDatabaseMakeOneReadWithBothInTheSymptom(t *testing.T) {
	w := newAlertsWorld(t)
	lag := hub.HeartbeatAlert{
		Fingerprint: "fp-lag", Rule: "replication_lag", Severity: hub.AlertCritical, StartsAt: w.now,
		Summary: "orders is more than 30 seconds behind.",
		Labels:  map[string]string{"cluster": "orders", "namespace": "pds", "service_name": "orders-pg-db-1"},
	}

	w.beat(diskAlert(w.now), lag)

	assert.Len(t, w.reads.asked, 1)
	symptoms := w.symptoms()
	require.Len(t, symptoms, 1)
	assert.Contains(t, symptoms[0], "Alert disk_used")
	assert.Contains(t, symptoms[0], "Alert replication_lag (critical) on orders-pg-db-1")
}

func TestARefusedQueueLeavesNoSymptomAndAnErrorIsNotShown(t *testing.T) {
	for name, q := range map[string]*queuer{
		"not queued (off, paused, disabled, MongoDB)": {queued: false},
		"an error": {queued: true, err: errors.New("the store is down")},
	} {
		t.Run(name, func(t *testing.T) {
			w := newAlertsWorld(t)
			w.reads = q
			w.watch = service.NewSixtaAlerts(q, nil, func() time.Time { return w.now })

			w.beat(diskAlert(w.now))

			assert.Equal(t, 1, q.count(), "it asked once")
			assert.Empty(t, w.hub.TakeWork("spoke-a"))
		})
	}
}

func TestTwoTeamsWithAnEnvironmentOfTheSameNameAreWatchedApart(t *testing.T) {
	w := newAlertsWorld(t)
	alert := diskAlert(w.now)
	w.beat(alert)
	require.Equal(t, 1, w.reads_())

	w.ctx = auth.WithTeam(t.Context(), alertsOther)
	w.beat(alert)

	assert.Equal(t, 2, w.reads_(), "another Team's alert is its own")
}

// sixtaCooldown is the least time between two reads of one database that an alert
// starting asks for.
const sixtaCooldown = 10 * time.Minute

func TestAlertsFiringWhileTheReadsAreOffAreNeitherRememberedNorAsked(t *testing.T) {
	w := newAlertsWorld(t)
	w.reads.switchOff(true)
	alert := diskAlert(w.now.Add(-time.Minute))

	for range 3 {
		w.now = w.now.Add(15 * time.Second)
		w.beat(alert)
	}
	require.Zero(t, w.reads_(), "no read is asked for while they are off")

	w.reads.switchOff(false)
	w.now = w.now.Add(15 * time.Second)
	w.beat(alert)

	assert.Equal(t, 1, w.reads_(), "an alert seen while off was not remembered, so it is new when they come on")
}

func TestAnotherAlertOnTheSameDatabaseWithinTheCooldownIsNotReadButOneAfterItIs(t *testing.T) {
	w := newAlertsWorld(t)
	first := diskAlert(w.now.Add(-time.Minute))
	w.beat(first)
	require.Equal(t, 1, w.reads_())

	w.now = w.now.Add(2 * time.Minute)
	second := diskAlert(w.now)
	second.Fingerprint = "fp-two"
	w.beat(first, second)
	assert.Equal(t, 1, w.reads_(), "a second alert two minutes later is held back")

	w.now = w.now.Add(sixtaCooldown)
	third := diskAlert(w.now)
	third.Fingerprint = "fp-three"
	w.beat(first, second, third)
	assert.Equal(t, 2, w.reads_(), "the cooldown is over")
}

func TestTheCooldownIsPerDatabase(t *testing.T) {
	w := newAlertsWorld(t)
	users := engine.Instance{ID: "spoke-a/pds.users", Name: "users", Namespace: "pds", Environment: "spoke-a", Engine: "postgresql"}
	first := diskAlert(w.now)
	other := diskAlert(w.now)
	other.Fingerprint = "fp-users"
	other.Labels = map[string]string{"cluster": "users", "namespace": "pds", "node_name": "users-pg-db-0"}
	beat := hub.Heartbeat{
		Environment: "spoke-a", Namespace: "pds", At: w.now, Instances: []engine.Instance{orders(), users},
		Alerts: &hub.HeartbeatAlerts{At: w.now, Total: 2, Items: []hub.HeartbeatAlert{first, other}},
	}
	w.inv.ApplyHeartbeat(beat)

	w.watch.Observe(w.ctx, w.hub, beat)

	assert.ElementsMatch(t, []string{alertsDatabase + " diagnose", "spoke-a/pds.users diagnose"}, w.reads.asked)
}

func TestTheHoursRecheckIsNotHeldBackByTheCooldown(t *testing.T) {
	w := newAlertsWorld(t)
	startsAt := w.now.Add(-time.Minute)
	first := diskAlert(startsAt)
	w.beat(first)
	require.Equal(t, 1, w.reads_())

	// A second alert starts 55 minutes on and is read, so the first alert's hour
	// comes five minutes after a read of the same database.
	w.now = startsAt.Add(55 * time.Minute)
	second := diskAlert(w.now)
	second.Fingerprint = "fp-two"
	w.beat(first, second)
	require.Equal(t, 2, w.reads_())

	w.now = startsAt.Add(time.Hour)
	w.beat(first, second)

	assert.Equal(t, 3, w.reads_(), "the recheck is made once for the alert, whatever the cooldown says")
}

func TestABeatWithNoTeamOrNoHubReadsNothing(t *testing.T) {
	w := newAlertsWorld(t)
	beat := hub.Heartbeat{Environment: "spoke-a", Alerts: &hub.HeartbeatAlerts{Items: []hub.HeartbeatAlert{diskAlert(w.now)}}}

	w.watch.Observe(t.Context(), w.hub, beat)
	w.watch.Observe(w.ctx, nil, beat)
	var none *service.SixtaAlerts
	none.Observe(w.ctx, w.hub, beat)

	assert.Zero(t, w.reads_())
}

func TestTheSymptomCarriesTheRecentChangesOfThisDatabaseOnly(t *testing.T) {
	w := newAlertsWorld(t)
	at := func(h int) time.Time { return w.now.Add(-time.Duration(h) * time.Hour) }
	entries := []service.HistoryEntry{
		{DatabaseID: alertsDatabase, Kind: service.HistoryAction, At: at(2), Action: "database.scale", Outcome: "succeeded", Detail: "password=hunter2"},
		{DatabaseID: alertsDatabase, Kind: service.HistoryTransition, At: at(1), FromPhase: "Ready", ToPhase: "Pending", Message: "a pod message"},
		{DatabaseID: alertsDatabase, Kind: service.HistoryRestore, At: at(3), Outcome: "succeeded"},
		{DatabaseID: alertsDatabase, Kind: service.HistorySixta, At: at(1), Detail: "Sixta: health check, 2 findings"},
		{DatabaseID: alertsDatabase, Kind: service.HistoryEvent, At: at(1), Message: "OOMKilled something"},
		{DatabaseID: alertsDatabase, Kind: service.HistoryAction, At: at(30), Action: "database.delete-backup", Outcome: "succeeded"},
		{DatabaseID: "spoke-a/pds.users", Kind: service.HistoryAction, At: at(1), Action: "database.scale", Outcome: "failed"},
	}
	for _, e := range entries {
		require.NoError(t, w.book.RecordEntry(w.ctx, e))
	}

	w.beat(diskAlert(w.now))

	symptoms := w.symptoms()
	require.Len(t, symptoms, 1)
	got := symptoms[0]
	assert.Contains(t, got, "Recent changes, newest first:")
	assert.Contains(t, got, "- 2026-12-09 09:00 UTC phase Ready to Pending")
	assert.Contains(t, got, "- 2026-12-09 08:00 UTC database.scale (succeeded)")
	assert.Contains(t, got, "- 2026-12-09 07:00 UTC restore succeeded")
	assert.Less(t, strings.Index(got, "phase Ready to Pending"), strings.Index(got, "restore succeeded"), "newest first")
	for _, absent := range []string{"hunter2", "pod message", "OOMKilled", "Sixta:", "delete-backup", "failed"} {
		assert.NotContains(t, got, absent)
	}
}

func TestADatabaseWithNoScheduleSaysSo(t *testing.T) {
	w := newAlertsWorld(t)
	instance := orders()
	instance.BackupSchedule = &engine.BackupSchedule{Name: "daily", Cron: "0 2 * * *", Disabled: true}
	beat := hub.Heartbeat{
		Environment: "spoke-a", Namespace: "pds", At: w.now, Instances: []engine.Instance{instance},
		Alerts: &hub.HeartbeatAlerts{At: w.now, Total: 1, Items: []hub.HeartbeatAlert{diskAlert(w.now)}},
	}
	w.inv.ApplyHeartbeat(beat)

	w.watch.Observe(w.ctx, w.hub, beat)

	symptoms := w.symptoms()
	require.Len(t, symptoms, 1)
	assert.Contains(t, symptoms[0], "Backup schedule: none, backups run on demand.")
}

func TestTheSymptomNeverPassesTheLimitAndKeepsTheAlertFirst(t *testing.T) {
	w := newAlertsWorld(t)
	for i := range 40 {
		require.NoError(t, w.book.RecordEntry(w.ctx, service.HistoryEntry{
			DatabaseID: alertsDatabase, Kind: service.HistoryAction, At: w.now.Add(-time.Duration(i+1) * time.Minute),
			Action: strings.Repeat("a", 200), Outcome: "succeeded",
		}))
	}
	long := diskAlert(w.now)
	long.Summary = strings.Repeat("é", 300)

	w.beat(long)

	symptoms := w.symptoms()
	require.Len(t, symptoms, 1)
	assert.LessOrEqual(t, len([]rune(symptoms[0])), sixta.MaxSymptomChars)
	assert.True(t, strings.HasPrefix(symptoms[0], "Alert disk_used"))
	assert.Contains(t, symptoms[0], "Backup schedule:", "what is dropped is the oldest change, not the schedule")
}

func TestAHugeAlertLineIsCutToTheLimit(t *testing.T) {
	w := newAlertsWorld(t)
	alert := diskAlert(w.now)
	alert.Labels["node_name"] = strings.Repeat("n", 5000)

	w.beat(alert)

	symptoms := w.symptoms()
	require.Len(t, symptoms, 1)
	assert.Equal(t, sixta.MaxSymptomChars, len([]rune(symptoms[0])))
}
