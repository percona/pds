package service_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

// burstAlert is a node alert on database db<i> of an environment.
func burstAlert(environment string, i int, severity string, startsAt time.Time) service.Alert {
	return service.Alert{
		ID: fmt.Sprintf("%s/fp%02d", environment, i), Environment: environment, DatabaseID: environment + "/ns.db", Rule: "node_down",
		Severity: severity, Summary: "A node stopped reporting.", StartsAt: startsAt,
		Labels: map[string]string{"cluster": fmt.Sprintf("db%02d", i)},
		Action: service.AlertAction{Kind: service.ActionViewEnvironment, Label: "View environment"},
	}
}

func burstOf(environment string, n int) []service.Alert {
	alerts := make([]service.Alert, 0, n)
	for i := 1; i <= n; i++ {
		alerts = append(alerts, burstAlert(environment, i, hub.AlertCritical, notifierStart))
	}

	return alerts
}

func lines(card service.ChatCard) []string { return strings.Split(card.Text, "\n") }

func TestFiveNewAlertsInOneEnvironmentAreFiveMessages(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(burstOf("prod", 5)...))

	w.notify(w.notifier())

	assert.Equal(t, []string{"post", "post", "post", "post", "post"}, w.platform.ops())
}

func TestTheSixthNewAlertOpensOneGroupHoldingAllOfThem(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(burstOf("prod", 6)...))

	w.notify(w.notifier())

	require.Len(t, w.platform.sent, 1)
	card := w.platform.sent[0].Card
	assert.Equal(t, "🔴 6 new alerts on prod in the last minute", card.Heading)
	assert.Len(t, lines(card), 6)
	assert.Equal(t, "🔴 Critical: Database node is down on db01", lines(card)[0])
	assert.Equal(t, &service.ChatButton{Label: "Open environment", URL: "https://pds.example/environments/prod"}, card.Button)

	rows, err := w.records.ForTeam(t.Context(), 11)
	require.NoError(t, err)
	require.Len(t, rows, 6)
	for _, row := range rows {
		assert.Equal(t, "ts-1", row.MessageRef)
		assert.Equal(t, rows[0].BurstGroup, row.BurstGroup)
		assert.NotEmpty(t, row.BurstGroup)
	}
}

func TestAGroupListsTwentyAlertsCriticalFirstThenSaysHowManyMore(t *testing.T) {
	w := newNotifierWorld(t)
	w.mappings[0].EventTypes = append(w.mappings[0].EventTypes, service.SlackEventAlertWarning)
	var alerts []service.Alert
	for i := 1; i <= 15; i++ {
		alerts = append(alerts, burstAlert("prod", i, hub.AlertWarning, notifierStart))
	}
	for i := 16; i <= 25; i++ {
		alerts = append(alerts, burstAlert("prod", i, hub.AlertCritical, notifierStart))
	}
	w.source.set(11, live(alerts...))

	w.notify(w.notifier())

	require.Len(t, w.platform.sent, 1)
	card := w.platform.sent[0].Card
	assert.Equal(t, "🔴 25 new alerts on prod in the last minute", card.Heading)
	got := lines(card)
	require.Len(t, got, 21)
	assert.True(t, strings.HasPrefix(got[9], "🔴 Critical"))
	assert.True(t, strings.HasPrefix(got[10], "⚠️ Warning"))
	assert.Equal(t, "and 5 more", got[20])
}

func TestAResolvingAlertEditsItsLineAndTheCountWithoutAReply(t *testing.T) {
	w := newNotifierWorld(t)
	alerts := burstOf("prod", 6)
	w.source.set(11, live(alerts...))
	notifier := w.notifier()
	w.notify(notifier)

	w.now = w.now.Add(3 * time.Minute)
	w.source.set(11, live(alerts[1:]...))
	w.notify(notifier)

	require.Len(t, w.platform.sent, 2)
	update := w.platform.sent[1]
	assert.Equal(t, "update", update.Op)
	assert.Equal(t, "ts-1", update.Ref)
	assert.Equal(t, "🔴 6 new alerts on prod in the last minute: 1 of 6 resolved", update.Card.Heading)
	assert.Equal(t, "✅ Resolved after 4 min: Database node is down on db01", lines(update.Card)[0])
}

func TestTheLastResolvedAlertClosesTheGroupWithOneThreadReply(t *testing.T) {
	w := newNotifierWorld(t)
	alerts := burstOf("prod", 6)
	w.source.set(11, live(alerts...))
	notifier := w.notifier()
	w.notify(notifier)

	w.now = w.now.Add(4 * time.Minute)
	w.source.set(11, live())
	w.notify(notifier)

	require.Equal(t, []string{"post", "update", "reply"}, w.platform.ops())
	assert.Equal(t, "✅ All 6 resolved", w.platform.sent[1].Card.Heading)
	assert.Equal(t, "All resolved after 5 min.", w.platform.sent[2].Text)
	assert.Equal(t, "ts-1", w.platform.sent[2].Ref)
}

func TestAnAlertFiringAgainWithinTenMinutesPutsItsLineBackInTheGroup(t *testing.T) {
	w := newNotifierWorld(t)
	alerts := burstOf("prod", 6)
	w.source.set(11, live(alerts...))
	notifier := w.notifier()
	w.notify(notifier)
	w.now = w.now.Add(2 * time.Minute)
	w.source.set(11, live(alerts[1:]...))
	w.notify(notifier)

	w.now = w.now.Add(5 * time.Minute)
	w.source.set(11, live(alerts...))
	w.notify(notifier)

	require.Equal(t, []string{"post", "update", "update"}, w.platform.ops())
	reopened := w.platform.sent[2].Card
	assert.Equal(t, "🔴 6 new alerts on prod in the last minute", reopened.Heading)
	assert.Equal(t, "🔴 Critical: Database node is down on db01", lines(reopened)[0])
}

func TestAnAlertAfterTheMinuteGetsItsOwnMessage(t *testing.T) {
	w := newNotifierWorld(t)
	alerts := burstOf("prod", 6)
	w.source.set(11, live(alerts...))
	notifier := w.notifier()
	w.notify(notifier)

	late := burstAlert("prod", 7, hub.AlertCritical, notifierStart.Add(5*time.Minute))
	w.source.set(11, live(append(alerts, late)...))
	w.notify(notifier)

	require.Equal(t, []string{"post", "post"}, w.platform.ops())
	assert.Equal(t, "🔴 Critical: Database node is down", w.platform.sent[1].Card.Heading)
}

func TestAnAlertInTheGroupsMinuteJoinsTheGroupInsteadOfPostingAgain(t *testing.T) {
	w := newNotifierWorld(t)
	alerts := burstOf("prod", 6)
	w.source.set(11, live(alerts...))
	notifier := w.notifier()
	w.notify(notifier)

	seventh := burstAlert("prod", 7, hub.AlertCritical, notifierStart.Add(30*time.Second))
	w.source.set(11, live(append(alerts, seventh)...))
	w.notify(notifier)

	require.Equal(t, []string{"post", "update"}, w.platform.ops())
	assert.Equal(t, "🔴 7 new alerts on prod in the last minute", w.platform.sent[1].Card.Heading)
}

func TestAlertsSplitAcrossEnvironmentsAreNotGrouped(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(append(burstOf("prod", 3), burstOf("stage", 3)...)...))

	w.notify(w.notifier())

	assert.Len(t, w.platform.sent, 6)
}

func TestAGroupSurvivesARestartWithoutPostingAgain(t *testing.T) {
	w := newNotifierWorld(t)
	w.source.set(11, live(burstOf("prod", 6)...))
	w.notify(w.notifier())

	w.notify(w.notifier())

	assert.Equal(t, []string{"post"}, w.platform.ops())
	rows, err := w.records.ForTeam(t.Context(), 11)
	require.NoError(t, err)
	for _, row := range rows {
		assert.Equal(t, store.NotificationFiring, row.State)
	}
}
