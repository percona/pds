package service_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

const (
	slackOff      = "Slack conversations are turned off for your organization. Contact your organization admin."
	slackReadOnly = "Changes from Slack are turned off for your organization. You can still ask questions here, or make the change in the console."
	slackTooFast  = "You're sending messages faster than PDS can answer. Try again in a few minutes."
)

// slackSettings is what the Organization allows today: the AI limit and the
// Slack conversations setting.
func (w *turnWorld) slackSettings(access, conversations string) {
	w.limits.set(store.AISettings{Access: access, SlackConversations: conversations})
}

// withChangeTools replaces the Chat with one whose own limit allows changes, so
// what a turn may do is decided by the linked person's session.
func (w *turnWorld) withChangeTools(t *testing.T, rounds ...streamRound) {
	t.Helper()

	w.completer.rounds = rounds
	w.chat = service.NewChat(newFakeChatDBs(testInstance()), nil, withTestChats(), withToolFixtures(),
		service.WithAccessLimits(&fakeLimits{settings: store.AISettings{Access: "change_delete"}}), service.WithChatCompleter(w.completer))
	w.wire(t, w.chat)
}

func TestOffRepliesWithTheFixedSentenceAndMakesNoModelCall(t *testing.T) {
	w := newTurnWorld(t)
	w.slackSettings("change_delete", store.SlackOff)

	w.say("how is orders-dev?", thread)

	assert.Equal(t, []string{slackOff}, w.said())
	assert.Empty(t, w.completer.calls)
	assert.Empty(t, w.platform.opened())
}

func TestOffKeepsTheLinkSoTheNextMessageWorksOnceItIsOnAgain(t *testing.T) {
	w := newTurnWorld(t, streamRound{deltas: []string{"Healthy."}, response: endTurn("Healthy.")})
	w.slackSettings("change_delete", store.SlackOff)
	w.say("how is orders-dev?", thread)

	w.slackSettings("change_delete", store.SlackRead)
	w.say("how is orders-dev now?", thread)

	require.Len(t, w.platform.opened(), 1)
	assert.Len(t, w.completer.calls, 1)
}

func TestReadRefusesAChangeWithTheFixedSentenceAndChangesNothing(t *testing.T) {
	w := newTurnWorld(t)
	w.withChangeTools(t,
		streamRound{response: toolUse("1", "scale_database", scaleToTwo)},
		streamRound{deltas: []string{"I could not."}, response: endTurn("I could not.")})
	w.slackSettings("change_delete", store.SlackRead)

	w.say("scale orders-dev", thread)

	require.Len(t, w.completer.calls, 2)
	results := resultsOf(w.completer.calls[1])
	require.Len(t, results, 1)
	assert.True(t, results[0].IsError)
	assert.Equal(t, slackReadOnly, results[0].Content)
	assert.Contains(t, w.said(), slackReadOnly)
}

func TestChangeLetsTheModelAskForAChange(t *testing.T) {
	w := newTurnWorld(t)
	w.withChangeTools(t, streamRound{deltas: []string{"Ok."}, response: endTurn("Ok.")})
	w.slackSettings("change_delete", store.SlackChange)

	w.say("hello", thread)

	assert.Contains(t, toolNames(w.completer.calls[0].Tools), "scale_database")
}

func TestLoweringTheSlackSettingAppliesToTheNextMessage(t *testing.T) {
	w := newTurnWorld(t, streamRound{deltas: []string{"Hi."}, response: endTurn("Hi.")})
	w.say("hello", thread)
	require.Len(t, w.completer.calls, 1)

	w.slackSettings("change_delete", store.SlackOff)
	w.say("hello again", thread)

	assert.Len(t, w.completer.calls, 1)
	assert.Equal(t, slackOff, w.said()[len(w.said())-1])
}

func TestLoweringTheAILimitAppliesToTheNextMessage(t *testing.T) {
	w := newTurnWorld(t)
	w.withChangeTools(t,
		streamRound{deltas: []string{"Ok."}, response: endTurn("Ok.")},
		streamRound{deltas: []string{"Ok."}, response: endTurn("Ok.")})
	w.say("hello", thread)
	assert.Contains(t, toolNames(w.completer.calls[0].Tools), "scale_database")

	w.slackSettings("read", store.SlackChange)
	w.say("hello again", thread)

	assert.NotContains(t, toolNames(w.completer.calls[1].Tools), "scale_database")
}

func TestRemovingTheUserFromTheTeamTakesEffectOnTheNextMessage(t *testing.T) {
	w := newTurnWorld(t)
	w.people.remove(7)

	w.say("hello", thread)

	assert.Empty(t, w.completer.calls)
	offers, _, _ := w.platform.sent()
	require.Len(t, offers, 1, "the person is offered a way to connect again")
	assert.Equal(t, "You no longer have access in PDS. Ask an admin to add you, then connect again.", offers[0].text)
}

func TestRevokingTheSessionTakesEffectOnTheNextMessage(t *testing.T) {
	w := newTurnWorld(t)
	require.NoError(t, w.oauth.UnlinkChat(t.Context(), "T0ACME", "U0ANA", ""))

	w.say("hello", thread)

	assert.Empty(t, w.completer.calls)
}

func TestMoreThanTwentyMessagesInTenMinutesFromOnePersonGetTheSlowDownSentenceAndNoModelCall(t *testing.T) {
	rounds := make([]streamRound, 20)
	for i := range rounds {
		rounds[i] = streamRound{deltas: []string{"Ok."}, response: endTurn("Ok.")}
	}
	w := newTurnWorld(t, rounds...)
	for i := range 20 {
		w.say(fmt.Sprintf("question %d", i), thread)
	}
	require.Len(t, w.completer.calls, 20)

	w.say("one too many", thread)

	assert.Len(t, w.completer.calls, 20)
	assert.Equal(t, slackTooFast, w.said()[len(w.said())-1])
}

func TestAPersonIsLetBackInOnceTenMinutesHavePassed(t *testing.T) {
	rounds := make([]streamRound, 21)
	for i := range rounds {
		rounds[i] = streamRound{deltas: []string{"Ok."}, response: endTurn("Ok.")}
	}
	w := newTurnWorld(t, rounds...)
	for i := range 21 {
		if i == 20 {
			w.now = w.now.Add(11 * time.Minute)
		}
		w.say(fmt.Sprintf("question %d", i), thread)
	}

	assert.Len(t, w.completer.calls, 21)
}

func TestMoreThanTwoHundredMessagesInAnHourFromOneWorkspaceAreRefusedWithNoModelCall(t *testing.T) {
	rounds := make([]streamRound, 200)
	for i := range rounds {
		rounds[i] = streamRound{deltas: []string{"Ok."}, response: endTurn("Ok.")}
	}
	w := newTurnWorld(t, rounds...)
	caller, err := w.oauth.AuthenticateChat(t.Context(), "T0ACME", "U0ANA")
	require.NoError(t, err)
	ask := func(user string, n int) {
		w.turns.Ask(t.Context(), service.ChatDelivery{
			WorkspaceID: "T0ACME", UserID: user, Channel: "D" + user, Thread: fmt.Sprint(n), Text: "hello",
		}, caller)
	}

	for user := range 10 {
		for n := range 20 {
			ask(fmt.Sprintf("U%d", user), n)
		}
	}
	require.Len(t, w.completer.calls, 200)

	ask("U10", 0)

	assert.Len(t, w.completer.calls, 200)
	assert.Equal(t, slackTooFast, w.said()[len(w.said())-1])
}
