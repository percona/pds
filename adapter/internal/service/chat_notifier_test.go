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
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

type fakeNotifierMappings []store.ChannelMapping

func (f fakeNotifierMappings) AllMappings(context.Context) ([]store.ChannelMapping, error) {
	return f, nil
}

// fakeNotifierRecords keeps notifications the way the table does: one per
// event of a Team.
type fakeNotifierRecords struct {
	mu   sync.Mutex
	rows []store.ChatNotification
	// saveErr fails every save.
	saveErr error
}

func (f *fakeNotifierRecords) ForTeam(_ context.Context, team uint) ([]store.ChatNotification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []store.ChatNotification
	for _, row := range f.rows {
		if row.TeamID == team {
			out = append(out, row)
		}
	}

	return out, nil
}

func (f *fakeNotifierRecords) Save(_ context.Context, n store.ChatNotification) (store.ChatNotification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.saveErr != nil {
		return store.ChatNotification{}, f.saveErr
	}

	if n.ID == 0 {
		n.ID = uint(len(f.rows) + 1)
		f.rows = append(f.rows, n)

		return n, nil
	}
	f.rows[n.ID-1] = n

	return n, nil
}

type fakeNotifierTokens struct{ err error }

func (f fakeNotifierTokens) AccessToken(_ context.Context, organization uint) (string, error) {
	if f.err != nil {
		return "", f.err
	}

	return "xoxb-org-" + string(rune('0'+organization)), nil
}

type fakeNotifierSource struct {
	mu        sync.Mutex
	snapshots map[uint]service.NotifierSnapshot
}

func (f *fakeNotifierSource) Snapshot(_ context.Context, team auth.Team) (service.NotifierSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.snapshots[team.ID], nil
}

func (f *fakeNotifierSource) set(team uint, snapshot service.NotifierSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.snapshots[team] = snapshot
}

var notifierStart = time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)

// notifierWorld is two Organizations' Teams, each mapped to its own channel,
// and a notifier that reads what a fake control plane says is firing.
type notifierWorld struct {
	t        *testing.T
	platform *recordingPlatform
	records  *fakeNotifierRecords
	source   *fakeNotifierSource
	tokens   fakeNotifierTokens
	mappings fakeNotifierMappings
	now      time.Time
}

func newNotifierWorld(t *testing.T) *notifierWorld {
	t.Helper()

	return &notifierWorld{
		t: t, platform: &recordingPlatform{}, records: &fakeNotifierRecords{}, now: notifierStart.Add(time.Minute),
		source: &fakeNotifierSource{snapshots: map[uint]service.NotifierSnapshot{}},
		mappings: fakeNotifierMappings{
			{OrganizationID: 1, TeamID: 11, ChannelRef: "C0PAYMENTS", EventTypes: []string{
				service.SlackEventAlertCritical, service.SlackEventBackupFailed, service.SlackEventRestoreFailed, service.SlackEventStoppedReport,
			}},
			{OrganizationID: 1, TeamID: 12, ChannelRef: "C0SEARCH", EventTypes: []string{service.SlackEventAlertCritical}},
		},
	}
}

func (w *notifierWorld) notifier() *service.ChatNotifier {
	teams := fakeTeams{1: {{ID: 11, OrganizationID: 1, Name: "payments"}, {ID: 12, OrganizationID: 1, Name: "search"}}}

	return service.NewChatNotifier(service.ChatNotifierDeps{
		Mappings: w.mappings, Records: w.records, Tokens: w.tokens, Teams: teams, Source: w.source,
		Out: service.NewChatOutbound(w.platform, publicURL), PublicURL: publicURL,
	}, service.WithNotifierClock(func() time.Time { return w.now }))
}

func (w *notifierWorld) notify(notifier *service.ChatNotifier) {
	w.t.Helper()
	notifier.Notify(w.t.Context())
}

func nodeDown(fingerprint string) service.Alert {
	return service.Alert{
		ID: "prod/" + fingerprint, Environment: "prod", DatabaseID: "prod/ns.orders", Rule: "node_down", Severity: hub.AlertCritical,
		Summary: "The node orders-pxc-1 stopped reporting.", StartsAt: notifierStart, Labels: map[string]string{"cluster": "orders"},
		Action: service.AlertAction{Kind: service.ActionViewEnvironment, Label: "View environment"},
	}
}

func diskUsed(fingerprint string) service.Alert {
	return service.Alert{
		ID: "prod/" + fingerprint, Environment: "prod", DatabaseID: "prod/ns.orders", Rule: "disk_used", Severity: hub.AlertWarning,
		Summary: "The data volume on orders-pxc-0 is over 85% full.", StartsAt: notifierStart, Labels: map[string]string{"cluster": "orders"},
		Action: service.AlertAction{Kind: service.ActionScaleStorage, Label: "Scale storage"},
	}
}

func backupFailed() service.Alert {
	return service.Alert{
		ID: "prod/backup_failed/prod/ns.orders", Environment: "prod", DatabaseID: "prod/ns.orders", Rule: service.RuleBackupFailed,
		Severity: hub.AlertWarning, Summary: "The newest backup of orders failed.", StartsAt: notifierStart,
		Labels: map[string]string{"cluster": "orders"}, Action: service.AlertAction{Kind: service.ActionRetryBackup, Label: "Retry backup"},
	}
}

func live(alerts ...service.Alert) service.NotifierSnapshot {
	return service.NotifierSnapshot{Report: &service.AlertReport{
		Environments: []service.AlertEnvironment{{Name: "prod", State: service.AlertsLive}}, Alerts: alerts,
	}}
}

func TestAnAlertStartingPostsOneMessageToTheTeamsChannel(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(nodeDown("abc")))

	w.notify(w.notifier())

	require.Len(t, w.platform.sent, 1)
	sent := w.platform.sent[0]
	assert.Equal(t, "post", sent.Op)
	assert.Equal(t, "C0PAYMENTS", sent.Channel)
	assert.Equal(t, "xoxb-org-1", sent.Token)
	assert.Equal(t, "🔴 Critical: Database node is down", sent.Card.Heading)
	assert.Equal(t, "The node orders-pxc-1 stopped reporting.", sent.Card.Text)
	assert.Equal(t, []service.ChatField{
		{Name: "Database", Value: "orders"}, {Name: "Environment", Value: "prod"},
		{Name: "Started", Value: "2026-01-02 03:04 UTC"}, {Name: "Team", Value: "payments"},
	}, sent.Card.Fields)
	assert.Equal(t, &service.ChatButton{Label: "View environment", URL: "https://pds.example/environments/prod"}, sent.Card.Button)
}

func TestAWarningCarriesItsEmojiAndTheConsolesActionOnTheDatabase(t *testing.T) {
	w := newNotifierWorld(t)
	w.mappings[0].EventTypes = append(w.mappings[0].EventTypes, service.SlackEventAlertWarning)
	w.source.set(11, live(diskUsed("def")))

	w.notify(w.notifier())

	require.Len(t, w.platform.sent, 1)
	card := w.platform.sent[0].Card
	assert.Equal(t, "⚠️ Warning: Data volume is almost full", card.Heading)
	assert.Equal(t, &service.ChatButton{Label: "Scale storage", URL: "https://pds.example/databases/prod/ns.orders"}, card.Button)
}

func TestAnAlertIsPostedOnlyWhenItsEventIsChecked(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(diskUsed("def"), backupFailed()))
	w.mappings[0].EventTypes = []string{service.SlackEventAlertCritical}

	w.notify(w.notifier())
	assert.Empty(t, w.platform.sent, "a warning and a failed backup are not critical")

	w.mappings[0].EventTypes = []string{service.SlackEventBackupFailed}
	w.notify(w.notifier())

	require.Len(t, w.platform.sent, 1)
	assert.Equal(t, "⚠️ Warning: Backup failed", w.platform.sent[0].Card.Heading)
	assert.Equal(t, "Retry backup", w.platform.sent[0].Card.Button.Label)
}

func TestARepeatedPassAndARestartPostNothingTwice(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(nodeDown("abc")))

	w.notify(w.notifier())
	w.notify(w.notifier())
	restarted := w.notifier()
	w.notify(restarted)

	assert.Equal(t, []string{"post"}, w.platform.ops())
}

func TestAnAlertThatResolvesEditsItsMessageAndRepliesInTheThread(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(nodeDown("abc")))
	notifier := w.notifier()
	w.notify(notifier)
	posted := w.platform.sent[0]

	w.now = notifierStart.Add(10 * time.Minute)
	w.source.set(11, live())
	w.notify(notifier)

	require.Equal(t, []string{"post", "update", "reply"}, w.platform.ops())
	update, reply := w.platform.sent[1], w.platform.sent[2]
	assert.Equal(t, posted.Ref, update.Ref)
	assert.Equal(t, "C0PAYMENTS", update.Channel)
	assert.Equal(t, "✅ Resolved after 10 min: Database node is down", update.Card.Heading)
	assert.Contains(t, update.Card.Fields, service.ChatField{Name: "Resolved", Value: "2026-01-02 03:14 UTC"})
	assert.Equal(t, posted.Ref, reply.Ref)
	assert.Equal(t, "Resolved after 10 min.", reply.Text)

	w.notify(notifier)
	assert.Len(t, w.platform.sent, 3, "a resolved alert is not edited again")
}

func TestAnAlertFiringAgainWithinTenMinutesReopensItsMessage(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(nodeDown("abc")))
	notifier := w.notifier()
	w.notify(notifier)
	w.now = notifierStart.Add(5 * time.Minute)
	w.source.set(11, live())
	w.notify(notifier)

	w.now = notifierStart.Add(12 * time.Minute)
	w.source.set(11, live(nodeDown("abc")))
	w.notify(notifier)

	require.Equal(t, []string{"post", "update", "reply", "update"}, w.platform.ops())
	reopened := w.platform.sent[3]
	assert.Equal(t, w.platform.sent[0].Ref, reopened.Ref)
	assert.Equal(t, "🔴 Critical: Database node is down", reopened.Card.Heading)
}

func TestAnAlertFiringAgainAfterTenMinutesIsANewMessage(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(nodeDown("abc")))
	notifier := w.notifier()
	w.notify(notifier)
	w.now = notifierStart.Add(5 * time.Minute)
	w.source.set(11, live())
	w.notify(notifier)

	w.now = notifierStart.Add(16 * time.Minute)
	w.source.set(11, live(nodeDown("abc")))
	w.notify(notifier)

	require.Equal(t, []string{"post", "update", "reply", "post"}, w.platform.ops())
	assert.NotEqual(t, w.platform.sent[0].Ref, w.platform.sent[3].Ref)
}

func TestAFailedRestorePostsOnce(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, service.NotifierSnapshot{
		Report:         &service.AlertReport{Environments: []service.AlertEnvironment{{Name: "prod", State: service.AlertsLive}}},
		FailedRestores: []service.FailedRestore{{ID: "r1", Environment: "prod", Database: "orders-copy", BackupAt: notifierStart}},
	})
	notifier := w.notifier()

	w.notify(notifier)
	w.notify(notifier)

	require.Len(t, w.platform.sent, 1)
	card := w.platform.sent[0].Card
	assert.Equal(t, "🔴 Critical: Restore failed", card.Heading)
	assert.Equal(t, "The restore of orders-copy from the 2026-01-02 03:04 UTC backup failed.", card.Text)
	assert.Equal(t, "C0PAYMENTS", w.platform.sent[0].Channel)
}

func TestAFailedRestoreIsLeftOutWhenItsEventIsUnchecked(t *testing.T) {
	w := newNotifierWorld(t)
	w.mappings[0].EventTypes = []string{service.SlackEventAlertCritical}
	w.source.set(11, service.NotifierSnapshot{FailedRestores: []service.FailedRestore{{ID: "r1", Environment: "prod", Database: "orders-copy", BackupAt: notifierStart}}})

	w.notify(w.notifier())

	assert.Empty(t, w.platform.sent)
}

func staleEnvironment(readAt *time.Time) service.NotifierSnapshot {
	return service.NotifierSnapshot{Report: &service.AlertReport{
		Environments: []service.AlertEnvironment{{Name: "prod", State: service.AlertsStale, ReadAt: readAt}},
	}}
}

func TestAnEnvironmentThatStopsReportingGetsOneMessageAndItsAlertsStayOpen(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(nodeDown("abc")))
	notifier := w.notifier()
	w.notify(notifier)

	readAt := notifierStart.Add(time.Minute)
	w.now = notifierStart.Add(20 * time.Minute)
	w.source.set(11, staleEnvironment(&readAt))
	w.notify(notifier)
	w.notify(notifier)

	require.Equal(t, []string{"post", "post"}, w.platform.ops(), "the alert is neither resolved nor edited")
	card := w.platform.sent[1].Card
	assert.Equal(t, "🔌 prod stopped reporting", card.Heading)
	assert.Equal(t, "Its alerts may be out of date.", card.Text)
}

func TestAnEnvironmentThatNeverReportedIsNotOneThatStopped(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, staleEnvironment(nil))

	w.notify(w.notifier())

	assert.Empty(t, w.platform.sent)
}

func TestWhenTheEnvironmentReportsAgainItsMessageIsEditedAndComparisonResumes(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(nodeDown("abc")))
	notifier := w.notifier()
	w.notify(notifier)
	readAt := notifierStart.Add(time.Minute)
	w.now = notifierStart.Add(20 * time.Minute)
	w.source.set(11, staleEnvironment(&readAt))
	w.notify(notifier)
	stopped := w.platform.sent[1]

	w.now = notifierStart.Add(30 * time.Minute)
	w.source.set(11, live())
	w.notify(notifier)

	require.Equal(t, []string{"post", "post", "update", "update", "reply"}, w.platform.ops())
	again := w.platform.sent[2]
	assert.Equal(t, stopped.Ref, again.Ref)
	assert.Equal(t, "✅ prod is reporting again. Alerts are current.", again.Card.Heading)
	assert.Equal(t, "✅ Resolved after 30 min: Database node is down", w.platform.sent[3].Card.Heading)
}

func TestAnEnvironmentWithMonitoringOffOnlyResolvesWhatItStillReads(t *testing.T) {
	w := newNotifierWorld(t)
	w.mappings[0].EventTypes = append(w.mappings[0].EventTypes, service.SlackEventAlertWarning)
	w.source.set(11, live(nodeDown("abc"), backupFailed()))
	notifier := w.notifier()
	w.notify(notifier)
	require.Len(t, w.platform.sent, 2)

	w.now = notifierStart.Add(10 * time.Minute)
	w.source.set(11, service.NotifierSnapshot{Report: &service.AlertReport{
		Environments: []service.AlertEnvironment{{Name: "prod", State: service.AlertsOff}},
	}})
	w.notify(notifier)

	require.Equal(t, []string{"post", "post", "update", "reply"}, w.platform.ops())
	assert.Equal(t, "✅ Resolved after 10 min: Backup failed", w.platform.sent[2].Card.Heading, "the backup alert comes from the heartbeat, not monitoring")
}

func TestOneTeamsNotificationNeverReachesAnotherTeamsChannel(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(nodeDown("abc")))
	w.source.set(12, live(nodeDown("xyz")))

	w.notify(w.notifier())

	require.Len(t, w.platform.sent, 2)
	byChannel := map[string]service.ChatCard{}
	for _, sent := range w.platform.sent {
		byChannel[sent.Channel] = sent.Card
	}
	assert.Contains(t, byChannel["C0PAYMENTS"].Fields, service.ChatField{Name: "Team", Value: "payments"})
	assert.Contains(t, byChannel["C0SEARCH"].Fields, service.ChatField{Name: "Team", Value: "search"})
}

func TestATeamWithoutAMappingHearsNothing(t *testing.T) {
	w := newNotifierWorld(t)
	w.mappings = w.mappings[:1]
	w.source.set(12, live(nodeDown("xyz")))

	w.notify(w.notifier())

	assert.Empty(t, w.platform.sent)
}

func TestNoNotificationMentionsEveryoneOrCarriesACredential(t *testing.T) {
	w := newNotifierWorld(t)
	alert := nodeDown("abc")
	alert.Summary = "@here the node is down, password: hunter2 and see https://evil.example/x"
	w.source.set(11, live(alert))

	w.notify(w.notifier())

	require.Len(t, w.platform.sent, 1)
	text := w.platform.sent[0].Card.Text
	assert.NotContains(t, text, "@here")
	assert.NotContains(t, text, "hunter2")
	assert.NotContains(t, text, "https://evil.example")
}

func TestABrokenConnectionPostsNothingAndRecoversWhenItIsFixed(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(nodeDown("abc")))
	w.tokens = fakeNotifierTokens{err: service.ErrSlackBroken}
	notifier := w.notifier()
	w.notify(notifier)
	assert.Empty(t, w.platform.sent)

	w.tokens = fakeNotifierTokens{}
	fixed := w.notifier()
	w.notify(fixed)

	assert.Equal(t, []string{"post"}, w.platform.ops())
}

func TestAPostSlackRefusedIsTriedAgainOnTheNextPass(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(nodeDown("abc")))
	w.platform.postErr = errors.New("slack refused")
	notifier := w.notifier()
	w.notify(notifier)
	assert.Empty(t, w.platform.sent)

	w.platform.postErr = nil
	w.notify(notifier)

	assert.Equal(t, []string{"post"}, w.platform.ops())
}

func TestNothingIsPostedWhileSlackIsOff(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(nodeDown("abc")))
	enabled := false
	teams := fakeTeams{1: {{ID: 11, OrganizationID: 1, Name: "payments"}, {ID: 12, OrganizationID: 1, Name: "search"}}}
	notifier := service.NewChatNotifier(service.ChatNotifierDeps{
		Mappings: w.mappings, Records: w.records, Tokens: w.tokens, Teams: teams, Source: w.source,
		Out: service.NewChatOutbound(w.platform, publicURL), PublicURL: publicURL,
	}, service.WithNotifierClock(func() time.Time { return w.now }),
		service.WithNotifierEnabled(func(context.Context) bool { return enabled }))

	w.notify(notifier)
	assert.Empty(t, w.platform.sent)

	enabled = true
	w.notify(notifier)
	assert.Len(t, w.platform.sent, 1)
}

func TestAFailedSaveDoesNotRepostTheAlertEveryPass(t *testing.T) {
	w := newNotifierWorld(t)
	w.records.saveErr = errors.New("database is down")
	w.source.set(11, live(nodeDown("abc")))
	notifier := w.notifier()

	w.notify(notifier)
	w.notify(notifier)
	w.notify(notifier)

	assert.Len(t, w.platform.sent, 1, "the message went out once, and the pass after a failed save remembers it")
}

func TestAnAlertWithAnOverlongIdIsStoredAndNotPostedTwice(t *testing.T) {
	w := newNotifierWorld(t)
	alert := nodeDown(strings.Repeat("f", 400))
	alert.Environment = strings.Repeat("e", 300)
	w.source.set(11, live(alert))
	notifier := w.notifier()

	w.notify(notifier)
	w.notify(notifier)

	assert.Len(t, w.platform.sent, 1)
	require.Len(t, w.records.rows, 1)
	assert.Len(t, w.records.rows[0].Fingerprint, 255)
	assert.Len(t, w.records.rows[0].Environment, 128)
}
