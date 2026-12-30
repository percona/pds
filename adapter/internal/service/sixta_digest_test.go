package service_test

import (
	"context"
	"errors"
	"sync"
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

const (
	digestTeam      = uint(11)
	digestOtherTeam = uint(12)
)

// digestSchedule is what the store says: which Teams have Sixta enabled, the
// region of each managed environment and when each database last had a digest.
type digestSchedule struct {
	mu      sync.Mutex
	teams   []uint
	regions map[uint]map[string]string
	digests map[uint]map[string]time.Time
	err     error
	reads   int
}

func (s *digestSchedule) EnabledTeams(context.Context) ([]uint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.teams, s.err
}

func (s *digestSchedule) Regions(_ context.Context, team uint) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.regions[team], nil
}

func (s *digestSchedule) ReadTimes(_ context.Context, team uint, kind string) (map[string]time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if kind != service.SixtaKindDigest {
		return nil, errors.New("the schedule asked for another kind of read")
	}

	return s.digests[team], nil
}

func (s *digestSchedule) digested(team uint, database string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.digests == nil {
		s.digests = map[uint]map[string]time.Time{}
	}
	if s.digests[team] == nil {
		s.digests[team] = map[string]time.Time{}
	}
	s.digests[team][database] = at
}

type queuedDigest struct {
	team     uint
	database string
	read     sixtainputs.Read
	at       time.Time
}

// digestQueue records the reads asked for. refuse says which databases the
// pipeline would not queue, and fail which it would fail on.
type digestQueue struct {
	mu     sync.Mutex
	clock  *digestClock
	queued []queuedDigest
	refuse map[string]bool
	fail   map[string]error
	asked  int
	signal chan struct{}
}

func (q *digestQueue) QueueCollect(ctx context.Context, h *hub.Service, databaseID string, read sixtainputs.Read) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.asked++

	team, _ := auth.TeamFromContext(ctx)
	if err := q.fail[databaseID]; err != nil {
		return false, err
	}
	if q.refuse[databaseID] || h == nil {
		return false, nil
	}
	q.queued = append(q.queued, queuedDigest{team: team, database: databaseID, read: read, at: q.clock.Now()})
	if q.signal != nil {
		select {
		case q.signal <- struct{}{}:
		default:
		}
	}

	return true, nil
}

func (q *digestQueue) databases() []string {
	q.mu.Lock()
	defer q.mu.Unlock()

	out := make([]string, 0, len(q.queued))
	for _, d := range q.queued {
		out = append(out, d.database)
	}

	return out
}

// digestClock is a clock that moves only when something waits on it.
type digestClock struct {
	mu    sync.Mutex
	now   time.Time
	waits []time.Duration
}

func (c *digestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *digestClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

func (c *digestClock) Wait(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waits = append(c.waits, d)
	c.now = c.now.Add(d)

	return ctx.Err()
}

func at(hour, minute int) time.Time { return time.Date(2026, 12, 9, hour, minute, 0, 0, time.UTC) }

// digestEnvironment is one connected environment and its databases.
type digestEnvironment struct {
	name      string
	instances []engine.Instance
}

func db(environment, name, engineName string) engine.Instance {
	return engine.Instance{
		ID: environment + "/pds." + name, Name: name, Namespace: "pds", Environment: environment, Engine: engineName,
		Status: engine.Status{Phase: engine.PhaseReady},
	}
}

func digestHub(t *testing.T, environments ...digestEnvironment) *hub.Service {
	t.Helper()

	inv := hub.NewInventory(time.Hour)
	for _, e := range environments {
		inv.Register(e.name, "pds")
		inv.ApplyHeartbeat(hub.Heartbeat{Environment: e.name, Namespace: "pds", At: time.Now(), Instances: e.instances})
	}

	return hub.NewService(hub.NewMemoryStore(), inv, hub.Options{Namespace: "pds", BackupStorage: "s3"})
}

type digestScheduler struct {
	schedule  *digestSchedule
	queue     *digestQueue
	clock     *digestClock
	scheduler *service.SixtaDigests
}

func newDigestScheduler(t *testing.T, start time.Time, hubs map[uint]*hub.Service) *digestScheduler {
	t.Helper()

	w := &digestScheduler{schedule: &digestSchedule{}, clock: &digestClock{now: start}}
	for team := range hubs {
		w.schedule.teams = append(w.schedule.teams, team)
	}
	w.queue = &digestQueue{clock: w.clock}
	w.scheduler = service.NewSixtaDigests(w.schedule, w.queue,
		func(_ context.Context, team uint) (*hub.Service, error) {
			h, ok := hubs[team]
			if !ok {
				return nil, errors.New("no hub for the team")
			}

			return h, nil
		},
		service.SixtaDigestOptions{Now: w.clock.Now, Wait: w.clock.Wait},
	)

	return w
}

func (w *digestScheduler) sweepAt(t *testing.T, now time.Time) {
	t.Helper()

	w.clock.set(now)
	w.scheduler.Sweep(t.Context())
}

func oneDatabase(t *testing.T, engineName string) map[uint]*hub.Service {
	t.Helper()

	return map[uint]*hub.Service{digestTeam: digestHub(t, digestEnvironment{"spoke-a", []engine.Instance{db("spoke-a", "orders", engineName)}})}
}

const digestOrders = "spoke-a/pds.orders"

func TestSixtaDigestIsQueuedAtNineInUTCForAnEnvironmentWithoutARegion(t *testing.T) {
	w := newDigestScheduler(t, at(8, 0), oneDatabase(t, "postgresql"))

	w.sweepAt(t, at(8, 59))
	assert.Empty(t, w.queue.databases(), "not before nine")

	w.sweepAt(t, at(9, 0))
	assert.Equal(t, []string{digestOrders}, w.queue.databases())
	assert.Equal(t, sixtainputs.ReadDigest, w.queue.queued[0].read)
	assert.Equal(t, digestTeam, w.queue.queued[0].team, "the read is asked for as the Team the database belongs to")
}

func TestSixtaDigestIsQueuedAtNineInTheRegionOfAManagedEnvironment(t *testing.T) {
	hubs := map[uint]*hub.Service{digestTeam: digestHub(t,
		digestEnvironment{"berlin", []engine.Instance{db("berlin", "a", "postgresql")}},
		digestEnvironment{"virginia", []engine.Instance{db("virginia", "b", "mysql")}},
		digestEnvironment{"tokyo", []engine.Instance{db("tokyo", "c", "postgresql")}},
		digestEnvironment{"own", []engine.Instance{db("own", "d", "postgresql")}},
	)}
	w := newDigestScheduler(t, at(0, 0), hubs)
	w.schedule.regions = map[uint]map[string]string{digestTeam: {"berlin": "eu-central-1", "virginia": "us-east-1", "tokyo": "ap-northeast-1"}}

	// Nine in Tokyo is 00:00 UTC, nine in Berlin 08:00, UTC 09:00, New York 14:00.
	w.sweepAt(t, at(0, 0))
	assert.Equal(t, []string{"tokyo/pds.c"}, w.queue.databases())

	w.sweepAt(t, at(7, 59))
	assert.Equal(t, []string{"tokyo/pds.c"}, w.queue.databases())

	w.sweepAt(t, at(8, 0))
	assert.Equal(t, []string{"tokyo/pds.c", "berlin/pds.a"}, w.queue.databases())

	w.sweepAt(t, at(9, 0))
	assert.Equal(t, []string{"tokyo/pds.c", "berlin/pds.a", "own/pds.d"}, w.queue.databases())

	w.sweepAt(t, at(14, 0))
	assert.Equal(t, []string{"tokyo/pds.c", "berlin/pds.a", "own/pds.d", "virginia/pds.b"}, w.queue.databases())
}

func TestSixtaDigestFollowsTheDaylightSavingTimeOfTheRegion(t *testing.T) {
	hubs := map[uint]*hub.Service{digestTeam: digestHub(t, digestEnvironment{"berlin", []engine.Instance{db("berlin", "a", "postgresql")}})}
	w := newDigestScheduler(t, at(0, 0), hubs)
	w.schedule.regions = map[uint]map[string]string{digestTeam: {"berlin": "eu-central-1"}}

	// In July Berlin is two hours ahead of UTC, so nine there is 07:00 UTC.
	july := func(h, m int) time.Time { return time.Date(2026, 7, 8, h, m, 0, 0, time.UTC) }
	w.sweepAt(t, july(6, 59))
	assert.Empty(t, w.queue.databases())

	w.sweepAt(t, july(7, 0))
	assert.Equal(t, []string{"berlin/pds.a"}, w.queue.databases())
}

func TestSixtaDigestStaggersDatabasesTwoSecondsApart(t *testing.T) {
	hubs := map[uint]*hub.Service{
		digestTeam: digestHub(t, digestEnvironment{"spoke-a", []engine.Instance{
			db("spoke-a", "a", "postgresql"), db("spoke-a", "b", "mysql"), db("spoke-a", "c", "postgresql"),
		}}),
		digestOtherTeam: digestHub(t, digestEnvironment{"spoke-z", []engine.Instance{db("spoke-z", "z", "mysql")}}),
	}
	w := newDigestScheduler(t, at(9, 0), hubs)

	w.sweepAt(t, at(9, 0))

	assert.ElementsMatch(t, []string{"spoke-a/pds.a", "spoke-a/pds.b", "spoke-a/pds.c", "spoke-z/pds.z"}, w.queue.databases())
	assert.Equal(t, []time.Duration{2 * time.Second, 2 * time.Second, 2 * time.Second}, w.clock.waits,
		"one database every two seconds, across Teams, and no wait after the last")
	for i, queued := range w.queue.queued {
		assert.Equal(t, at(9, 0).Add(time.Duration(i)*2*time.Second), queued.at, "the %dth database", i)
	}
}

func TestSixtaDigestSkipsWhatCannotBeRead(t *testing.T) {
	notReady := db("spoke-a", "starting", "postgresql")
	notReady.Status = engine.Status{Phase: engine.PhaseProvisioning}
	deleting := db("spoke-a", "going", "mysql")
	deleting.Status = engine.Status{Phase: engine.PhaseDeleting}
	hubs := map[uint]*hub.Service{digestTeam: digestHub(t, digestEnvironment{"spoke-a", []engine.Instance{
		db("spoke-a", "mongo", "mongodb"), notReady, deleting, db("spoke-a", "orders", "postgresql"),
	}})}
	w := newDigestScheduler(t, at(9, 0), hubs)

	w.sweepAt(t, at(9, 0))

	assert.Equal(t, []string{digestOrders}, w.queue.databases(), "only a ready PostgreSQL or MySQL database")
}

func TestSixtaDigestSkipsAnEnvironmentThatIsNotConnected(t *testing.T) {
	inv := hub.NewInventory(time.Minute)
	inv.Register("gone", "pds")
	inv.ApplyHeartbeat(hub.Heartbeat{
		Environment: "gone", Namespace: "pds", At: time.Now().Add(-time.Hour),
		Instances: []engine.Instance{db("gone", "orders", "postgresql")},
	})
	hubs := map[uint]*hub.Service{digestTeam: hub.NewService(hub.NewMemoryStore(), inv, hub.Options{Namespace: "pds"})}
	w := newDigestScheduler(t, at(9, 0), hubs)

	w.sweepAt(t, at(9, 0))

	assert.Empty(t, w.queue.databases(), "an agent that has not been heard from cannot collect")
}

func TestSixtaDigestIsQueuedOncePerDay(t *testing.T) {
	w := newDigestScheduler(t, at(9, 0), oneDatabase(t, "postgresql"))

	w.sweepAt(t, at(9, 0))
	w.sweepAt(t, at(9, 1))
	w.sweepAt(t, at(11, 30))
	assert.Equal(t, []string{digestOrders}, w.queue.databases(), "a quiet database is not asked again before tomorrow")

	next := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	w.sweepAt(t, next)
	assert.Equal(t, []string{digestOrders, digestOrders}, w.queue.databases())
}

func TestSixtaDigestIsNotQueuedAgainAfterARestartOnceTheDayHasItsRead(t *testing.T) {
	hubs := oneDatabase(t, "postgresql")
	first := newDigestScheduler(t, at(9, 0), hubs)
	first.sweepAt(t, at(9, 0))
	require.Equal(t, []string{digestOrders}, first.queue.databases())

	// A new process has no memory of what the first one queued; the stored read does.
	restarted := newDigestScheduler(t, at(9, 30), hubs)
	restarted.schedule.digested(digestTeam, digestOrders, at(9, 5))
	restarted.sweepAt(t, at(9, 30))
	assert.Empty(t, restarted.queue.databases(), "yesterday's slot is done, today's digest is stored")

	// Yesterday's read does not count for today.
	other := newDigestScheduler(t, at(9, 30), hubs)
	other.schedule.digested(digestTeam, digestOrders, at(9, 0).AddDate(0, 0, -1))
	other.sweepAt(t, at(9, 30))
	assert.Equal(t, []string{digestOrders}, other.queue.databases(), "a restart after nine still makes the day's digest")
}

func TestSixtaDigestCatchesUpOnlyWhileTheDayIsYoung(t *testing.T) {
	w := newDigestScheduler(t, at(9, 0), oneDatabase(t, "postgresql"))
	w.sweepAt(t, at(15, 0))
	assert.Equal(t, []string{digestOrders}, w.queue.databases(), "six hours after nine is still the day's digest")

	late := newDigestScheduler(t, at(9, 0), oneDatabase(t, "postgresql"))
	late.sweepAt(t, at(15, 1))
	assert.Empty(t, late.queue.databases(), "a database that is only now seen waits for tomorrow's nine")
}

func TestSixtaDigestAsksTheStoreForReadsOnlyWhenADigestIsDue(t *testing.T) {
	w := newDigestScheduler(t, at(8, 0), oneDatabase(t, "postgresql"))

	w.sweepAt(t, at(8, 0))
	w.sweepAt(t, at(8, 30))

	assert.Zero(t, w.schedule.reads, "an idle minute costs no query")
}

func TestSixtaDigestIsTriedAgainWhenThePipelineQueuedNothing(t *testing.T) {
	w := newDigestScheduler(t, at(9, 0), oneDatabase(t, "postgresql"))
	w.queue.refuse = map[string]bool{digestOrders: true}

	w.sweepAt(t, at(9, 0))
	assert.Empty(t, w.queue.databases())
	assert.Empty(t, w.clock.waits, "nothing queued, nothing to space")

	w.queue.refuse = nil
	w.sweepAt(t, at(9, 1))
	assert.Equal(t, []string{digestOrders}, w.queue.databases(), "enabled a minute later, the database still gets its digest")
}

func TestSixtaDigestCarriesOnPastADatabaseThatFailed(t *testing.T) {
	hubs := map[uint]*hub.Service{digestTeam: digestHub(t, digestEnvironment{"spoke-a", []engine.Instance{
		db("spoke-a", "a", "postgresql"), db("spoke-a", "b", "postgresql"),
	}})}
	w := newDigestScheduler(t, at(9, 0), hubs)
	w.queue.fail = map[string]error{"spoke-a/pds.a": errors.New("the work queue could not save")}

	w.sweepAt(t, at(9, 0))
	assert.Equal(t, []string{"spoke-a/pds.b"}, w.queue.databases())

	w.queue.fail = nil
	w.sweepAt(t, at(9, 1))
	assert.Equal(t, []string{"spoke-a/pds.b", "spoke-a/pds.a"}, w.queue.databases(), "the failed one is tried again, the done one is not")
}

func TestSixtaDigestCarriesOnPastATeamThatFailed(t *testing.T) {
	hubs := oneDatabase(t, "postgresql")
	w := newDigestScheduler(t, at(9, 0), hubs)
	w.schedule.teams = []uint{99, digestTeam}

	w.sweepAt(t, at(9, 0))

	assert.Equal(t, []string{digestOrders}, w.queue.databases(), "a Team whose hub cannot be built is skipped, not fatal")
}

func TestSixtaDigestReadsOnlyTheTeamsTheStoreNames(t *testing.T) {
	hubs := map[uint]*hub.Service{
		digestTeam:      digestHub(t, digestEnvironment{"spoke-a", []engine.Instance{db("spoke-a", "orders", "postgresql")}}),
		digestOtherTeam: digestHub(t, digestEnvironment{"spoke-z", []engine.Instance{db("spoke-z", "orders", "postgresql")}}),
	}
	w := newDigestScheduler(t, at(9, 0), hubs)
	w.schedule.teams = []uint{digestOtherTeam}

	w.sweepAt(t, at(9, 0))

	require.Len(t, w.queue.queued, 1)
	assert.Equal(t, digestOtherTeam, w.queue.queued[0].team)
	assert.Equal(t, "spoke-z/pds.orders", w.queue.queued[0].database, "Teams with Sixta paused or disabled are not in the list, so get nothing")
}

func TestSixtaDigestDoesNothingWhenTheStoreCannotSayWhichTeamsAreEnabled(t *testing.T) {
	w := newDigestScheduler(t, at(9, 0), oneDatabase(t, "postgresql"))
	w.schedule.err = errors.New("the database is not connected yet")

	w.sweepAt(t, at(9, 0))

	assert.Empty(t, w.queue.databases())
	assert.Zero(t, w.queue.asked)
}

func TestSixtaDigestStopsStaggeringWhenTheProcessStops(t *testing.T) {
	hubs := map[uint]*hub.Service{digestTeam: digestHub(t, digestEnvironment{"spoke-a", []engine.Instance{
		db("spoke-a", "a", "postgresql"), db("spoke-a", "b", "postgresql"), db("spoke-a", "c", "postgresql"),
	}})}
	w := newDigestScheduler(t, at(9, 0), hubs)
	ctx, cancel := context.WithCancel(t.Context())
	w.scheduler = service.NewSixtaDigests(w.schedule, w.queue,
		func(context.Context, uint) (*hub.Service, error) { return hubs[digestTeam], nil },
		service.SixtaDigestOptions{Now: w.clock.Now, Wait: func(ctx context.Context, _ time.Duration) error {
			cancel()

			return ctx.Err()
		}})

	w.clock.set(at(9, 0))
	w.scheduler.Sweep(ctx)

	assert.Len(t, w.queue.databases(), 1, "the sweep ends at the wait that follows the first database")
}

func TestSixtaDigestRunSweepsUntilTheContextEnds(t *testing.T) {
	w := newDigestScheduler(t, at(9, 0), oneDatabase(t, "postgresql"))
	w.queue.signal = make(chan struct{}, 8)
	w.clock.set(at(9, 0))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	scheduler := service.NewSixtaDigests(w.schedule, w.queue,
		func(context.Context, uint) (*hub.Service, error) {
			return oneDatabase(t, "postgresql")[digestTeam], nil
		},
		service.SixtaDigestOptions{Now: w.clock.Now, Wait: w.clock.Wait, Every: time.Millisecond})

	go func() {
		scheduler.Run(ctx)
		close(done)
	}()
	select {
	case <-w.queue.signal:
	case <-time.After(10 * time.Second):
		t.Fatal("Run never swept")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop when its context ended")
	}

	assert.Equal(t, []string{digestOrders}, w.queue.databases())
}

func TestSixtaDigestSweepsDoNotOverlap(t *testing.T) {
	hubs := map[uint]*hub.Service{digestTeam: digestHub(t, digestEnvironment{"spoke-a", []engine.Instance{
		db("spoke-a", "a", "postgresql"), db("spoke-a", "b", "postgresql"),
	}})}
	w := newDigestScheduler(t, at(9, 0), hubs)
	inWait, release := make(chan struct{}), make(chan struct{})
	w.scheduler = service.NewSixtaDigests(w.schedule, w.queue,
		func(context.Context, uint) (*hub.Service, error) { return hubs[digestTeam], nil },
		service.SixtaDigestOptions{Now: w.clock.Now, Wait: func(context.Context, time.Duration) error {
			close(inWait)
			<-release

			return nil
		}})
	w.clock.set(at(9, 0))
	finished := make(chan struct{})
	go func() {
		w.scheduler.Sweep(t.Context())
		close(finished)
	}()
	<-inWait

	w.scheduler.Sweep(t.Context())
	assert.Len(t, w.queue.databases(), 1, "the second sweep found one running and did nothing")

	close(release)
	<-finished
	assert.Len(t, w.queue.databases(), 2)
}
