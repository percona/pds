package service_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/service"
)

// fakeChatPlatform feeds the core what a platform would, and remembers the
// order it was asked in.
type fakeChatPlatform struct {
	cardLog
	mu       sync.Mutex
	calls    []string
	authErr  error
	delivery service.ChatDelivery
	decode   error

	people    map[string]service.ChatPerson
	personErr error
	offers    []said
	says      []said
	homes     []shownHome

	statuses  []string
	statusErr error
	streams   []*fakeStream
	streamErr error
	resumeErr error

	facts []service.ChatFacts
}

func (f *fakeChatPlatform) Authenticate(http.Header, []byte, time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, "authenticate")

	return f.authErr
}

func (f *fakeChatPlatform) Decode(string, []byte) (service.ChatDelivery, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, "decode")

	return f.delivery, f.decode
}

// said is one message the core asked the platform to send.
type said struct {
	to   service.ChatTarget
	text string
	link string
}

func (f *fakeChatPlatform) Person(_ context.Context, workspaceID, userID string) (service.ChatPerson, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.personErr != nil {
		return service.ChatPerson{}, f.personErr
	}
	if person, ok := f.people[workspaceID+"/"+userID]; ok {
		return person, nil
	}

	return service.ChatPerson{DisplayName: "Ana", Email: "ada@example.com", Member: true}, nil
}

func (f *fakeChatPlatform) OfferConnect(_ context.Context, to service.ChatTarget, text, link string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.offers = append(f.offers, said{to, text, link})

	return nil
}

func (f *fakeChatPlatform) Say(_ context.Context, to service.ChatTarget, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.says = append(f.says, said{to: to, text: text})

	return nil
}

func (f *fakeChatPlatform) Show(_ context.Context, _ service.ChatTarget, facts service.ChatFacts) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.facts = append(f.facts, facts)

	return nil
}

func (f *fakeChatPlatform) shown() []service.ChatFacts {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]service.ChatFacts(nil), f.facts...)
}

func (f *fakeChatPlatform) ShowHome(_ context.Context, workspaceID, userID string, home service.ChatHome) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.homes = append(f.homes, shownHome{workspaceID, userID, home})

	return nil
}

type shownHome struct {
	workspace, user string
	home            service.ChatHome
}

func (f *fakeChatPlatform) sent() (offers, says []said, homes []shownHome) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]said(nil), f.offers...), append([]said(nil), f.says...), append([]shownHome(nil), f.homes...)
}

func (f *fakeChatPlatform) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.calls...)
}

// logBuffer is a log destination several goroutines can write.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.Write(p)
}

func (l *logBuffer) lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return strings.Split(strings.TrimSpace(l.buf.String()), "\n")
}

type inboundWorld struct {
	*slackWorld
	platform *fakeChatPlatform
	inbound  *service.ChatInbound
	logs     *logBuffer
	clock    time.Time
}

func newInboundWorld(t *testing.T) *inboundWorld {
	t.Helper()

	w := &inboundWorld{
		slackWorld: connectedSlack(t),
		platform: &fakeChatPlatform{delivery: service.ChatDelivery{
			WorkspaceID: "T0ACME", AppID: "A0APP", EventID: "Ev1", Event: service.ChatEventUninstalled,
		}},
		logs:  &logBuffer{},
		clock: platformNow,
	}
	// The core's work runs after the request, so the secrets are shared.
	w.svc = service.NewSlackConnection(&lockedSecrets{inner: w.secrets}, w.workspaces, w.api, service.SlackOptions{
		ClientID: "111.222", ClientSecret: "client-secret", PublicURL: "https://pds.example/",
		Now: func() time.Time { return w.now },
	}, service.WithSlackRecorder(w.events))
	w.inbound = service.NewChatInbound(w.platform, w.svc,
		service.WithInboundClock(func() time.Time { return w.clock }),
		service.WithInboundLogger(slog.New(slog.NewJSONHandler(w.logs, nil))))

	return w
}

func (w *inboundWorld) receive(body string) (service.ChatAck, error) {
	return w.inbound.Receive(context.Background(), http.Header{}, strings.NewReader(body))
}

func (w *inboundWorld) awaitDisconnect(t *testing.T) {
	t.Helper()

	w.inbound.Wait()
	require.NotEmpty(t, disconnects(w.events.all()))
}

func TestAnUnauthenticRequestIsRefusedBeforeItIsRead(t *testing.T) {
	w := newInboundWorld(t)
	w.platform.authErr = errors.Join(errors.New("bad"), service.ErrChatRefused)

	_, err := w.receive(`{"secret":"message text"}`)

	assert.ErrorIs(t, err, service.ErrChatRefused)
	assert.Equal(t, []string{"authenticate"}, w.platform.called(), "nothing is parsed for a request that failed")
	assert.Empty(t, disconnects(w.events.all()))
}

func TestABodyOverOneMebibyteIsRefusedUnread(t *testing.T) {
	w := newInboundWorld(t)

	_, err := w.receive(strings.Repeat("a", 1<<20+1))

	assert.ErrorIs(t, err, service.ErrChatRefused)
	assert.Empty(t, w.platform.called())
}

func TestABodyOfExactlyOneMebibyteIsRead(t *testing.T) {
	w := newInboundWorld(t)

	_, err := w.receive(strings.Repeat("a", 1<<20))

	assert.NoError(t, err)
}

func TestAWorkspaceNobodyConnectedIsRefused(t *testing.T) {
	w := newInboundWorld(t)
	w.platform.delivery.WorkspaceID = "T0STRANGER"

	_, err := w.receive(`{}`)

	assert.ErrorIs(t, err, service.ErrChatRefused)
	assert.Empty(t, disconnects(w.events.all()))
}

func TestAnAppThatIsNotTheInstalledOneIsRefused(t *testing.T) {
	w := newInboundWorld(t)
	w.platform.delivery.AppID = "A0OTHER"

	_, err := w.receive(`{}`)

	assert.ErrorIs(t, err, service.ErrChatRefused)
	assert.Empty(t, disconnects(w.events.all()))
}

func TestEachRefusalWritesOneLogLineWithNoBody(t *testing.T) {
	w := newInboundWorld(t)
	w.platform.authErr = errors.Join(errors.New("bad"), service.ErrChatRefused)

	_, _ = w.receive(`{"text":"private message text"}`)

	lines := w.logs.lines()
	require.Len(t, lines, 1)
	assert.NotContains(t, lines[0], "private message text")
	assert.NotContains(t, lines[0], slackBotTok)
	assert.NotContains(t, lines[0], slackRefresh)
}

func TestTheEndpointCheckIsAnsweredWithoutAConnection(t *testing.T) {
	w := newInboundWorld(t)
	w.platform.delivery = service.ChatDelivery{Challenge: "abc123"}

	ack, err := w.receive(`{}`)

	require.NoError(t, err)
	assert.Equal(t, "abc123", ack.Challenge)
}

func TestAnUninstallIsAcknowledgedWhileTheCleanupStillRuns(t *testing.T) {
	w := newInboundWorld(t)
	gate := make(chan struct{})
	w.workspaces.releaseGate = gate

	_, err := w.receive(`{}`)

	require.NoError(t, err, "Slack gets its answer before the cleanup finishes")
	assert.Empty(t, disconnects(w.events.all()))
	close(gate)
	w.awaitDisconnect(t)
	assert.Equal(t, service.ActorSystem, disconnects(w.events.all())[0].Actor)
}

func TestARepeatedEventIDRunsOnce(t *testing.T) {
	w := newInboundWorld(t)
	// A repeat of an uninstall must not clean up a connection made since.
	w.platform.delivery.EventID = "Ev-repeat"

	_, err := w.receive(`{}`)
	require.NoError(t, err)
	w.awaitDisconnect(t)
	require.NoError(t, install(t, w.slackWorld, slackAdmin(1, 7)))
	_, err = w.receive(`{}`)
	require.NoError(t, err)

	w.inbound.Wait()
	assert.Len(t, disconnects(w.events.all()), 1)
	_, stillThere := w.workspaces.WorkspaceOrganization(context.Background(), "T0ACME")
	assert.NoError(t, stillThere)
}

func TestARepeatedEventIDIsForgottenAfterAnHour(t *testing.T) {
	w := newInboundWorld(t)
	w.platform.delivery.EventID = "Ev-old"

	_, err := w.receive(`{}`)
	require.NoError(t, err)
	w.awaitDisconnect(t)
	require.NoError(t, install(t, w.slackWorld, slackAdmin(1, 7)))
	w.clock = w.clock.Add(time.Hour + time.Second)
	_, err = w.receive(`{}`)
	require.NoError(t, err)

	w.inbound.Wait()
	assert.Len(t, disconnects(w.events.all()), 2)
}

func TestAnEventIDFromARefusedRequestIsNotRemembered(t *testing.T) {
	w := newInboundWorld(t)
	w.platform.delivery.AppID = "A0OTHER"
	_, err := w.receive(`{}`)
	require.Error(t, err)

	w.platform.delivery.AppID = "A0APP"
	_, err = w.receive(`{}`)

	require.NoError(t, err)
	w.awaitDisconnect(t)
}

func TestTheFirstOfTwoUninstallNoticesCleansUpAndTheSecondDoesNothing(t *testing.T) {
	w := newInboundWorld(t)
	w.platform.delivery.EventID = "Ev-uninstalled"
	_, err := w.receive(`{}`)
	require.NoError(t, err)
	w.platform.delivery.EventID = "Ev-revoked"
	_, _ = w.receive(`{}`)
	w.awaitDisconnect(t)

	w.inbound.Wait()
	assert.Len(t, disconnects(w.events.all()), 1)
}

func TestADeliveryTheCoreDoesNotActOnIsAcknowledged(t *testing.T) {
	w := newInboundWorld(t)
	w.platform.delivery.Event = ""

	_, err := w.receive(`{}`)

	require.NoError(t, err)
	w.inbound.Wait()
	assert.Empty(t, disconnects(w.events.all()))
}

// With the Slack flag off, a signed event from a connected workspace gets the
// same refusal as an unknown workspace, and nothing it asks for runs. Turning
// the flag back on needs no restart.
func TestAConnectedWorkspaceIsRefusedWhileSlackIsOff(t *testing.T) {
	w := newInboundWorld(t)
	enabled := false
	w.inbound = service.NewChatInbound(w.platform, w.svc,
		service.WithInboundClock(func() time.Time { return w.clock }),
		service.WithInboundEnabled(func(context.Context) bool { return enabled }))

	_, err := w.receive(`{}`)
	assert.ErrorIs(t, err, service.ErrChatRefused)
	assert.Empty(t, disconnects(w.events.all()))

	enabled = true
	_, err = w.receive(`{}`)
	assert.NoError(t, err)
	w.awaitDisconnect(t)
}

// Work an event starts is bounded, and a request that would exceed the bound is
// told to try again, which Slack does, rather than started or dropped.
func TestEventsBeyondTheLimitOnRunningWorkAreRefusedUntilItEnds(t *testing.T) {
	w := newInboundWorld(t)
	w.inbound = service.NewChatInbound(w.platform, w.svc,
		service.WithInboundClock(func() time.Time { return w.clock }),
		service.WithInboundLimit(1))
	gate := make(chan struct{})
	w.workspaces.releaseGate = gate

	_, err := w.receive(`{}`)
	require.NoError(t, err)
	w.platform.delivery.EventID = "Ev2"
	_, err = w.receive(`{}`)
	assert.ErrorIs(t, err, service.ErrChatInboundBusy)

	close(gate)
	w.inbound.Wait()
	_, err = w.receive(`{}`)
	assert.NotErrorIs(t, err, service.ErrChatInboundBusy, "the limit is lifted once the work has ended")
}
