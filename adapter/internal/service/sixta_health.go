package service

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/client/sixta"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/log"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

// The Connect tool of the health check and the names of its arguments. The tool
// and its arguments are read from Sixta's integration guide, and are the only
// place they are named: a change on Sixta's side is a change here.
const (
	SixtaToolHealthCheck = "sixta_health_check"

	sixtaArgEngine      = "engine"
	sixtaArgVersion     = "version"
	sixtaArgCPUCores    = "cpu_cores"
	sixtaArgRAMGB       = "ram_gb"
	sixtaArgWorkload    = "workload"
	sixtaArgSettings    = "settings"
	sixtaArgTxIDAge     = "transaction_id_age"
	sixtaArgInnoDB      = "innodb_status"
	sixtaWorkloadMixed  = "mixed"
	sixtaVersionSetting = "version"
	sixtaPGVersion      = "server_version"
)

var sixtaVersion = regexp.MustCompile(`^(\d+)\.(\d+)`)

// SixtaHealthCalls is the plan of the health check. It names what a database is
// (its engine, version and per-member size), how it is set up (the settings the
// agent read) and, on PostgreSQL, how close its transaction IDs are to wrapping,
// or on MySQL, the InnoDB status lines beside the settings.
// PDS records no workload for a database, so it says mixed. Anything it does
// not know is left out rather than guessed. Without the settings there is
// nothing to check, and no call is made.
func SixtaHealthCalls(in *sixtainputs.Inputs) []sixta.ToolCall {
	settings, ok := sixtaOutput(in, sixtainputs.OutputSettings)
	if !ok {
		return nil
	}

	args := map[string]any{
		sixtaArgEngine:   in.Engine,
		sixtaArgWorkload: sixtaWorkloadMixed,
		sixtaArgSettings: settings,
	}
	if version := sixtaMajorMinor(sixtaSetting(settings, sixtaPGVersion, sixtaVersionSetting)); version != "" {
		args[sixtaArgVersion] = version
	}
	if in.Sizing.CPUCores > 0 {
		args[sixtaArgCPUCores] = in.Sizing.CPUCores
	}
	if in.Sizing.MemoryGB > 0 {
		args[sixtaArgRAMGB] = in.Sizing.MemoryGB
	}
	if in.Engine == sixtainputs.EnginePostgreSQL {
		if age, ok := sixtaTransactionIDAge(in); ok {
			args[sixtaArgTxIDAge] = age
		}
	}
	if in.Engine == sixtainputs.EngineMySQL {
		if status, ok := sixtaOutput(in, sixtainputs.OutputInnoDBStatus); ok && sixtaHasRows(status) {
			args[sixtaArgInnoDB] = status
		}
	}

	return []sixta.ToolCall{{Name: SixtaToolHealthCheck, Arguments: args}}
}

// sixtaHasRows reports whether a table has a row under its header. A header
// alone tells Sixta nothing, so it is not sent.
func sixtaHasRows(table string) bool {
	return strings.Contains(strings.Trim(table, "\n"), "\n")
}

// sixtaOutput is the text of a named output that was collected.
func sixtaOutput(in *sixtainputs.Inputs, name string) (string, bool) {
	for _, out := range in.Outputs {
		if out.Name == name && out.Status == sixtainputs.StatusOK {
			return out.Text, true
		}
	}

	return "", false
}

// sixtaSetting reads the value of the first of names found in a settings table:
// a header row, then a row of tab separated columns whose first is the name and
// second the value.
func sixtaSetting(table string, names ...string) string {
	for _, line := range strings.Split(table, "\n")[1:] {
		columns := strings.Split(line, "\t")
		if len(columns) < 2 {
			continue
		}
		for _, name := range names {
			if columns[0] == name {
				return columns[1]
			}
		}
	}

	return ""
}

// sixtaMajorMinor is the first two numbers of a version, such as 16.4 from
// "16.4 (Debian 16.4-1)" and 8.0 from "8.0.36-28". A version that does not
// start with two numbers has none.
func sixtaMajorMinor(version string) string {
	m := sixtaVersion.FindStringSubmatch(strings.TrimSpace(version))
	if m == nil {
		return ""
	}

	return m[1] + "." + m[2]
}

// sixtaTransactionIDAge is the one number of the transaction ID age output.
func sixtaTransactionIDAge(in *sixtainputs.Inputs) (int64, bool) {
	text, ok := sixtaOutput(in, sixtainputs.OutputTransactionIDAge)
	if !ok {
		return 0, false
	}
	lines := strings.Split(text, "\n")
	if len(lines) < 2 {
		return 0, false
	}
	age, err := strconv.ParseInt(strings.TrimSpace(lines[1]), 10, 64)
	if err != nil || age < 0 {
		return 0, false
	}

	return age, true
}

// SixtaHealthCause is what PDS did to a database that earns it a health check.
type SixtaHealthCause string

const (
	// SixtaHealthCreated is a database created through PDS.
	SixtaHealthCreated SixtaHealthCause = "created"
	// SixtaHealthScaled is a scale applied through PDS.
	SixtaHealthScaled SixtaHealthCause = "scaled"
	// SixtaHealthRestored is a database a restore through PDS created.
	SixtaHealthRestored SixtaHealthCause = "restored"
)

// sixtaHealthWindow is how long after the change a database may still become
// ready and be read for it. A restore of a large backup is slow, a scale is not.
// After it the change is forgotten, so a later restart is not mistaken for it.
var sixtaHealthWindow = map[SixtaHealthCause]time.Duration{
	SixtaHealthCreated:  12 * time.Hour,
	SixtaHealthRestored: 12 * time.Hour,
	SixtaHealthScaled:   2 * time.Hour,
}

type sixtaHealthKey struct {
	team       uint
	databaseID string
}

// SixtaHealth queues the health check of a database when a change PDS made to
// it has finished. It reads the phase transitions the heartbeat records, and
// takes a read only for a database that PDS has just created, scaled or
// restored: a database that turns ready on its own, because a member restarted
// or the operator reconciled it, is not one. What it remembers is in memory and
// lasts as long as the process, which is as long as the change it waits on.
type SixtaHealth struct {
	reads *SixtaReads
	now   func() time.Time

	mu      sync.Mutex
	waiting map[sixtaHealthKey]time.Time
}

// NewSixtaHealth returns the trigger. With no pipeline it does nothing. now is
// the clock, and nil means time.Now.
func NewSixtaHealth(reads *SixtaReads, now func() time.Time) *SixtaHealth {
	if now == nil {
		now = time.Now
	}

	return &SixtaHealth{reads: reads, now: now, waiting: map[sixtaHealthKey]time.Time{}}
}

// Expect says PDS changed a database, and that its health is worth reading once
// it is ready. databaseID is environment/namespace.name. ctx names the Team the
// database belongs to; without one nothing is remembered.
func (h *SixtaHealth) Expect(ctx context.Context, databaseID string, cause SixtaHealthCause) {
	if h == nil || h.reads == nil {
		return
	}
	team, ok := auth.TeamFromContext(ctx)
	if !ok {
		return
	}

	now := h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sweep(now)
	h.waiting[sixtaHealthKey{team, databaseID}] = now.Add(sixtaHealthWindow[cause])
}

// Observe is called with every accepted heartbeat of an environment: the
// instances the last one listed and the ones this one does. A database that
// turns ready after a change PDS made is queued for a health check. ctx names
// the Team the environment belongs to, and hubSvc is that Team's hub.
func (h *SixtaHealth) Observe(ctx context.Context, hubSvc *hub.Service, environment string, prev, next []engine.Instance) {
	if h == nil || h.reads == nil {
		return
	}
	team, ok := auth.TeamFromContext(ctx)
	if !ok {
		return
	}

	now := h.now()
	h.mu.Lock()
	h.sweep(now)
	empty := len(h.waiting) == 0
	h.mu.Unlock()
	if empty {
		return
	}

	for _, entry := range DiffTransitions(environment, prev, next, now) {
		if entry.ToPhase != engine.PhaseReady || !h.take(team, entry.DatabaseID) {
			continue
		}
		if _, err := h.reads.QueueCollect(ctx, hubSvc, entry.DatabaseID, sixtainputs.ReadHealth); err != nil {
			log.FromContext(ctx).Warn("a sixta health check was not queued", "database", entry.DatabaseID, "error", err)
		}
	}
}

// take forgets a change and reports whether there was one.
func (h *SixtaHealth) take(team uint, databaseID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	key := sixtaHealthKey{team, databaseID}
	_, ok := h.waiting[key]
	delete(h.waiting, key)

	return ok
}

// sweep forgets the changes whose window has passed. The caller holds the lock.
func (h *SixtaHealth) sweep(now time.Time) {
	for key, until := range h.waiting {
		if !now.Before(until) {
			delete(h.waiting, key)
		}
	}
}
