package service_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/client/claude"
	"github.com/percona/pds/adapter/internal/service"
)

// writingCompleter streams some text and then holds the call until its
// context ends, the way a model that is still answering does.
type writingCompleter struct {
	text    string
	writing chan struct{}
	calls   int
}

func (w *writingCompleter) Complete(ctx context.Context, req claude.Request) (*claude.Response, error) {
	w.calls++
	req.OnText(w.text)
	close(w.writing)
	<-ctx.Done()

	return nil, ctx.Err()
}

func TestChatStopEndsTheModelCallAndKeepsTheTextWrittenSoFar(t *testing.T) {
	completer := &writingCompleter{text: "orders-dev is busy and ", writing: make(chan struct{})}
	chat := service.NewChat(newFakeChatDBs(testInstance()), nil, withTestChats(), service.WithChatCompleter(completer))
	stop := make(chan struct{})
	done := make(chan turnResult, 1)
	go func() {
		reply, err := chat.Reply(signedInAsAnn(t.Context()), service.ChatRequest{
			Provider: service.ProviderAnthropic, Model: "m", Message: "how is it?", Stop: stop,
		})
		done <- turnResult{reply, err}
	}()

	<-completer.writing
	close(stop)
	result := receive(t, done)

	require.NoError(t, result.err)
	assert.Equal(t, "orders-dev is busy and", result.reply.Text)
	assert.True(t, result.reply.Stopped)
	assert.False(t, result.reply.ChangeStarted)
	assert.Equal(t, 1, completer.calls, "the model is not asked again")
}

func TestChatStopWhileAnApprovalIsPendingEndsItAsCancelledAndChangesNothing(t *testing.T) {
	setup := newApprovalSetup(toolUse("1", "scale_database", scaleToTwo), textReply("must not be asked"))
	stop := make(chan struct{})
	approvals := make(chan service.ChatApproval, 1)
	settled := make(chan service.ChatApprovalEnd, 1)
	done := make(chan turnResult, 1)
	go func() {
		reply, err := setup.chat.Reply(signedInAsAnn(t.Context()), service.ChatRequest{
			Provider: service.ProviderAnthropic, Model: "m", Message: "scale it", Stop: stop,
			Approval: func(card service.ChatApproval) { approvals <- card },
			Settled:  func(end service.ChatApprovalEnd) { settled <- end },
		})
		done <- turnResult{reply, err}
	}()

	card := receive(t, approvals)
	close(stop)
	result := receive(t, done)

	require.NoError(t, result.err)
	assert.True(t, result.reply.Stopped)
	assert.False(t, result.reply.ChangeStarted)
	assert.Equal(t, service.ChatApprovalEnd{ID: card.ID, Outcome: service.OutcomeCancelled}, receive(t, settled))
	assert.Empty(t, changeRequests(setup.api))
	assert.Len(t, setup.completer.calls, 1, "the model is not asked again")
	err := setup.chat.Decide(signedInAsAnn(t.Context()), card.ID, service.ChatDecision{Approve: true})
	assert.ErrorIs(t, err, service.ErrApprovalNotFound)
}

func TestChatStopAfterAChangeWasSubmittedLetsItFinishAndSaysItStarted(t *testing.T) {
	setup := newApprovalSetup(toolUse("1", "scale_database", scaleToTwo), textReply("must not be asked"))
	submitted := make(chan struct{})
	release := make(chan struct{})
	setup.api.hook = func(r *http.Request) {
		if r.Method == http.MethodPost {
			close(submitted)
			<-release
		}
	}
	stop := make(chan struct{})
	approvals := make(chan service.ChatApproval, 1)
	done := make(chan turnResult, 1)
	go func() {
		reply, err := setup.chat.Reply(signedInAsAnn(t.Context()), service.ChatRequest{
			Provider: service.ProviderAnthropic, Model: "m", Message: "scale it", Stop: stop,
			Approval: func(card service.ChatApproval) { approvals <- card },
		})
		done <- turnResult{reply, err}
	}()

	card := receive(t, approvals)
	require.NoError(t, setup.chat.Decide(signedInAsAnn(t.Context()), card.ID, service.ChatDecision{Approve: true}))
	<-submitted
	close(stop)
	select {
	case <-done:
		t.Fatal("the turn ended while the change it submitted was still running")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	result := receive(t, done)

	require.NoError(t, result.err)
	assert.True(t, result.reply.Stopped)
	assert.True(t, result.reply.ChangeStarted)
	assert.Equal(t, "scale_database", result.reply.ChangeTool)
	assert.Equal(t, "orders-dev", result.reply.ChangeDatabase)
	assert.Len(t, setup.completer.calls, 1, "the model is not asked again")
	assert.Len(t, changeRequests(setup.api), 1)
}

func TestChatTurnOnATranscriptUsesItAndWritesNothingToTheConsoleConversations(t *testing.T) {
	completer := &scriptedCompleter{replies: []claude.Response{textReply("It is on MySQL 8.")}}
	chat := service.NewChat(newFakeChatDBs(testInstance()), nil, withTestChats(), service.WithChatCompleter(completer))
	ctx := signedInAsAnn(t.Context())

	reply, err := chat.Reply(ctx, service.ChatRequest{
		Provider: service.ProviderAnthropic, Model: "m", Message: "and which version?",
		Transcript: []service.ChatMessage{
			{Role: "user", Content: "tell me about orders-dev"},
			{Role: "assistant", Content: "It is a small dev database."},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "It is on MySQL 8.", reply.Text)
	assert.Equal(t, []service.ChatMessage{
		{Role: "user", Content: "and which version?"},
		{Role: "assistant", Content: "It is on MySQL 8."},
	}, reply.Messages)
	require.Len(t, completer.calls, 1)
	sent := completer.calls[0].Messages
	require.Len(t, sent, 3)
	assert.Equal(t, "tell me about orders-dev", sent[0].Content[0].Text)
	assert.Equal(t, "assistant", sent[1].Role)
	assert.Equal(t, "and which version?", sent[2].Content[0].Text)
	assert.Empty(t, reply.ConversationID)

	page, err := chat.Conversations(ctx, "", 10)
	require.NoError(t, err)
	assert.Empty(t, page.Conversations)
}

func TestChatTurnOnATranscriptNeedsNoConversationStore(t *testing.T) {
	completer := &scriptedCompleter{replies: []claude.Response{textReply("Fine.")}}
	chat := service.NewChat(newFakeChatDBs(testInstance()), nil, service.WithChatCompleter(completer))

	reply, err := chat.Reply(signedInAsAnn(t.Context()), service.ChatRequest{
		Provider: service.ProviderAnthropic, Model: "m", Message: "ok?", Transcript: []service.ChatMessage{},
	})

	require.NoError(t, err)
	assert.Equal(t, "Fine.", reply.Text)
}

func receive[T any](t *testing.T, from <-chan T) T {
	t.Helper()
	select {
	case value := <-from:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("nothing arrived")

		var zero T

		return zero
	}
}
