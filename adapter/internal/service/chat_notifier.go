package service

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/log"
	"github.com/percona/pds/adapter/internal/store"
)

const (
	// notifierInterval is how often the notifier reads alert state. The agents
	// report about once a minute, so a faster pass would read the same thing.
	notifierInterval = 30 * time.Second
	// notifierReopenWindow is how long after an alert resolves that firing
	// again reopens its message instead of posting a new one.
	notifierReopenWindow = 10 * time.Minute
	// notifierTimeLayout is how a time reads in a message. Every one is UTC.
	notifierTimeLayout = "2006-01-02 15:04"
	// The widths of the columns a record keeps, in characters.
	fingerprintMax = 255
	environmentMax = 128
	channelRefMax  = 64
)

// NotifierMappings lists the channels notifications go to.
type NotifierMappings interface {
	AllMappings(ctx context.Context) ([]store.ChannelMapping, error)
}

// NotifierRecords keeps the messages the notifier has put out.
type NotifierRecords interface {
	ForTeam(ctx context.Context, team uint) ([]store.ChatNotification, error)
	Save(ctx context.Context, notification store.ChatNotification) (store.ChatNotification, error)
}

// NotifierTokens hands out the token a workspace is posted to with.
type NotifierTokens interface {
	AccessToken(ctx context.Context, organization uint) (string, error)
}

// NotifierSnapshot is what a Team's environments say is wrong right now.
type NotifierSnapshot struct {
	Report         *AlertReport
	FailedRestores []FailedRestore
}

// FailedRestore is a restore that ended in failure.
type FailedRestore struct {
	ID          string
	Environment string
	// Database is the database the restore was creating.
	Database string
	// BackupAt is when the backup it restored from was taken.
	BackupAt time.Time
}

// NotifierSource reads what a Team's environments last reported.
type NotifierSource interface {
	Snapshot(ctx context.Context, team auth.Team) (NotifierSnapshot, error)
}

// DatabaseNotifierSource reads a Team's alerts from the control plane's own
// state, the same state the console shows.
type DatabaseNotifierSource struct{ Databases *Database }

// Snapshot reads the Team's firing alerts and how each environment is
// reporting. No environment reports restores yet, so it lists no failed one.
func (s DatabaseNotifierSource) Snapshot(ctx context.Context, team auth.Team) (NotifierSnapshot, error) {
	report, err := s.Databases.Alerts(auth.WithActingTeam(ctx, team))
	if err != nil {
		return NotifierSnapshot{}, err
	}

	return NotifierSnapshot{Report: report}, nil
}

// ChatNotifierDeps are what the notifier reads and writes.
type ChatNotifierDeps struct {
	Mappings NotifierMappings
	Records  NotifierRecords
	Tokens   NotifierTokens
	Teams    SlackTeams
	Source   NotifierSource
	Out      *ChatOutbound
	// PublicURL is the address the console is served at, which links point to.
	PublicURL string
}

// ChatNotifier posts a Team's alerts to its channel as they start and resolve.
// It compares what each environment says is firing against the messages it
// already put out, so a restart posts nothing twice. It needs no model key.
type ChatNotifier struct {
	deps     ChatNotifierDeps
	now      func() time.Time
	interval time.Duration
	logger   *slog.Logger
	enabled  func(context.Context) bool

	// posted holds the records whose save failed, by Team and record key. The
	// message is out, so the next pass must not post it again while the database
	// cannot take the record.
	mu     sync.Mutex
	posted map[string]store.ChatNotification
}

// ChatNotifierOption configures a ChatNotifier.
type ChatNotifierOption func(*ChatNotifier)

// WithNotifierClock sets the clock messages and the reopen window are judged by.
func WithNotifierClock(now func() time.Time) ChatNotifierOption {
	return func(n *ChatNotifier) { n.now = now }
}

// WithNotifierLogger sets the logger. It is given reasons and ids, never a
// token or message text.
func WithNotifierLogger(logger *slog.Logger) ChatNotifierOption {
	return func(n *ChatNotifier) { n.logger = logger }
}

// WithNotifierEnabled sets the check each pass makes before it posts anything.
// A pass while it says no does nothing, so turning Slack off stops the alerts
// without a restart.
func WithNotifierEnabled(enabled func(context.Context) bool) ChatNotifierOption {
	return func(n *ChatNotifier) { n.enabled = enabled }
}

// NewChatNotifier returns the notifier.
func NewChatNotifier(deps ChatNotifierDeps, options ...ChatNotifierOption) *ChatNotifier {
	deps.PublicURL = strings.TrimRight(strings.TrimSpace(deps.PublicURL), "/")
	n := &ChatNotifier{deps: deps, now: time.Now, interval: notifierInterval, logger: slog.Default(), posted: map[string]store.ChatNotification{}}
	for _, option := range options {
		option(n)
	}

	return n
}

// Run notifies until the context ends.
func (n *ChatNotifier) Run(ctx context.Context) {
	ticker := time.NewTicker(n.interval)
	defer ticker.Stop()

	for {
		n.Notify(ctx)

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Notify makes one pass over every mapped Team. A failure for one Team is
// logged and leaves the others, and the same pass runs again next time.
func (n *ChatNotifier) Notify(ctx context.Context) {
	if n.enabled != nil && !n.enabled(ctx) {
		return
	}

	mappings, err := n.deps.Mappings.AllMappings(ctx)
	if err != nil {
		n.logger.WarnContext(ctx, "the notifier could not read the channel mappings", slog.String("cause", log.RedactText(err.Error())))

		return
	}

	teams := map[uint][]store.Team{}
	for _, mapping := range mappings {
		if _, ok := teams[mapping.OrganizationID]; !ok {
			listed, err := n.deps.Teams.Teams(ctx, mapping.OrganizationID)
			if err != nil {
				n.logger.WarnContext(ctx, "the notifier could not list the teams", slog.Uint64("organization", uint64(mapping.OrganizationID)))
			}
			teams[mapping.OrganizationID] = listed
		}
		i := slices.IndexFunc(teams[mapping.OrganizationID], func(t store.Team) bool { return t.ID == mapping.TeamID })
		if i < 0 {
			continue
		}

		n.notifyTeam(ctx, mapping, auth.Team{ID: mapping.TeamID, Name: teams[mapping.OrganizationID][i].Name})
	}
}

// teamPass is one Team's pass: what it can post to and what is already posted.
type teamPass struct {
	*ChatNotifier
	ctx     context.Context
	mapping store.ChannelMapping
	team    auth.Team
	token   string
	records map[string]store.ChatNotification
	bursts  burstPass
}

// recordKey names a record by what is stored, so an identifier longer than its
// column still finds the record it was saved as.
func recordKey(kind, fingerprint string) string {
	return kind + "\x00" + clampText(fingerprint, fingerprintMax)
}

func clampText(text string, max int) string {
	if utf8.RuneCountInString(text) <= max {
		return text
	}

	return string([]rune(text)[:max])
}

func postedKey(team uint, kind, fingerprint string) string {
	return strconv.FormatUint(uint64(team), 10) + "\x00" + recordKey(kind, fingerprint)
}

func (n *ChatNotifier) notifyTeam(ctx context.Context, mapping store.ChannelMapping, team auth.Team) {
	token, err := n.deps.Tokens.AccessToken(ctx, mapping.OrganizationID)
	if err != nil {
		n.logger.WarnContext(ctx, "the notifier has no token for a workspace",
			slog.Uint64("organization", uint64(mapping.OrganizationID)), slog.String("cause", log.RedactText(err.Error())))

		return
	}
	snapshot, err := n.deps.Source.Snapshot(ctx, team)
	if err != nil {
		n.logger.WarnContext(ctx, "the notifier could not read a team's alerts",
			slog.Uint64("team", uint64(team.ID)), slog.String("cause", log.RedactText(err.Error())))

		return
	}
	rows, err := n.deps.Records.ForTeam(ctx, team.ID)
	if err != nil {
		n.logger.WarnContext(ctx, "the notifier could not read a team's notifications",
			slog.Uint64("team", uint64(team.ID)), slog.String("cause", log.RedactText(err.Error())))

		return
	}

	pass := &teamPass{ChatNotifier: n, ctx: ctx, mapping: mapping, team: team, token: token, records: map[string]store.ChatNotification{}}
	for _, row := range rows {
		pass.records[recordKey(row.Kind, row.Fingerprint)] = row
	}
	n.mu.Lock()
	for key, row := range n.posted {
		if row.TeamID != team.ID {
			continue
		}
		if _, saved := pass.records[recordKey(row.Kind, row.Fingerprint)]; saved {
			delete(n.posted, key)

			continue
		}
		pass.records[recordKey(row.Kind, row.Fingerprint)] = row
	}
	n.mu.Unlock()

	report := snapshot.Report
	if report == nil {
		report = &AlertReport{}
	}
	pass.reporting(report)
	pass.alerts(report)
	pass.restores(snapshot.FailedRestores)
	pass.flushGroups()
}

func (p *teamPass) enabled(event string) bool { return slices.Contains(p.mapping.EventTypes, event) }

// reporting tells the channel about an environment that stopped reporting, and
// that it is reporting again. An environment that never reported has not
// stopped.
func (p *teamPass) reporting(report *AlertReport) {
	for _, env := range report.Environments {
		key := recordKey(store.NotificationReporting, env.Name)
		row, held := p.records[key]
		stopped := env.State == AlertsStale && env.ReadAt != nil

		switch {
		case stopped && (!held || row.State != store.NotificationFiring):
			if !p.enabled(SlackEventStoppedReport) {
				continue
			}
			row.Kind, row.Fingerprint, row.Environment, row.State = store.NotificationReporting, env.Name, env.Name, store.NotificationFiring
			row.StartedAt, row.ResolvedAt = env.ReadAt.UTC(), nil
			p.post(row, p.reportingCard(row, false))
		case !stopped && env.State != AlertsStale && held && row.State == store.NotificationFiring:
			now := p.now().UTC()
			row.State, row.ResolvedAt = store.NotificationResolved, &now
			p.edit(row, p.reportingCard(row, true))
		}
	}
}

// alerts posts alerts that started, reopens or resolves the ones that changed,
// and leaves alone any whose environment cannot say. Alerts held in a grouped
// message change it, and it is edited once at the end of the pass.
func (p *teamPass) alerts(report *AlertReport) {
	firing := map[string]bool{}
	var fresh []Alert
	for _, alert := range report.Alerts {
		firing[clampText(alert.ID, fingerprintMax)] = true
		event := alertEvent(alert)
		if event == "" || !p.enabled(event) {
			continue
		}

		row, held := p.records[recordKey(store.NotificationAlert, alert.ID)]
		switch {
		case !held:
			fresh = append(fresh, alert)
		case row.State == store.NotificationResolved && row.ResolvedAt != nil && p.now().Sub(*row.ResolvedAt) <= notifierReopenWindow:
			row.State, row.ResolvedAt = store.NotificationFiring, nil
			if row.BurstGroup != "" {
				p.changeGroupMember(row)
			} else {
				p.edit(row, p.alertCard(row))
			}
		case row.State == store.NotificationResolved:
			fresh = append(fresh, alert)
		}
	}
	p.startAlerts(fresh)

	states := map[string]string{}
	for _, env := range report.Environments {
		states[env.Name] = env.State
	}
	for _, row := range p.records {
		if row.Kind != store.NotificationAlert || row.State != store.NotificationFiring || firing[row.Fingerprint] {
			continue
		}
		// Only a live environment says what is not firing. One whose monitoring
		// is off still reads its backups, and one that stopped reporting says
		// nothing, so its alerts stay open.
		state := states[row.Environment]
		if state != AlertsLive && (state != AlertsOff || row.Rule != RuleBackupFailed) {
			continue
		}

		now := p.now().UTC()
		row.State, row.ResolvedAt = store.NotificationResolved, &now
		if row.BurstGroup != "" {
			p.changeGroupMember(row)

			continue
		}
		if p.edit(row, p.alertCard(row)) {
			p.reply(row, fmt.Sprintf("Resolved after %d min.", resolvedMinutes(row)))
		}
	}
}

func (p *teamPass) restores(failed []FailedRestore) {
	if !p.enabled(SlackEventRestoreFailed) {
		return
	}
	for _, restore := range failed {
		fingerprint := restore.Environment + "/" + restore.ID
		if _, held := p.records[recordKey(store.NotificationRestore, fingerprint)]; held {
			continue
		}

		row := store.ChatNotification{
			Kind: store.NotificationRestore, Fingerprint: fingerprint, Environment: restore.Environment, State: store.NotificationSent,
			Severity: hub.AlertCritical, Title: "Restore failed", Database: restore.Database, StartedAt: p.now().UTC(),
			Summary:     fmt.Sprintf("The restore of %s from the %s UTC backup failed.", restore.Database, restore.BackupAt.UTC().Format(notifierTimeLayout)),
			ActionLabel: alertCopy("view-environment"), ActionPath: environmentPath(restore.Environment),
		}
		p.post(row, p.alertCard(row))
	}
}

// post puts a message out and keeps the record of it. A message that did not go
// out leaves no record, so the next pass tries again.
func (p *teamPass) post(row store.ChatNotification, card ChatCard) {
	ref, err := p.deps.Out.Post(p.ctx, p.token, p.mapping.ChannelRef, card)
	if err != nil {
		p.failed("post", row, err)

		return
	}

	row.OrganizationID, row.TeamID, row.ChannelRef, row.MessageRef = p.mapping.OrganizationID, p.team.ID, p.mapping.ChannelRef, ref
	p.save(row)
}

// edit replaces a message and keeps the new state of its record. It reports
// whether Slack took the edit, and keeps the old state when it did not.
func (p *teamPass) edit(row store.ChatNotification, card ChatCard) bool {
	if !p.update(row, card) {
		return false
	}
	p.save(row)

	return true
}

// update replaces the message a record points at, without touching the record.
func (p *teamPass) update(row store.ChatNotification, card ChatCard) bool {
	if err := p.deps.Out.Update(p.ctx, p.token, row.ChannelRef, row.MessageRef, card); err != nil {
		p.failed("edit", row, err)

		return false
	}

	return true
}

func (p *teamPass) reply(row store.ChatNotification, text string) {
	if err := p.deps.Out.Reply(p.ctx, p.token, row.ChannelRef, row.MessageRef, text); err != nil {
		p.failed("reply", row, err)
	}
}

func (p *teamPass) save(row store.ChatNotification) {
	row.Fingerprint = clampText(row.Fingerprint, fingerprintMax)
	row.Environment = clampText(row.Environment, environmentMax)
	row.ChannelRef = clampText(row.ChannelRef, channelRefMax)
	key := postedKey(p.team.ID, row.Kind, row.Fingerprint)
	saved, err := p.deps.Records.Save(p.ctx, row)
	if err != nil {
		p.failed("save", row, err)
		p.mu.Lock()
		p.posted[key] = row
		p.mu.Unlock()
		p.records[recordKey(row.Kind, row.Fingerprint)] = row

		return
	}
	p.mu.Lock()
	delete(p.posted, key)
	p.mu.Unlock()
	p.records[recordKey(saved.Kind, saved.Fingerprint)] = saved
}

func (p *teamPass) failed(what string, row store.ChatNotification, err error) {
	p.logger.WarnContext(p.ctx, "a notification did not go out",
		slog.String("step", what), slog.String("kind", row.Kind), slog.Uint64("team", uint64(p.team.ID)),
		slog.String("cause", log.RedactText(err.Error())))
}

// alertRow is the record of an alert that has just started, reusing the row an
// earlier message of the same alert held.
func (p *teamPass) alertRow(row store.ChatNotification, alert Alert) store.ChatNotification {
	row.Kind, row.Fingerprint, row.Environment, row.State = store.NotificationAlert, alert.ID, alert.Environment, store.NotificationFiring
	row.Rule, row.Severity, row.Title, row.Summary = alert.Rule, alert.Severity, ruleTitle(alert.Rule), alert.Summary
	row.Database = alert.Labels["cluster"]
	row.ActionLabel, row.ActionPath = alert.Action.Label, actionPath(alert)
	row.StartedAt, row.ResolvedAt, row.BurstGroup = alert.StartsAt.UTC(), nil, ""

	return row
}

func (p *teamPass) fields(row store.ChatNotification) []ChatField {
	database := row.Database
	if database == "" {
		database = "None"
	}

	return []ChatField{
		{Name: "Database", Value: database},
		{Name: "Environment", Value: row.Environment},
		{Name: "Started", Value: row.StartedAt.UTC().Format(notifierTimeLayout) + " UTC"},
		{Name: "Team", Value: p.team.Name},
	}
}

// alertCard is a firing alert's message, or the resolved one once the record
// says it ended.
func (p *teamPass) alertCard(row store.ChatNotification) ChatCard {
	fields := p.fields(row)
	if row.Kind == store.NotificationRestore {
		fields = slices.DeleteFunc(fields, func(f ChatField) bool { return f.Name == "Started" })
	}

	if row.State == store.NotificationResolved && row.ResolvedAt != nil {
		fields = append(fields, ChatField{Name: "Resolved", Value: row.ResolvedAt.UTC().Format(notifierTimeLayout) + " UTC"})

		return ChatCard{
			Heading: fmt.Sprintf("✅ Resolved after %d min: %s", resolvedMinutes(row), row.Title),
			Text:    row.Summary, Fields: fields,
		}
	}

	heading := "🔴 Critical: " + row.Title
	if row.Severity != hub.AlertCritical {
		heading = "⚠️ Warning: " + row.Title
	}
	card := ChatCard{Heading: heading, Text: row.Summary, Fields: fields}
	if row.ActionLabel != "" {
		card.Button = &ChatButton{Label: row.ActionLabel, URL: p.deps.PublicURL + row.ActionPath}
	}

	return card
}

func (p *teamPass) reportingCard(row store.ChatNotification, again bool) ChatCard {
	if again {
		return ChatCard{
			Heading: fmt.Sprintf("✅ %s is reporting again. Alerts are current.", row.Environment),
			Fields:  []ChatField{{Name: "Environment", Value: row.Environment}, {Name: "Team", Value: p.team.Name}},
		}
	}

	return ChatCard{
		Heading: fmt.Sprintf("🔌 %s stopped reporting", row.Environment),
		Text:    "Its alerts may be out of date.",
		Fields: []ChatField{
			{Name: "Environment", Value: row.Environment},
			{Name: "Last reported", Value: row.StartedAt.UTC().Format(notifierTimeLayout) + " UTC"},
			{Name: "Team", Value: p.team.Name},
		},
		Button: &ChatButton{Label: alertCopy("view-environment"), URL: p.deps.PublicURL + environmentPath(row.Environment)},
	}
}

// resolvedMinutes is how long an alert lasted, in whole minutes and at least one.
func resolvedMinutes(row store.ChatNotification) int {
	if row.ResolvedAt == nil {
		return 1
	}

	return max(1, int(row.ResolvedAt.Sub(row.StartedAt).Round(time.Minute)/time.Minute))
}

// alertEvent is the mapping event an alert belongs to. Backups have their own
// whatever their severity, and an alert of any other severity has none.
func alertEvent(alert Alert) string {
	switch {
	case alert.Rule == RuleBackupFailed:
		return SlackEventBackupFailed
	case alert.Severity == hub.AlertCritical:
		return SlackEventAlertCritical
	case alert.Severity == hub.AlertWarning:
		return SlackEventAlertWarning
	default:
		return ""
	}
}

// ruleTitle names a rule the way a person reads it in a heading.
func ruleTitle(rule string) string {
	switch rule {
	case "service_down":
		return "Database is down"
	case "node_down":
		return "Database node is down"
	case "disk_used":
		return "Data volume is almost full"
	case "replication_lag":
		return "Replication is behind"
	case "connections_used":
		return "Connections are nearly exhausted"
	case RuleBackupFailed:
		return "Backup failed"
	default:
		title := strings.ReplaceAll(rule, "_", " ")
		if title == "" {
			return "Alert"
		}

		return strings.ToUpper(title[:1]) + title[1:]
	}
}

func environmentPath(environment string) string {
	return "/environments/" + url.PathEscape(environment)
}

// actionPath is where the console sends a person who follows the alert's action:
// the database for an action on one, and the environment otherwise.
func actionPath(alert Alert) string {
	switch alert.Action.Kind {
	case ActionOpenDatabase, ActionScaleStorage, ActionScaleResources, ActionViewMetrics, ActionRetryBackup:
		if path, ok := databasePath(alert.DatabaseID); ok {
			return path
		}
	}

	return environmentPath(alert.Environment)
}

// databasePath is where the console shows a database, from its id, which is
// the environment and the database's name in it.
func databasePath(id string) (string, bool) {
	environment, rest, ok := strings.Cut(id, "/")
	if !ok || environment == "" || rest == "" {
		return "", false
	}

	return "/databases/" + url.PathEscape(environment) + "/" + url.PathEscape(rest), true
}
