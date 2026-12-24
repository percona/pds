package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/store"
)

// What a card says to the person, in the console card's own words.
const (
	cardOpenWarning   = "Anyone on the internet can try to connect."
	cardApprove       = "Approve"
	cardApproveOpen   = "Approve, open to the internet"
	cardReject        = "Reject"
	cardApproved      = "Approved. The change is being made."
	cardRejected      = "Rejected. Nothing changed."
	cardExpired       = "This approval expired. Nothing changed."
	cardCancelled     = "Cancelled. Nothing changed."
	cardNotApproved   = "Not approved. Nothing changed."
	cardOnlyAsker     = "Only the person who asked can approve this."
	cardAlreadyOK     = "Already approved."
	cardAlreadyNo     = "Already rejected."
	cardNoLongerOpen  = "This request is no longer waiting. Nothing changed. Ask again."
	cardNotLinked     = "Your Slack account is no longer connected to PDS."
	cardNoChangeTier  = "Your access no longer allows changes."
	cardCheckFailed   = "PDS could not check your access just now."
	cardRemembered    = time.Hour
	cardOutcomeClosed = "closed"
)

// turnCard is an approval card posted in a conversation. It lives beside the
// approval it answers, in memory, and is forgotten with it.
type turnCard struct {
	to       ChatTarget
	identity auth.Identity
	approval ChatApproval

	mu  sync.Mutex
	ref string
	// outcome is how the card was answered once it was: approved, rejected, or
	// closed for an approval that expired or was cancelled.
	outcome string
	// note is why an approval was refused at press time.
	note string
}

// showCard posts the card for an approval the model asked for and remembers
// it. A card that cannot be posted ends the approval, so a change is never left
// waiting on a person who cannot see it.
func (t *ChatTurns) showCard(ctx context.Context, to ChatTarget, who auth.Identity, approval ChatApproval) {
	card := &turnCard{to: to, identity: who, approval: approval}
	card.mu.Lock()
	defer card.mu.Unlock()
	t.remember(approval.ID, card)

	ref, err := t.out.PostCard(ctx, to, openCard(approval))
	if err != nil {
		t.logger.WarnContext(ctx, "an approval card was not posted")
		if err := t.chat.Decide(ctx, approval.ID, ChatDecision{}); err != nil {
			t.logger.WarnContext(ctx, "an approval could not be ended")
		}

		return
	}
	card.ref = ref
}

func (t *ChatTurns) remember(id string, card *turnCard) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	for old, c := range t.cards {
		if now.Sub(c.approval.ExpiresAt) > cardRemembered {
			delete(t.cards, old)
		}
	}
	t.cards[id] = card
}

func (t *ChatTurns) cardFor(id string) *turnCard {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.cards[id]
}

// settleCard replaces the card with how its approval ended.
func (t *ChatTurns) settleCard(ctx context.Context, end ChatApprovalEnd) {
	card := t.cardFor(end.ID)
	if card == nil {
		return
	}
	card.mu.Lock()
	defer card.mu.Unlock()

	text := ""
	switch end.Outcome {
	case OutcomeApproved:
		text = cardApproved
	case OutcomeRejected:
		text = cardRejected
		if card.note != "" {
			text = cardNotApproved + " " + card.note
		}
	case OutcomeExpired:
		text, card.outcome = cardExpired, cardOutcomeClosed
	default:
		text, card.outcome = cardCancelled, cardOutcomeClosed
	}
	if card.ref == "" {
		return
	}
	if err := t.out.UpdateCard(ctx, card.to, card.ref, endedCard(card.approval, text)); err != nil {
		t.logger.WarnContext(ctx, "an approval card was not updated")
	}
}

// Decide answers a press of Approve or Reject. Only the person who asked may
// press, the first answer wins, and an approval is checked against the
// person's session as it stands now. authenticate resolves that session, and
// is only asked once the person is known to be the one who asked.
func (t *ChatTurns) Decide(ctx context.Context, d ChatDelivery, authenticate func(context.Context) (AgentCaller, error)) {
	to := ChatTarget{WorkspaceID: d.WorkspaceID, UserID: d.UserID, Channel: d.Channel, Thread: d.Thread}
	whisper := func(text string) {
		if err := t.out.Whisper(ctx, to, text); err != nil {
			t.logger.WarnContext(ctx, "a reply was not sent")
		}
	}

	card := t.cardFor(d.ApprovalID)
	if card == nil || card.to.WorkspaceID != d.WorkspaceID {
		whisper(cardNoLongerOpen)

		return
	}
	card.mu.Lock()
	defer card.mu.Unlock()

	switch {
	case card.to.UserID != d.UserID:
		whisper(cardOnlyAsker)

		return
	case card.outcome == OutcomeApproved:
		whisper(cardAlreadyOK)

		return
	case card.outcome == OutcomeRejected:
		whisper(cardAlreadyNo)

		return
	case card.outcome != "":
		whisper(cardNoLongerOpen)

		return
	}

	decision := ChatDecision{Approve: d.Approve}
	if d.Approve {
		if reason := t.refusalAtPress(ctx, authenticate); reason != "" {
			decision.Approve, card.note = false, reason
		}
	}
	if err := t.chat.Decide(auth.WithIdentity(ctx, card.identity), d.ApprovalID, decision); err != nil {
		card.outcome = cardOutcomeClosed
		whisper(cardNoLongerOpen)

		return
	}
	card.outcome = OutcomeRejected
	if decision.Approve {
		card.outcome = OutcomeApproved
	}
}

// refusalAtPress is why an approval cannot go ahead on the person's session as
// it stands now, or empty when it can.
func (t *ChatTurns) refusalAtPress(ctx context.Context, authenticate func(context.Context) (AgentCaller, error)) string {
	caller, err := authenticate(ctx)
	var ended *ChatSessionEnded
	switch {
	case errors.Is(err, ErrChatNotLinked):
		return cardNotLinked
	case errors.As(err, &ended):
		return ended.Message()
	case err != nil:
		t.logger.WarnContext(ctx, "an approver's session could not be checked")

		return cardCheckFailed
	case !caller.Caller.Access.Allows(auth.AccessChange):
		return cardNoChangeTier
	case caller.SlackConversations != store.SlackChange:
		return chatSlackReadOnly
	}

	return ""
}

// openCard is the card of an approval that is waiting for an answer.
func openCard(approval ChatApproval) ChatCard {
	card := endedCard(approval, "")
	card.Text = "Nothing changes until you approve. Expires at " + approval.ExpiresAt.UTC().Format("15:04") + " UTC."
	approve := cardApprove
	if approval.OpenToInternet {
		card.Text = cardOpenWarning + "\n" + card.Text
		approve = cardApproveOpen
	}
	card.Actions = []ChatCardAction{
		{ID: slackActionApprove, Label: approve, Value: approval.ID},
		{ID: slackActionDecline, Label: cardReject, Value: approval.ID},
	}

	return card
}

// endedCard is the card without its buttons, saying how it was answered.
func endedCard(approval ChatApproval, text string) ChatCard {
	card := ChatCard{Heading: approval.Title, Text: text}
	for _, line := range approval.Lines {
		card.Fields = append(card.Fields, ChatField{Name: line.Label, Value: line.Value})
	}

	return card
}
