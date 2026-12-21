package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/client/claude"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

// holdingCompleter writes some text and then holds the call until it is
// cancelled, the way a model that is still answering does.
type holdingCompleter struct {
	text    string
	writing chan struct{}
}

func (h *holdingCompleter) Complete(ctx context.Context, req claude.Request) (*claude.Response, error) {
	req.OnText(h.text)
	close(h.writing)
	<-ctx.Done()

	return nil, ctx.Err()
}

// stopWorld is a turn world whose model keeps answering until it is stopped.
func stopWorld(t *testing.T, text string) (*turnWorld, *holdingCompleter) {
	t.Helper()

	w := newTurnWorld(t)
	held := &holdingCompleter{text: text, writing: make(chan struct{})}
	chat := service.NewChat(newFakeChatDBs(testInstance()), nil, withTestChats(), withToolFixtures(), service.WithChatCompleter(held))
	w.wire(t, chat)

	return w, held
}

// stopAs delivers Slack's stop for a person's thread and returns at once.
func (w *turnWorld) stopAs(user, thread string) {
	w.sent++
	w.platform.mu.Lock()
	w.platform.delivery = service.ChatDelivery{
		WorkspaceID: "T0ACME", AppID: "A0APP", EventID: "EvS" + string(rune('A'+w.sent)), Event: service.ChatEventStopped,
		UserID: user, Channel: "D0ANA", Thread: thread,
	}
	w.platform.mu.Unlock()
	_, _ = w.receive(`{}`)
}

func TestAStopCancelsTheTurnKeepsTheAnswerSoFarAndEndsItWithStopped(t *testing.T) {
	w, held := stopWorld(t, "orders-dev is busy and ")

	w.post("how is orders-dev?", thread)
	<-held.writing
	w.stopAs("U0ANA", thread)
	w.inbound.Wait()

	streams := w.platform.opened()
	require.Len(t, streams, 1)
	assert.Equal(t, "orders-dev is busy and\n\nStopped.", streams[0].text())
	assert.True(t, streams[0].stopped, "the control plane closes the stream itself")
}

func TestAStopForAnotherPersonOrThreadLeavesTheTurnRunning(t *testing.T) {
	w, held := stopWorld(t, "orders-dev is busy and ")

	w.post("how is orders-dev?", thread)
	<-held.writing
	w.stopAs("U0OTHER", thread)
	w.stopAs("U0ANA", "1700000000.000999")
	stream := w.platform.opened()[0]

	assert.Never(t, func() bool { return stream.isStopped() }, 150*time.Millisecond, 10*time.Millisecond)
	w.stopAs("U0ANA", thread)
	w.inbound.Wait()
}

func (m *memoryTranscripts) row(ref string) store.ChatTranscript {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.rows[store.PlatformSlack+"/"+ref]
}

func TestTheTranscriptRecordsTheOpenStreamWhileAReplyIsWrittenAndNotAfter(t *testing.T) {
	w, held := stopWorld(t, "orders-dev is busy and ")

	w.post("how is orders-dev?", thread)
	<-held.writing
	assert.Equal(t, w.platform.opened()[0].Ref(), w.transcripts.row("D0ANA/"+thread).OpenStream)

	w.stopAs("U0ANA", thread)
	w.inbound.Wait()

	assert.Empty(t, w.transcripts.row("D0ANA/"+thread).OpenStream)
}

type dyingCompleter struct{}

func (dyingCompleter) Complete(_ context.Context, req claude.Request) (*claude.Response, error) {
	req.OnText("orders-dev is ")

	return nil, errors.New("the model is down")
}

func TestAReplyThatFailsClearsTheOpenStreamToo(t *testing.T) {
	w := newTurnWorld(t)
	w.wire(t, service.NewChat(newFakeChatDBs(testInstance()), nil, withTestChats(), withToolFixtures(), service.WithChatCompleter(dyingCompleter{})))

	w.say("how is orders-dev?", thread)

	assert.NotEmpty(t, w.platform.opened())
	assert.Empty(t, w.transcripts.row("D0ANA/"+thread).OpenStream)
}

const interrupted = "This reply was interrupted. Send your message again."

func TestAfterARestartEveryOpenStreamIsClosedWithASentence(t *testing.T) {
	w := newTurnWorld(t)
	w.transcripts.rows = map[string]store.ChatTranscript{
		"slack/D0ANA/" + thread: {OrganizationID: 1, Platform: store.PlatformSlack, Ref: "D0ANA/" + thread, OpenStream: "T0ACME/D0ANA/1700000000.000500", ExpiresAt: w.now.Add(time.Hour)},
		"slack/D0BOB/" + thread: {OrganizationID: 1, Platform: store.PlatformSlack, Ref: "D0BOB/" + thread, ExpiresAt: w.now.Add(time.Hour)},
	}

	w.turns.Recover(t.Context())

	streams := w.platform.opened()
	require.Len(t, streams, 1)
	assert.Equal(t, "T0ACME/D0ANA/1700000000.000500", streams[0].Ref())
	assert.Equal(t, interrupted, streams[0].text())
	assert.True(t, streams[0].isStopped())
	assert.Empty(t, w.transcripts.row("D0ANA/"+thread).OpenStream)
}

func TestAStreamThatCannotBeClosedIsForgottenSoItIsNotTriedForever(t *testing.T) {
	w := newTurnWorld(t)
	w.platform.resumeErr = errors.New("message_not_found")
	w.transcripts.rows = map[string]store.ChatTranscript{
		"slack/D0ANA/" + thread: {OrganizationID: 1, Platform: store.PlatformSlack, Ref: "D0ANA/" + thread, OpenStream: "T0ACME/D0ANA/1", ExpiresAt: w.now.Add(time.Hour)},
	}

	w.turns.Recover(t.Context())

	assert.Empty(t, w.transcripts.row("D0ANA/"+thread).OpenStream)
}

func TestRecoveryWaitsForTheDatabaseAndThenCloses(t *testing.T) {
	w := newTurnWorld(t)
	w.transcripts.openErr = errors.New("not connected")
	w.transcripts.refused = make(chan struct{})
	w.transcripts.rows = map[string]store.ChatTranscript{
		"slack/D0ANA/" + thread: {OrganizationID: 1, Platform: store.PlatformSlack, Ref: "D0ANA/" + thread, OpenStream: "T0ACME/D0ANA/1", ExpiresAt: w.now.Add(time.Hour)},
	}
	go func() {
		<-w.transcripts.refused
		w.transcripts.mu.Lock()
		w.transcripts.openErr = nil
		w.transcripts.mu.Unlock()
	}()

	w.turns.Recover(t.Context())

	assert.Empty(t, w.transcripts.row("D0ANA/"+thread).OpenStream)
}

func TestRecoveryNeverClosesAStreamThisProcessIsWriting(t *testing.T) {
	w, held := stopWorld(t, "orders-dev is busy and ")
	w.post("how is orders-dev?", thread)
	<-held.writing
	w.now = w.now.Add(time.Hour)

	w.turns.Recover(t.Context())

	stream := w.platform.opened()[0]
	assert.False(t, stream.isStopped(), "a live reply is not interrupted")
	assert.NotEmpty(t, w.transcripts.row("D0ANA/"+thread).OpenStream)
	w.stopAs("U0ANA", thread)
	w.inbound.Wait()
}

func TestRecoveryClosesAnOldStreamAnotherProcessLeft(t *testing.T) {
	w := newTurnWorld(t)
	w.transcripts.leaveOpen(store.ChatTranscript{OrganizationID: 1, Platform: store.PlatformSlack, Ref: "D0ANA/" + thread, OpenStream: "T0ACME/D0ANA/1", ExpiresAt: w.now.Add(time.Hour)},
		"another-replica", w.now.Add(-time.Hour))

	w.turns.Recover(t.Context())

	assert.Empty(t, w.transcripts.row("D0ANA/"+thread).OpenStream)
	require.Len(t, w.platform.opened(), 1)
}

func TestRecoveryLeavesAFreshStreamAnotherProcessIsWriting(t *testing.T) {
	w := newTurnWorld(t)
	w.transcripts.leaveOpen(store.ChatTranscript{OrganizationID: 1, Platform: store.PlatformSlack, Ref: "D0ANA/" + thread, OpenStream: "T0ACME/D0ANA/1", ExpiresAt: w.now.Add(time.Hour)},
		"another-replica", w.now.Add(-time.Minute))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { w.turns.Recover(ctx); close(done) }()

	assert.Never(t, func() bool { return len(w.platform.opened()) > 0 }, 150*time.Millisecond, 10*time.Millisecond)
	cancel()
	<-done

	assert.NotEmpty(t, w.transcripts.row("D0ANA/"+thread).OpenStream)
}

func TestRecoveryIgnoresAStreamOpenedAfterThisProcessStarted(t *testing.T) {
	w := newTurnWorld(t)
	w.transcripts.leaveOpen(store.ChatTranscript{OrganizationID: 1, Platform: store.PlatformSlack, Ref: "D0ANA/" + thread, OpenStream: "T0ACME/D0ANA/1", ExpiresAt: w.now.Add(3 * time.Hour)},
		"another-replica", w.now.Add(time.Minute))
	w.now = w.now.Add(2 * time.Hour)

	w.turns.Recover(t.Context())

	assert.Empty(t, w.platform.opened())
	assert.NotEmpty(t, w.transcripts.row("D0ANA/"+thread).OpenStream)
}
