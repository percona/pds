package service_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/oauth"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

// postedCard is a card the core asked the fake platform to post.
type postedCard struct {
	to   service.ChatTarget
	card service.ChatCard
	ref  string
}

// updatedCard is a card the core asked the fake platform to replace.
type updatedCard struct {
	to   service.ChatTarget
	ref  string
	card service.ChatCard
}

// cardLog is what the fake platform remembers of cards and whispers.
type cardLog struct {
	cardMu   sync.Mutex
	cards    []postedCard
	updates  []updatedCard
	whispers []said
}

func (f *fakeChatPlatform) PostCard(_ context.Context, to service.ChatTarget, card service.ChatCard) (string, error) {
	f.cardMu.Lock()
	defer f.cardMu.Unlock()
	ref := fmt.Sprintf("1700000100.%06d", len(f.cards)+1)
	f.cards = append(f.cards, postedCard{to: to, card: card, ref: ref})

	return ref, nil
}

func (f *fakeChatPlatform) UpdateCard(_ context.Context, to service.ChatTarget, ref string, card service.ChatCard) error {
	f.cardMu.Lock()
	defer f.cardMu.Unlock()
	f.updates = append(f.updates, updatedCard{to: to, ref: ref, card: card})

	return nil
}

func (f *fakeChatPlatform) Whisper(_ context.Context, to service.ChatTarget, text string) error {
	f.cardMu.Lock()
	defer f.cardMu.Unlock()
	f.whispers = append(f.whispers, said{to: to, text: text})

	return nil
}

func (f *fakeChatPlatform) posted() []postedCard {
	f.cardMu.Lock()
	defer f.cardMu.Unlock()

	return append([]postedCard(nil), f.cards...)
}

func (f *fakeChatPlatform) replaced() []updatedCard {
	f.cardMu.Lock()
	defer f.cardMu.Unlock()

	return append([]updatedCard(nil), f.updates...)
}

func (f *fakeChatPlatform) whispered() []string {
	f.cardMu.Lock()
	defer f.cardMu.Unlock()
	var texts []string
	for _, w := range f.whispers {
		texts = append(texts, w.text)
	}

	return texts
}

// approvalWorld is a linked person whose Slack turns can make changes.
type approvalWorld struct {
	*turnWorld
	api        *toolAPI
	clock      *manualClock
	chatLimits *fakeLimits
}

func newApprovalWorld(t *testing.T, rounds ...streamRound) *approvalWorld {
	t.Helper()

	w := &approvalWorld{
		turnWorld: &turnWorld{linkWorld: newLinkWorld(t), transcripts: &memoryTranscripts{}, completer: &streamingCompleter{rounds: rounds}},
		api:       newToolAPI(), clock: newManualClock(),
		chatLimits: &fakeLimits{settings: store.AISettings{Access: "change"}},
	}
	w.chat = service.NewChat(newFakeChatDBs(testInstance()), nil, withTestChats(), withTools(w.api),
		service.WithAccessLimits(w.chatLimits), service.WithChatCompleter(w.completer),
		service.WithChatClock(w.clock.Now), service.WithChatTimer(w.clock.afterFunc))
	w.wire(t, w.chat)

	w.deliver(service.ChatEventMessage)
	_, err := w.oauth.Approve(t.Context(), w.ada, w.linkToken(t), service.Consent{
		OrganizationID: 1, TeamID: 5, Grants: oauth.Grants{Access: auth.AccessChange},
	})
	require.NoError(t, err)
	w.platform.mu.Lock()
	w.platform.says, w.platform.offers = nil, nil
	w.platform.mu.Unlock()

	return w
}

// card waits for the n-th card the core posted.
func (w *approvalWorld) card(t *testing.T, n int) postedCard {
	t.Helper()

	require.Eventually(t, func() bool { return len(w.platform.posted()) >= n }, 5*time.Second, 5*time.Millisecond)

	return w.platform.posted()[n-1]
}

// press delivers a press of a card's button by a Slack account.
func (w *approvalWorld) press(user, approvalID string, approve bool) {
	w.platform.mu.Lock()
	w.platform.delivery = service.ChatDelivery{
		WorkspaceID: "T0ACME", AppID: "A0APP", Event: service.ChatEventDecision,
		UserID: user, Channel: "D0ANA", Thread: thread, ApprovalID: approvalID, Approve: approve,
	}
	w.platform.mu.Unlock()
	_, _ = w.receive(`{}`)
}

func (w *approvalWorld) waitWhisper(t *testing.T, n int) []string {
	t.Helper()

	require.Eventually(t, func() bool { return len(w.platform.whispered()) >= n }, 5*time.Second, 5*time.Millisecond)

	return w.platform.whispered()
}

func approvalIDOf(c postedCard) string { return c.card.Actions[0].Value }

func fieldsOf(card service.ChatCard) map[string]string {
	out := map[string]string{}
	for _, f := range card.Fields {
		out[f.Name] = f.Value
	}

	return out
}

func scaleRounds() []streamRound {
	return []streamRound{
		{deltas: []string{"I will scale it. "}, response: toolUse("1", "scale_database", scaleToTwo)},
		{deltas: []string{"Scaled. "}, response: endTurn("Scaled. ")},
	}
}

func TestAChangeIsPutToThePersonOnACardBelowTheStreamAndRunsWhenTheyApprove(t *testing.T) {
	w := newApprovalWorld(t, scaleRounds()...)

	w.post("scale orders-dev to 2 cpus", thread)
	card := w.card(t, 1)

	assert.Equal(t, askedIn, card.to)
	assert.Equal(t, "Scale a database", card.card.Heading)
	assert.Equal(t, map[string]string{"Database": ordersID, "CPU cores": "2"}, fieldsOf(card.card))
	assert.Equal(t, "Nothing changes until you approve. Expires at 09:15 UTC.", card.card.Text)
	require.Len(t, card.card.Actions, 2)
	assert.Equal(t, service.ChatCardAction{ID: "pds_approve", Label: "Approve", Value: approvalIDOf(card)}, card.card.Actions[0])
	assert.Equal(t, service.ChatCardAction{ID: "pds_decline", Label: "Reject", Value: approvalIDOf(card)}, card.card.Actions[1])
	assert.Empty(t, changeRequests(w.api), "nothing runs before the person presses")
	require.Len(t, w.platform.opened(), 1)
	assert.True(t, w.platform.opened()[0].stopped, "the stream stops so the card sits below it")

	w.press("U0ANA", approvalIDOf(card), true)
	w.inbound.Wait()

	sent := changeRequests(w.api)
	require.Len(t, sent, 1)
	assert.JSONEq(t, `{"cpu":2}`, sent[0].Body, "what runs is what the card showed")
	assert.Equal(t, auth.ClientSlack, sent[0].Caller.Identity.Client.Kind, "Activity records the change as Slack's")
	updates := w.platform.replaced()
	require.Len(t, updates, 1)
	assert.Equal(t, card.ref, updates[0].ref, "the card is edited in place")
	assert.Equal(t, "Approved. The change is being made.", updates[0].card.Text)
	assert.Empty(t, updates[0].card.Actions)
	assert.Equal(t, map[string]string{"Database": ordersID, "CPU cores": "2"}, fieldsOf(updates[0].card))
}

func TestARejectedCardRunsNothing(t *testing.T) {
	w := newApprovalWorld(t, scaleRounds()...)

	w.post("scale orders-dev to 2 cpus", thread)
	card := w.card(t, 1)
	w.press("U0ANA", approvalIDOf(card), false)
	w.inbound.Wait()

	assert.Empty(t, changeRequests(w.api))
	updates := w.platform.replaced()
	require.Len(t, updates, 1)
	assert.Equal(t, "Rejected. Nothing changed.", updates[0].card.Text)
	assert.Empty(t, updates[0].card.Actions)
}

func TestACreateOpenToTheInternetAsksBothQuestionsWithOnePress(t *testing.T) {
	w := newApprovalWorld(t,
		streamRound{response: toolUse("1", "create_database", `{"name":"web","environment":"spoke-a","engine":"mysql","profile":"small","sourceRanges":["0.0.0.0/0"],"acknowledgeOpenToInternet":true}`)},
		streamRound{response: endTurn("ok")})

	w.post("create web open to everyone", thread)
	card := w.card(t, 1)

	assert.Equal(t, "Anyone on the internet can try to connect.\nNothing changes until you approve. Expires at 09:15 UTC.", card.card.Text)
	assert.Equal(t, "Approve, open to the internet", card.card.Actions[0].Label)
	assert.Equal(t, "Reject", card.card.Actions[1].Label)

	w.press("U0ANA", approvalIDOf(card), false)
	w.inbound.Wait()
}

func TestOnlyTheRequesterMayPressAndTheCardStaysOpenForThem(t *testing.T) {
	w := newApprovalWorld(t, scaleRounds()...)

	w.post("scale orders-dev to 2 cpus", thread)
	card := w.card(t, 1)
	w.press("U0BOB", approvalIDOf(card), true)

	assert.Equal(t, []string{"Only the person who asked can approve this."}, w.waitWhisper(t, 1))
	assert.Empty(t, changeRequests(w.api))
	assert.Empty(t, w.platform.replaced(), "the card is untouched")

	w.press("U0ANA", approvalIDOf(card), true)
	w.inbound.Wait()

	assert.Len(t, changeRequests(w.api), 1)
}

func TestTheFirstDecisionWinsAndALaterPressRunsNothingTwice(t *testing.T) {
	for name, c := range map[string]struct {
		first, second bool
		want          string
	}{
		"approved twice":         {true, true, "Already approved."},
		"approved then rejected": {true, false, "Already approved."},
		"rejected then approved": {false, true, "Already rejected."},
	} {
		t.Run(name, func(t *testing.T) {
			w := newApprovalWorld(t, scaleRounds()...)

			w.post("scale orders-dev to 2 cpus", thread)
			card := w.card(t, 1)
			w.press("U0ANA", approvalIDOf(card), c.first)
			w.inbound.Wait()
			w.press("U0ANA", approvalIDOf(card), c.second)
			w.inbound.Wait()

			assert.Equal(t, []string{c.want}, w.platform.whispered())
			assert.Len(t, w.platform.replaced(), 1)
			if c.first {
				assert.Len(t, changeRequests(w.api), 1)
			} else {
				assert.Empty(t, changeRequests(w.api))
			}
		})
	}
}

func TestACardNotAnsweredInFifteenMinutesExpiresInPlaceAndLaterPressesAreTurnedAway(t *testing.T) {
	w := newApprovalWorld(t, scaleRounds()...)

	w.post("scale orders-dev to 2 cpus", thread)
	card := w.card(t, 1)
	w.clock.advance(15 * time.Minute)
	w.inbound.Wait()

	updates := w.platform.replaced()
	require.Len(t, updates, 1)
	assert.Equal(t, card.ref, updates[0].ref)
	assert.Equal(t, "This approval expired. Nothing changed.", updates[0].card.Text)
	assert.Empty(t, updates[0].card.Actions)

	w.press("U0ANA", approvalIDOf(card), true)

	assert.Equal(t, []string{"This request is no longer waiting. Nothing changed. Ask again."}, w.waitWhisper(t, 1))
	assert.Empty(t, changeRequests(w.api))
}

func TestAPressOnARequestTheProcessDoesNotKnowIsNoLongerWaiting(t *testing.T) {
	w := newApprovalWorld(t)

	w.press("U0ANA", "lost-in-a-restart", true)
	w.inbound.Wait()

	assert.Equal(t, []string{"This request is no longer waiting. Nothing changed. Ask again."}, w.platform.whispered())
	assert.Empty(t, changeRequests(w.api))
}

func TestAnApprovalIsCheckedAgainstTheSessionWhenPressed(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*approvalWorld)
		reason string
	}{
		"the person unlinked": {
			func(w *approvalWorld) { require.NoError(t, w.oauth.UnlinkChat(t.Context(), "T0ACME", "U0ANA", "")) },
			"Your Slack account is no longer connected to PDS.",
		},
		"the limit dropped to read": {
			func(w *approvalWorld) { w.limits.settings = store.AISettings{Access: "read"} },
			"Your access no longer allows changes.",
		},
		"the person left the team": {
			func(w *approvalWorld) { w.people.remove(7) },
			"You no longer have access in PDS. Ask an admin to add you, then connect again.",
		},
		"the person moved to another team": {
			func(w *approvalWorld) {
				w.people.mu.Lock()
				defer w.people.mu.Unlock()
				placement := w.people.placements[7]
				placement.TeamID, placement.TeamName = 6, "search"
				w.people.placements[7] = placement
				w.people.teams[1] = []auth.Team{{ID: 6, Name: "search"}}
			},
			"Your team changed. Connect again.",
		},
		"the Slack setting dropped to read": {
			func(w *approvalWorld) {
				w.limits.settings = store.AISettings{Access: "change_delete", SlackConversations: store.SlackRead}
			},
			"Changes from Slack are turned off for your organization. You can still ask questions here, or make the change in the console.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newApprovalWorld(t, scaleRounds()...)

			w.post("scale orders-dev to 2 cpus", thread)
			card := w.card(t, 1)
			c.change(w)
			w.press("U0ANA", approvalIDOf(card), true)
			w.inbound.Wait()

			assert.Empty(t, changeRequests(w.api))
			updates := w.platform.replaced()
			require.Len(t, updates, 1)
			assert.Equal(t, "Not approved. Nothing changed. "+c.reason, updates[0].card.Text)
			assert.Empty(t, updates[0].card.Actions)
		})
	}
}

func TestADeleteIsRefusedInSlackAndThePersonIsPointedToTheConsole(t *testing.T) {
	w := newApprovalWorld(t,
		streamRound{response: deleteUse("")},
		streamRound{response: endTurn("Use the console.")})
	w.chatLimits.settings = store.AISettings{Access: "change_delete"}

	w.say("delete orders-dev", thread)

	assert.Empty(t, w.platform.posted(), "no card is offered for a delete")
	assert.Empty(t, changeRequests(w.api))
	require.Len(t, w.completer.calls, 2)
	assert.Contains(t, resultsOf(w.completer.calls[1])[0].Content, "console")
	assert.Contains(t, w.said(), "Deleting a database is not available from Slack. Open the database in the console to delete it.",
		"the platform tells the person, whatever the model writes")
}

func TestNoCardIsShownWhenTheEffectiveAccessIsRead(t *testing.T) {
	w := newApprovalWorld(t, scaleRounds()...)
	w.limits.settings = store.AISettings{Access: "read", SlackConversations: store.SlackChange}

	w.say("scale orders-dev to 2 cpus", thread)

	assert.Empty(t, w.platform.posted())
	assert.Empty(t, changeRequests(w.api))
}

func TestNoCardIsShownWhenSlackConversationsIsRead(t *testing.T) {
	w := newApprovalWorld(t, scaleRounds()...)
	w.limits.settings = store.AISettings{Access: "change_delete", SlackConversations: store.SlackRead}

	w.say("scale orders-dev to 2 cpus", thread)

	assert.Empty(t, w.platform.posted())
	assert.Empty(t, changeRequests(w.api))
}
