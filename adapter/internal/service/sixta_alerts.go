package service

import (
	"context"
	"fmt"
	"sort"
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

const (
	// sixtaAlertRecheckAfter is how long an alert fires before Sixta reads it
	// once more.
	sixtaAlertRecheckAfter = time.Hour
	// sixtaAlertFreshFor is how young an alert must be to count as having just
	// started when this process has never seen its environment's alerts. An older
	// one was already read, or was passed over, before a restart.
	sixtaAlertFreshFor = 10 * time.Minute
	// sixtaRecentChanges is how far back the history of a database is read for
	// what changed before an alert, and how many lines of it are kept.
	sixtaRecentChanges    = 24 * time.Hour
	sixtaRecentChangeRows = 8
)

// SixtaAlertReads is the pipeline as the alert watcher uses it.
type SixtaAlertReads interface {
	QueueCollect(ctx context.Context, h *hub.Service, databaseID string, read sixtainputs.Read) (bool, error)
}

// SixtaAlerts asks Sixta to diagnose an alert when it starts firing, and once
// more if it is still firing an hour later. It watches the alerts every agent
// relays on its heartbeat and keeps only which alerts it has seen. An alert read
// is never made for a repeat notification, which is the same alert on the next
// beat, or for a resolve, which is the alert leaving the list.
type SixtaAlerts struct {
	reads   SixtaAlertReads
	history *Activity
	now     func() time.Time

	mu           sync.Mutex
	environments map[sixtaEnvironment]*sixtaWatched
}

// sixtaEnvironment names an environment of one Team: two Teams may each have one
// of the same name.
type sixtaEnvironment struct {
	team uint
	name string
}

// sixtaWatched is what the watcher knows of one environment's alerts.
type sixtaWatched struct {
	alerts map[sixtaAlertKey]*sixtaAlertState
}

// sixtaAlertKey is one firing of one alert: PMM gives an alert that resolves and
// fires again a new start time.
type sixtaAlertKey struct {
	fingerprint string
	startsAt    int64
}

type sixtaAlertState struct {
	recheckAt time.Time
	rechecked bool
}

// NewSixtaAlerts returns the watcher. history is where a database's recent
// changes come from, and may be nil. now is the clock, and nil means time.Now.
func NewSixtaAlerts(reads SixtaAlertReads, history *Activity, now func() time.Time) *SixtaAlerts {
	if now == nil {
		now = time.Now
	}

	return &SixtaAlerts{reads: reads, history: history, now: now, environments: map[sixtaEnvironment]*sixtaWatched{}}
}

// Observe takes a beat the hub has accepted and queues the alert reads it calls
// for. ctx names the Team the environment belongs to and h is that Team's hub.
// Nothing here fails the heartbeat: a read that cannot be queued is logged and
// skipped until the next event.
func (a *SixtaAlerts) Observe(ctx context.Context, h *hub.Service, beat hub.Heartbeat) {
	if a == nil || h == nil {
		return
	}
	team, ok := auth.TeamFromContext(ctx)
	if !ok {
		return
	}
	// A beat that could not read monitoring says nothing about what is firing, so
	// it neither starts a read nor resolves an alert.
	reading := beat.Alerts
	if reading == nil || reading.Pending != "" {
		return
	}

	instances := h.LastInstances(beat.Environment)
	due := a.due(sixtaEnvironment{team: team, name: beat.Environment}, reading, a.now())

	byDatabase := map[string][]hub.HeartbeatAlert{}
	var order []string
	for _, alert := range due {
		id := mapToDatabase(alert.Labels, instances)
		if id == "" {
			continue
		}
		if _, seen := byDatabase[id]; !seen {
			order = append(order, id)
		}
		byDatabase[id] = append(byDatabase[id], alert)
	}

	for _, id := range order {
		a.diagnose(ctx, h, id, byDatabase[id], instances)
	}
}

// due moves the watcher on by one reading and returns the alerts to read: those
// that were not firing in the last reading, and those that have now been firing
// for an hour and were not read again yet.
func (a *SixtaAlerts) due(key sixtaEnvironment, reading *hub.HeartbeatAlerts, now time.Time) []hub.HeartbeatAlert {
	a.mu.Lock()
	defer a.mu.Unlock()

	watched, known := a.environments[key]
	if !known {
		watched = &sixtaWatched{alerts: map[sixtaAlertKey]*sixtaAlertState{}}
		a.environments[key] = watched
	}

	var due []hub.HeartbeatAlert
	firing := make(map[sixtaAlertKey]struct{}, len(reading.Items))
	for _, item := range reading.Items {
		k := sixtaAlertKey{fingerprint: item.Fingerprint, startsAt: item.StartsAt.UnixNano()}
		firing[k] = struct{}{}

		state, seen := watched.alerts[k]
		if !seen {
			state = &sixtaAlertState{recheckAt: item.StartsAt.Add(sixtaAlertRecheckAfter)}
			watched.alerts[k] = state
			// An alert that is already old on the first reading this process sees
			// was dealt with before it started, and the recheck below is its only
			// read. One that was old when its agent came back is read once now.
			if known || now.Sub(item.StartsAt) <= sixtaAlertFreshFor {
				due = append(due, item)
			}
		}
		if !state.rechecked && !now.Before(state.recheckAt) {
			state.rechecked = true
			if seen {
				due = append(due, item)
			}
		}
	}

	// An agent that cut its list leaves out alerts that are still firing, so a
	// missing one is not known to have resolved.
	if reading.Total <= len(reading.Items) {
		for k := range watched.alerts {
			if _, ok := firing[k]; !ok {
				delete(watched.alerts, k)
			}
		}
	}

	return due
}

// diagnose queues the alert read of one database for the alerts that are due on
// it, and gives the read its symptom. The symptom is set after the read is
// queued, so a database that is not read leaves none behind.
func (a *SixtaAlerts) diagnose(ctx context.Context, h *hub.Service, databaseID string, alerts []hub.HeartbeatAlert, instances []engine.Instance) {
	queued, err := a.reads.QueueCollect(ctx, h, databaseID, sixtainputs.ReadDiagnose)
	if err != nil {
		log.FromContext(ctx).Warn("an alert read was skipped", "database", databaseID, "error", err)

		return
	}
	if !queued {
		return
	}

	var instance *engine.Instance
	for i := range instances {
		if instances[i].ID == databaseID {
			instance = &instances[i]
		}
	}
	h.SetSixtaSymptom(databaseID, a.symptom(ctx, databaseID, alerts, instance))
}

// symptom is what an alert read is about, within what Sixta takes: the alerts in
// a line each, then the backup schedule, then what changed in the last day, newest
// first. What does not fit is dropped from the end.
func (a *SixtaAlerts) symptom(ctx context.Context, databaseID string, alerts []hub.HeartbeatAlert, instance *engine.Instance) string {
	lines := make([]string, 0, len(alerts)+sixtaRecentChangeRows+2)
	for _, alert := range alerts {
		lines = append(lines, sixtaAlertLine(alert))
	}
	lines = append(lines, sixtaScheduleLine(instance))
	lines = append(lines, a.recentChanges(ctx, databaseID)...)

	var out strings.Builder
	used := 0
	for i, line := range lines {
		room := sixta.MaxSymptomChars - used
		if i > 0 {
			room-- // the line break
		}
		if i > 0 && len([]rune(line)) > room || room <= 0 {
			break
		}
		if i > 0 {
			out.WriteString("\n")
			used++
		}
		line = clipRunes(line, room)
		out.WriteString(line)
		used += len([]rune(line))
	}

	return out.String()
}

// sixtaAlertLine is one alert on one line: its rule, what it says (which holds the
// threshold), the member it is about and since when.
func sixtaAlertLine(alert hub.HeartbeatAlert) string {
	member := alert.Labels["node_name"]
	if member == "" {
		member = alert.Labels["service_name"]
	}
	if member == "" {
		member = alert.Labels["instance"]
	}

	line := fmt.Sprintf("Alert %s (%s)", sixtaOneLine(alert.Rule), alert.Severity)
	if member != "" {
		line += " on " + sixtaOneLine(member)
	}
	if summary := sixtaOneLine(alert.Summary); summary != "" {
		line += ": " + summary
	}

	return line + " Firing since " + alert.StartsAt.UTC().Format("2006-01-02 15:04") + " UTC."
}

func sixtaScheduleLine(instance *engine.Instance) string {
	if instance == nil || !instance.BackupSchedule.Runs() {
		return "Backup schedule: none, backups run on demand."
	}
	schedule := instance.BackupSchedule

	return fmt.Sprintf("Backup schedule: %s (UTC).", sixtaOneLine(schedule.Cron))
}

// recentChanges is the last day's changes to a database as a line each: what
// was done and how it ended, a phase change, a restore. The words of an error or
// a message are not repeated, because nothing there is Sixta's to read. A history
// that cannot be read leaves no lines.
func (a *SixtaAlerts) recentChanges(ctx context.Context, databaseID string) []string {
	book := a.history.Book()
	if book == nil {
		return nil
	}

	page, err := book.ListEntries(ctx, HistoryQuery{DatabaseID: databaseID, Since: a.now().Add(-sixtaRecentChanges), Limit: MaxActivityEvents})
	if err != nil {
		return nil
	}

	entries := page.Entries
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].At.After(entries[j].At) })

	var lines []string
	for _, entry := range entries {
		var what string
		switch entry.Kind {
		case HistoryAction:
			what = fmt.Sprintf("%s (%s)", sixtaOneLine(entry.Action), sixtaOneLine(entry.Outcome))
		case HistoryTransition:
			what = fmt.Sprintf("phase %s to %s", sixtaOneLine(entry.FromPhase), sixtaOneLine(entry.ToPhase))
		case HistoryRestore:
			what = fmt.Sprintf("restore %s", sixtaOneLine(entry.Outcome))
		default:
			continue
		}
		if len(lines) == 0 {
			lines = append(lines, "Recent changes, newest first:")
		}
		lines = append(lines, "- "+entry.At.UTC().Format("2006-01-02 15:04")+" UTC "+what)
		if len(lines) > sixtaRecentChangeRows {
			break
		}
	}

	return lines
}

// sixtaOneLine puts any text a rule or a person wrote on one line.
func sixtaOneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
