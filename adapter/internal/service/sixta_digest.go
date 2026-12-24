package service

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/log"
	"github.com/percona/pds/adapter/internal/sixtainputs"
	"github.com/percona/pds/adapter/internal/store"
)

const (
	// SixtaDigestHour is the hour of the day, in the environment's own time
	// zone, at which a database's daily digest starts.
	SixtaDigestHour = 9
	// SixtaDigestStagger is the pause between one database's digest and the
	// next, so a region's nine o'clock is not a burst of reads for Sixta.
	SixtaDigestStagger = 2 * time.Second
	// SixtaDigestEvery is how often the schedule looks for digests that are due.
	SixtaDigestEvery = time.Minute
	// SixtaDigestCatchUp is how long after its hour a digest that was missed,
	// because the control plane was down or a database was not ready, is still
	// made. A database that first shows later waits for the next day.
	SixtaDigestCatchUp = 6 * time.Hour

	// sixtaDigestMemory is how long the schedule remembers having asked, so
	// the memory of databases that are gone does not grow without end.
	sixtaDigestMemory = 48 * time.Hour
)

// SixtaDigestSchedule is what the schedule reads from the control plane's own
// database.
type SixtaDigestSchedule interface {
	// EnabledTeams lists the Teams of Organizations whose Sixta connection is
	// enabled. A paused or disabled Organization has none.
	EnabledTeams(ctx context.Context) ([]uint, error)
	// Regions maps each of the Team's managed environments to its AWS region.
	// An environment PDS did not create is not in it.
	Regions(ctx context.Context, team uint) (map[string]string, error)
	// ReadTimes maps each database of the Team to when its latest read of the
	// kind was made.
	ReadTimes(ctx context.Context, team uint, kind string) (map[string]time.Time, error)
}

// SixtaDigestQueue is the pipeline as the schedule uses it. *SixtaReads is the
// implementation, and it decides whether a read can be made at all.
type SixtaDigestQueue interface {
	QueueCollect(ctx context.Context, h *hub.Service, databaseID string, read sixtainputs.Read) (bool, error)
}

// SixtaDigestHubs returns a Team's hub service.
type SixtaDigestHubs func(ctx context.Context, team uint) (*hub.Service, error)

// SixtaDigestOptions configures the schedule.
type SixtaDigestOptions struct {
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// Wait pauses for d, or until ctx ends, and returns the context's error if
	// it did. Nil waits on a timer.
	Wait func(ctx context.Context, d time.Duration) error
	// Every is how often Run sweeps. Zero means SixtaDigestEvery.
	Every time.Duration
}

// SixtaDigests makes the daily read of every busy database. Each day, at nine
// in the zone of the environment's AWS region (UTC for an environment PDS did
// not create), it asks the agent of each PostgreSQL and MySQL database of an
// Organization with Sixta enabled for the digest inputs, one database every
// SixtaDigestStagger. It decides nothing about traffic: the digest's plan skips
// a database whose collected statistics are quiet or missing.
//
// A day's digest is made once. The latest stored digest says it was, so a
// restart does not repeat it, and what the schedule asked this run keeps a
// database that has no digest to store, being quiet, from being asked again
// until the next day. The control plane runs one replica, so nothing else
// guards against two sweeps: the work queue holds one outstanding read for a
// database, and the sweeps of a process never overlap.
type SixtaDigests struct {
	schedule SixtaDigestSchedule
	queue    SixtaDigestQueue
	hubFor   SixtaDigestHubs
	opts     SixtaDigestOptions

	running sync.Mutex
	mu      sync.Mutex
	asked   map[digestKey]time.Time
}

// digestKey names a database of a Team.
type digestKey struct {
	team     uint
	database string
}

// NewSixtaDigests returns the schedule.
func NewSixtaDigests(schedule SixtaDigestSchedule, queue SixtaDigestQueue, hubFor SixtaDigestHubs, opts SixtaDigestOptions) *SixtaDigests {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Wait == nil {
		opts.Wait = sleep
	}
	if opts.Every <= 0 {
		opts.Every = SixtaDigestEvery
	}

	return &SixtaDigests{schedule: schedule, queue: queue, hubFor: hubFor, opts: opts, asked: map[digestKey]time.Time{}}
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Run sweeps now and then every opts.Every until ctx ends.
func (d *SixtaDigests) Run(ctx context.Context) {
	if d == nil {
		return
	}

	ticker := time.NewTicker(d.opts.Every)
	defer ticker.Stop()

	for {
		d.Sweep(ctx)

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// dueDigest is a database whose digest is due.
type dueDigest struct {
	ctx  context.Context
	hub  *hub.Service
	key  digestKey
	slot time.Time
}

// Sweep queues the digests that are due, one database every SixtaDigestStagger.
// A sweep that finds another running does nothing. It returns when the
// digests are queued or ctx ends, and what cannot be read or queued is logged
// and tried again by the next sweep.
func (d *SixtaDigests) Sweep(ctx context.Context) {
	if d == nil || !d.running.TryLock() {
		return
	}
	defer d.running.Unlock()

	now := d.opts.Now()
	teams, err := d.schedule.EnabledTeams(ctx)
	if err != nil {
		d.warn(ctx, "the sixta digest schedule could not list the teams with sixta enabled", err)

		return
	}

	var due []dueDigest
	for _, team := range teams {
		due = append(due, d.dueFor(ctx, team, now)...)
	}

	d.queueAll(ctx, due)
	d.forget(now)
}

// dueFor finds the Team's databases whose digest is due at now.
func (d *SixtaDigests) dueFor(ctx context.Context, team uint, now time.Time) []dueDigest {
	ctx = auth.WithTeam(ctx, team)

	h, err := d.hubFor(ctx, team)
	if err != nil {
		d.warn(ctx, "the sixta digest schedule could not reach a team's databases", err, "team", team)

		return nil
	}
	if h == nil {
		return nil
	}

	candidates := digestCandidates(h)
	if len(candidates) == 0 {
		return nil
	}

	regions, err := d.schedule.Regions(ctx, team)
	if err != nil {
		d.warn(ctx, "the sixta digest schedule could not read the regions of a team's environments", err, "team", team)

		return nil
	}

	var due []dueDigest
	for _, c := range candidates {
		slot := digestSlot(now, SixtaDigestZone(regions[c.environment]))
		key := digestKey{team: team, database: c.id}
		if now.Sub(slot) > SixtaDigestCatchUp || !d.askedBefore(key, slot) {
			continue
		}
		due = append(due, dueDigest{ctx: ctx, hub: h, key: key, slot: slot})
	}
	if len(due) == 0 {
		return nil
	}

	made, err := d.schedule.ReadTimes(ctx, team, SixtaKindDigest)
	if err != nil {
		d.warn(ctx, "the sixta digest schedule could not read when a team's databases were last read", err, "team", team)

		return nil
	}

	pending := due[:0]
	for _, c := range due {
		if at, ok := made[c.key.database]; ok && !at.Before(c.slot) {
			d.remember(c.key, c.slot)

			continue
		}
		pending = append(pending, c)
	}

	return pending
}

// digestCandidate is a database that could have a digest: a ready PostgreSQL
// or MySQL database of an environment that is connected.
type digestCandidate struct {
	environment string
	id          string
}

func digestCandidates(h *hub.Service) []digestCandidate {
	var out []digestCandidate

	for _, env := range h.Environments() {
		if env.Status != hub.StatusConnected {
			continue
		}
		for _, inst := range h.LastInstances(env.Name) {
			if inst.Engine != sixtainputs.EnginePostgreSQL && inst.Engine != sixtainputs.EngineMySQL {
				continue
			}
			if inst.Status.Phase != engine.PhaseReady || inst.Name == "" {
				continue
			}
			namespace := inst.Namespace
			if namespace == "" {
				namespace = env.Namespace
			}
			if namespace == "" {
				continue
			}
			out = append(out, digestCandidate{environment: env.Name, id: hub.JoinID(env.Name, namespace, inst.Name)})
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })

	return out
}

// digestSlot is the latest start of a digest, nine o'clock in zone, that is not
// after now.
func digestSlot(now time.Time, zone *time.Location) time.Time {
	local := now.In(zone)
	slot := time.Date(local.Year(), local.Month(), local.Day(), SixtaDigestHour, 0, 0, 0, zone)
	if slot.After(now) {
		slot = time.Date(local.Year(), local.Month(), local.Day()-1, SixtaDigestHour, 0, 0, 0, zone)
	}

	return slot
}

// queueAll asks for each due digest, pausing SixtaDigestStagger between one
// queued digest and the next attempt.
func (d *SixtaDigests) queueAll(ctx context.Context, due []dueDigest) {
	queuedBefore := false

	for _, c := range due {
		if queuedBefore {
			if err := d.opts.Wait(ctx, SixtaDigestStagger); err != nil {
				return
			}
		}

		queued, err := d.queue.QueueCollect(c.ctx, c.hub, c.key.database, sixtainputs.ReadDigest)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				d.warn(c.ctx, "a sixta digest could not be queued", err, "database", c.key.database)
			}

			continue
		}
		if !queued {
			continue
		}

		d.remember(c.key, c.slot)
		queuedBefore = true
	}
}

func (d *SixtaDigests) askedBefore(key digestKey, slot time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	at, ok := d.asked[key]

	return !ok || at.Before(slot)
}

func (d *SixtaDigests) remember(key digestKey, slot time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.asked[key] = slot
}

func (d *SixtaDigests) forget(now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()

	for key, slot := range d.asked {
		if now.Sub(slot) > sixtaDigestMemory {
			delete(d.asked, key)
		}
	}
}

// warn logs what the schedule could not do. Nothing here reaches a customer. A
// database that has not connected yet is the start of a process, not a fault.
func (d *SixtaDigests) warn(ctx context.Context, message string, err error, attrs ...any) {
	logger := log.FromContext(ctx)
	attrs = append(attrs, "error", err.Error())

	if errors.Is(err, store.ErrNotConnected) {
		logger.DebugContext(ctx, message, attrs...)

		return
	}

	logger.WarnContext(ctx, message, attrs...)
}
