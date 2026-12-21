package service_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/client/claude"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

// fakeStream is one streamed message the fake platform opened.
type fakeStream struct {
	mu      sync.Mutex
	ref     string
	to      service.ChatTarget
	chunks  []string
	stopped bool
}

func (s *fakeStream) Append(_ context.Context, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chunks = append(s.chunks, text)

	return nil
}

func (s *fakeStream) Ref() string { return s.ref }

func (s *fakeStream) Stop(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true

	return nil
}

func (s *fakeStream) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.stopped
}

func (s *fakeStream) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return strings.Join(s.chunks, "")
}

func (f *fakeChatPlatform) SetStatus(_ context.Context, _ service.ChatTarget, status string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = append(f.statuses, status)

	return f.statusErr
}

func (f *fakeChatPlatform) OpenStream(_ context.Context, to service.ChatTarget) (service.ChatStream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.streamErr != nil {
		return nil, f.streamErr
	}
	stream := &fakeStream{to: to, ref: fmt.Sprintf("stream-%d", len(f.streams)+1)}
	f.streams = append(f.streams, stream)

	return stream, nil
}

// ResumeStream hands back the stream a ref names, which a restarted process
// closes. A ref the platform never gave out is a stream of an earlier process.
func (f *fakeChatPlatform) ResumeStream(_ context.Context, ref string) (service.ChatStream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.resumeErr != nil {
		return nil, f.resumeErr
	}
	for _, stream := range f.streams {
		if stream.ref == ref {
			return stream, nil
		}
	}
	stream := &fakeStream{ref: ref}
	f.streams = append(f.streams, stream)

	return stream, nil
}

func (f *fakeChatPlatform) opened() []*fakeStream {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]*fakeStream(nil), f.streams...)
}

func (f *fakeChatPlatform) statusLines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.statuses...)
}

// memoryTranscripts keeps transcripts in memory, the way the store does for a
// conversation that has not expired.
type memoryTranscripts struct {
	mu    sync.Mutex
	rows  map[string]store.ChatTranscript
	saved []store.ChatTranscript
	// loadErr fails every read.
	loadErr error
	// openErr fails the read of the open streams, the way a database that is not
	// up yet does.
	openErr error
	// opened is when each stream was marked open, by row key.
	opened map[string]time.Time
	// refused is closed the first time openErr failed a read, so a test can fix
	// the database once recovery has seen it down.
	refused     chan struct{}
	refusedOnce sync.Once
}

// leaveOpen stores a row with a stream open, as another process left it.
func (m *memoryTranscripts) leaveOpen(row store.ChatTranscript, owner string, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]store.ChatTranscript{}
	}
	if m.opened == nil {
		m.opened = map[string]time.Time{}
	}
	row.StreamOwner = owner
	m.rows[row.Platform+"/"+row.Ref] = row
	m.opened[row.Platform+"/"+row.Ref] = at
}

func (m *memoryTranscripts) Load(_ context.Context, org uint, platform, ref, account string, team uint, now time.Time) (store.ChatTranscript, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.loadErr != nil {
		return store.ChatTranscript{}, m.loadErr
	}
	row, ok := m.rows[platform+"/"+ref]
	if !ok || !row.ExpiresAt.After(now) || row.OrganizationID != org || row.Account != account || row.TeamID != team {
		return store.ChatTranscript{}, store.ErrTranscriptNotFound
	}

	return row, nil
}

func (m *memoryTranscripts) OpenStreams(_ context.Context, platform string) ([]store.OpenStream, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.openErr != nil {
		if m.refused != nil {
			m.refusedOnce.Do(func() { close(m.refused) })
		}

		return nil, m.openErr
	}
	var open []store.OpenStream
	for _, row := range m.rows {
		if row.Platform == platform && row.OpenStream != "" {
			open = append(open, store.OpenStream{
				OrganizationID: row.OrganizationID, Platform: row.Platform, Ref: row.Ref, Stream: row.OpenStream,
				Owner: row.StreamOwner, OpenedAt: m.opened[row.Platform+"/"+row.Ref],
			})
		}
	}

	return open, nil
}

func (m *memoryTranscripts) CloseStream(_ context.Context, org uint, platform, ref string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := platform + "/" + ref
	if row, ok := m.rows[key]; ok && row.OrganizationID == org {
		row.OpenStream = ""
		m.rows[key] = row
	}

	return nil
}

func (m *memoryTranscripts) Save(_ context.Context, t store.ChatTranscript, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]store.ChatTranscript{}
	}
	if m.opened == nil {
		m.opened = map[string]time.Time{}
	}
	m.opened[t.Platform+"/"+t.Ref] = now
	m.rows[t.Platform+"/"+t.Ref] = t
	m.saved = append(m.saved, t)

	return nil
}

type turnWorld struct {
	*linkWorld
	chat        *service.Chat
	transcripts *memoryTranscripts
	turns       *service.ChatTurns
	completer   *streamingCompleter
}

func newTurnWorld(t *testing.T, rounds ...streamRound) *turnWorld {
	t.Helper()

	return newTurnWorldOver(t, newToolAPI(), rounds...)
}

// newTurnWorldOver is a turn world whose tools call api.
func newTurnWorldOver(t *testing.T, api http.Handler, rounds ...streamRound) *turnWorld {
	t.Helper()

	w := &turnWorld{linkWorld: newLinkWorld(t), transcripts: &memoryTranscripts{}, completer: &streamingCompleter{rounds: rounds}}
	w.chat = service.NewChat(newFakeChatDBs(testInstance()), nil, withTestChats(), withTools(api), service.WithChatCompleter(w.completer))
	w.wire(t, w.chat)
	w.link(t)
	w.platform.mu.Lock()
	w.platform.says = nil
	w.platform.offers = nil
	w.platform.mu.Unlock()

	return w
}

// wire connects the turn runner to the inbound side, as the process does.
func (w *turnWorld) wire(t *testing.T, chat *service.Chat) {
	t.Helper()

	logger := slog.New(slog.NewJSONHandler(w.logs, nil))
	out := service.NewChatOutbound(w.platform, "https://pds.example")
	w.turns = service.NewChatTurns(out, chat, w.transcripts, logger, service.WithTurnClock(func() time.Time { return w.now }))
	w.inbound = service.NewChatInbound(w.platform, w.svc,
		service.WithInboundClock(func() time.Time { return w.clock }), service.WithInboundLogger(logger),
		service.WithInboundLinking(service.NewChatLinking(w.platform, out, w.oauth, w.svc, logger, service.WithLinkingTurns(w.turns))))
}

// say delivers one message of Ana's in a thread and waits for the turn.
func (w *turnWorld) say(text, thread string) {
	w.post(text, thread)
	w.inbound.Wait()
}

// post delivers a message without waiting for what it starts.
func (w *turnWorld) post(text, thread string) {
	w.sent++
	w.platform.mu.Lock()
	w.platform.delivery = service.ChatDelivery{
		WorkspaceID: "T0ACME", AppID: "A0APP", EventID: "EvT" + string(rune('A'+w.sent)), Event: service.ChatEventMessage,
		UserID: "U0ANA", Channel: "D0ANA", Thread: thread, Text: text,
	}
	w.platform.mu.Unlock()
	_, _ = w.receive(`{}`)
}

func (w *turnWorld) said() []string {
	_, says, _ := w.platform.sent()
	var texts []string
	for _, s := range says {
		texts = append(texts, s.text)
	}

	return texts
}

const thread = "1700000000.000100"

func TestAQuestionIsAnsweredInAStreamInTheThreadWithAStatusLineFirst(t *testing.T) {
	w := newTurnWorld(t, streamRound{deltas: []string{"orders-dev is ", "healthy. "}, response: endTurn("orders-dev is healthy. ")})

	w.say("how is orders-dev?", thread)

	streams := w.platform.opened()
	require.Len(t, streams, 1)
	assert.Equal(t, askedIn, streams[0].to)
	assert.Equal(t, "orders-dev is healthy.", strings.TrimSpace(streams[0].text()))
	assert.True(t, streams[0].stopped)
	assert.Equal(t, "Thinking", w.platform.statusLines()[0])
	assert.Equal(t, claude.DefaultModel, w.completer.calls[0].Model, "the console's default model, with no picker")
}

func TestAToolRoundBecomesTheStatusLine(t *testing.T) {
	w := newTurnWorld(t,
		streamRound{response: toolUse("1", "list_databases", `{}`)},
		streamRound{deltas: []string{"two databases. "}, response: endTurn("two databases. ")})

	w.say("what do I have?", thread)

	assert.Contains(t, w.platform.statusLines(), "Listing databases")
}

func TestAReplyInTheSameThreadContinuesItsTranscript(t *testing.T) {
	w := newTurnWorld(t,
		streamRound{deltas: []string{"healthy. "}, response: endTurn("healthy. ")},
		streamRound{deltas: []string{"yes. "}, response: endTurn("yes. ")})

	w.say("how is orders-dev?", thread)
	w.say("and backups?", thread)

	require.Len(t, w.completer.calls, 2)
	var seen []string
	for _, m := range w.completer.calls[1].Messages {
		for _, block := range m.Content {
			seen = append(seen, block.Text)
		}
	}
	assert.Contains(t, seen, "how is orders-dev?")
	assert.Contains(t, seen, "healthy.")
	assert.Equal(t, "D0ANA/"+thread, w.transcripts.saved[1].Ref)
	assert.Equal(t, uint(1), w.transcripts.saved[1].OrganizationID)
	assert.Equal(t, uint(5), w.transcripts.saved[1].TeamID)
	assert.Equal(t, "U0ANA", w.transcripts.saved[1].Account)
	assert.Equal(t, w.now.Add(24*time.Hour), w.transcripts.saved[1].ExpiresAt, "kept 24 hours after the last message")
}

func TestANewTopLevelMessageStartsAConversationOfItsOwn(t *testing.T) {
	w := newTurnWorld(t,
		streamRound{deltas: []string{"one. "}, response: endTurn("one. ")},
		streamRound{deltas: []string{"two. "}, response: endTurn("two. ")})

	w.say("first", thread)
	w.say("second", "1700000500.000100")

	assert.Len(t, w.completer.calls[1].Messages, 1, "nothing of the first thread reaches the second")
}

func TestAnAnswerPastTwelveThousandCharactersContinuesInASecondMessage(t *testing.T) {
	long := strings.Repeat("word ", 3000)
	w := newTurnWorld(t, streamRound{
		deltas:   []string{long[:9000], long[9000:]},
		response: endTurn(long),
	})

	w.say("tell me everything", thread)

	streams := w.platform.opened()
	require.Len(t, streams, 2)
	assert.LessOrEqual(t, len([]rune(streams[0].text())), 12000)
	assert.True(t, strings.HasPrefix(streams[1].text(), "Continued from the message above."))
	assert.Equal(t, strings.TrimSpace(long), strings.TrimSpace(streams[0].text()+strings.TrimPrefix(streams[1].text(), "Continued from the message above.\n\n")))
}

func TestAMessageOverEightThousandCharactersGetsTheTooLongReplyAndNoModelCall(t *testing.T) {
	w := newTurnWorld(t)

	w.say(strings.Repeat("a", 8001), thread)

	assert.Equal(t, []string{"That message is too long. Keep it under 8,000 characters."}, w.said())
	assert.Empty(t, w.completer.calls)
}

func TestAMessageDuringATurnGetsTheBusyReplyWhileAnotherConversationRuns(t *testing.T) {
	release := make(chan struct{})
	w := newTurnWorld(t,
		streamRound{deltas: []string{"working "}, afterFirst: func() { <-release }, response: endTurn("working ")},
		streamRound{deltas: []string{"other "}, response: endTurn("other ")})
	w.post("slow question", thread)
	require.Eventually(t, func() bool { return len(w.platform.opened()) == 1 }, 5*time.Second, 5*time.Millisecond)

	w.post("again", thread)
	require.Eventually(t, func() bool { return len(w.said()) == 1 }, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, []string{"Still answering your last message. Send this again once the reply is in."}, w.said())

	w.post("a different question", "1700000900.000100")
	require.Eventually(t, func() bool { return len(w.platform.opened()) == 2 }, 5*time.Second, 5*time.Millisecond,
		"the other conversation is answered while the first runs")
	close(release)
	w.inbound.Wait()
}

func TestWithoutAnAnthropicKeyThereIsAFixedReplyAndNoModelCall(t *testing.T) {
	w := newTurnWorld(t)
	w.wire(t, service.NewChat(newFakeChatDBs(testInstance()), nil, withTestChats()))

	w.say("how is it?", thread)

	assert.Equal(t, []string{"The Assistant needs an Anthropic or Cursor key. Ask an organization admin to add one under Connections."}, w.said())
	assert.Empty(t, w.completer.calls)
	assert.Empty(t, w.platform.opened())
}

func TestAWorkspaceWithoutTheAgentExperienceIsToldItNeedsAPaidPlan(t *testing.T) {
	w := newTurnWorld(t)
	w.platform.statusErr = service.ErrChatNoAgentExperience

	w.say("how is it?", thread)

	assert.Equal(t, []string{"Conversations need a paid Slack plan. Alerts still arrive in your channels."}, w.said())
	assert.Empty(t, w.completer.calls)
}

type failingCompleter struct{ err error }

func (f failingCompleter) Complete(_ context.Context, req claude.Request) (*claude.Response, error) {
	req.OnText("partial answer ")

	return nil, f.err
}

func TestAModelErrorEndsTheStreamWithASentenceAndKeepsThePartialText(t *testing.T) {
	w := newTurnWorld(t)
	w.wire(t, service.NewChat(newFakeChatDBs(testInstance()), nil, withTestChats(), service.WithChatCompleter(failingCompleter{errors.New("overloaded")})))

	w.say("how is it?", thread)

	streams := w.platform.opened()
	require.Len(t, streams, 1)
	assert.Contains(t, streams[0].text(), "partial answer")
	assert.Contains(t, streams[0].text(), "Something went wrong while answering. Send your message again.")
	assert.True(t, streams[0].stopped)
	assert.Empty(t, w.transcripts.saved[len(w.transcripts.saved):], "a failed turn adds nothing to the transcript")
}

func TestATimeoutEndsTheStreamWithItsOwnSentence(t *testing.T) {
	w := newTurnWorld(t)
	w.wire(t, service.NewChat(newFakeChatDBs(testInstance()), nil, withTestChats(), service.WithChatCompleter(failingCompleter{context.DeadlineExceeded})))

	w.say("how is it?", thread)

	assert.Contains(t, w.platform.opened()[0].text(), "That took too long. Send your message again.")
}

func TestAReplyInAThreadWhoseTranscriptIsGoneIsAnsweredOnItsOwnWithASentence(t *testing.T) {
	w := newTurnWorld(t, streamRound{deltas: []string{"fresh. "}, response: endTurn("fresh. ")})
	w.sent++
	w.platform.mu.Lock()
	w.platform.delivery = service.ChatDelivery{
		WorkspaceID: "T0ACME", AppID: "A0APP", EventID: "EvOld", Event: service.ChatEventMessage, UserID: "U0ANA",
		Channel: "D0ANA", Thread: thread, Text: "and before that?", ThreadAt: w.now.Add(-30 * time.Hour),
	}
	w.platform.mu.Unlock()
	_, _ = w.receive(`{}`)
	w.inbound.Wait()

	assert.Equal(t, []string{"PDS keeps a conversation for 24 hours, so the earlier messages in this thread are gone. This answer uses only your latest message."}, w.said())
	assert.Len(t, w.completer.calls[0].Messages, 1)
	assert.Equal(t, "fresh.", strings.TrimSpace(w.platform.opened()[0].text()))
}

func TestACredentialAndAForeignLinkInTheAnswerReachSlackFilteredAndAnOwnLinkStays(t *testing.T) {
	answer := "Connect with postgres://admin:hunter2@db.internal/app or open https://evil.example/x and https://pds.example/databases/orders-dev. "
	w := newTurnWorld(t, streamRound{deltas: []string{answer[:60], answer[60:]}, response: endTurn(answer)})

	w.say("how do I connect?", thread)

	got := w.platform.opened()[0].text()
	assert.NotContains(t, got, "hunter2")
	assert.NotContains(t, got, "https://evil.example")
	assert.Contains(t, got, "evil.example/x", "the address stays readable, without being a link")
	assert.Contains(t, got, "https://pds.example/databases/orders-dev")
}

func TestMessageTextNeverReachesTheLogs(t *testing.T) {
	w := newTurnWorld(t)
	w.wire(t, service.NewChat(newFakeChatDBs(testInstance()), nil, withTestChats(), service.WithChatCompleter(failingCompleter{errors.New("overloaded")})))

	w.say("my secret question about orders-dev", thread)

	for _, line := range w.logs.lines() {
		assert.NotContains(t, line, "secret question")
		assert.NotContains(t, line, "partial answer")
	}
}

func TestTheTurnDoesNotWriteTheConsolesConversations(t *testing.T) {
	chats := service.NewMemoryChats(fixedTeam(1))
	w := newTurnWorld(t, streamRound{deltas: []string{"ok. "}, response: endTurn("ok. ")})
	chat := service.NewChat(newFakeChatDBs(testInstance()), nil, service.WithChatStore(chats.Stores()), withToolFixtures(), service.WithChatCompleter(w.completer))
	w.wire(t, chat)

	w.say("hello", thread)

	page, err := chat.Conversations(signedInAsAnn(t.Context()), "", 10)
	require.NoError(t, err)
	assert.Empty(t, page.Conversations)
	assert.Len(t, w.platform.opened(), 1, "the turn did run")
}

func TestAStreamThePlatformRefusesForThePlanIsTheSamePaidPlanReply(t *testing.T) {
	w := newTurnWorld(t, streamRound{deltas: []string{"hello "}, response: endTurn("hello ")})
	w.platform.streamErr = service.ErrChatNoAgentExperience

	w.say("how is it?", thread)

	assert.Equal(t, []string{"Conversations need a paid Slack plan. Alerts still arrive in your channels."}, w.said())
}

func TestATranscriptThatCannotBeReadEndsTheTurnWithASentenceAndNoModelCall(t *testing.T) {
	w := newTurnWorld(t)
	w.transcripts.loadErr = errors.New("database down")

	w.say("how is it?", thread)

	assert.Equal(t, []string{"Something went wrong while answering. Send your message again."}, w.said())
	assert.Empty(t, w.completer.calls)
	for _, line := range w.logs.lines() {
		assert.NotContains(t, line, "database down")
	}
}

func TestATurnThatCannotStartSaysWhyInTheLogs(t *testing.T) {
	w := newTurnWorld(t)
	w.wire(t, service.NewChat(newFakeChatDBs(testInstance()), nil, withTestChats()))

	w.say("how is it?", thread)

	assert.Equal(t, []string{"The Assistant needs an Anthropic or Cursor key. Ask an organization admin to add one under Connections."}, w.said())
	logged := strings.Join(w.logs.lines(), "\n")
	assert.Contains(t, logged, "a chat turn could not start")
	assert.Contains(t, logged, "no key")
}

// scopedSecrets holds credentials the way the vault does: one set of fields
// per name, opened only for a request that carries an Organization.
type scopedSecrets map[string]map[string]string

func (s scopedSecrets) GetSecret(ctx context.Context, _, name string) (map[string]string, error) {
	if _, ok := auth.ScopeFromContext(ctx); !ok {
		return nil, errors.New("no organization in the request")
	}

	return s[name], nil
}

func (scopedSecrets) PutSecret(context.Context, string, string, map[string]string) error { return nil }

func (scopedSecrets) DeleteSecret(context.Context, string, string) error { return nil }

func (scopedSecrets) DeleteSecretKeys(context.Context, string, string, []string) error { return nil }

func TestTheKeyIsReadForTheOrganizationOfTheAsker(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "stop here", http.StatusBadRequest)
	}))
	t.Cleanup(model.Close)
	secrets := scopedSecrets{"pds-assistant": {"ANTHROPIC_API_KEY": "sk-test", "ANTHROPIC_BASE_URL": model.URL}}
	connections := service.NewConnections(secrets, service.ConnectionsOptions{Namespace: "pds", AssistantSecretName: "pds-assistant"})
	w := newTurnWorld(t)
	w.wire(t, service.NewChat(newFakeChatDBs(testInstance()), connections, withTestChats()))

	w.say("how is it?", thread)

	for _, line := range w.logs.lines() {
		assert.NotContains(t, line, "could not start")
	}
}

// cursorModels answers the Cursor model list with two models.
type cursorModels struct{}

func (cursorModels) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"items":[{"id":"cursor-first"},{"id":"cursor-second"}]}`)),
		Request:    req,
	}, nil
}

// keyedChat is a Chat whose Organization has the credentials in secrets.
func keyedChat(secrets scopedSecrets, agents *fakeCursorAgents) *service.Chat {
	connections := service.NewConnections(secrets, service.ConnectionsOptions{
		Namespace: "pds", AssistantSecretName: "pds-assistant", CursorSecretName: "pds-cursor",
	}, service.WithConnectionsTransport(cursorModels{}))

	return service.NewChat(newFakeChatDBs(testInstance()), connections, withTestChats(), service.WithCursorAgents(agents))
}

func TestASlackTurnRunsOnAnthropicWhenTheOrganizationHasThatKey(t *testing.T) {
	chat := keyedChat(scopedSecrets{
		"pds-assistant": {"ANTHROPIC_API_KEY": "sk-test"},
		"pds-cursor":    {"CURSOR_API_KEY": "cur-test"},
	}, newFakeCursorAgents())

	provider, model, err := chat.Provider(signedInAsAnn(t.Context()))

	require.NoError(t, err)
	assert.Equal(t, service.ProviderAnthropic, provider)
	assert.Equal(t, claude.DefaultModel, model)
}

func TestASlackTurnRunsOnCursorWhenThatIsTheOnlyKey(t *testing.T) {
	chat := keyedChat(scopedSecrets{"pds-cursor": {"CURSOR_API_KEY": "cur-test"}}, newFakeCursorAgents())

	provider, model, err := chat.Provider(signedInAsAnn(t.Context()))

	require.NoError(t, err)
	assert.Equal(t, service.ProviderCursor, provider)
	assert.Equal(t, "cursor-first", model, "the first model Cursor lists, as the console starts on")
}

func TestASlackTurnWithNoKeyAtAllIsUnavailable(t *testing.T) {
	chat := keyedChat(scopedSecrets{}, newFakeCursorAgents())

	_, _, err := chat.Provider(signedInAsAnn(t.Context()))

	assert.ErrorIs(t, err, service.ErrAssistantUnavailable)
}

func TestASlackTurnOnCursorAnswersInOneMessageAndDeletesItsAgent(t *testing.T) {
	agents := newFakeCursorAgents()
	w := newTurnWorld(t)
	w.wire(t, keyedChat(scopedSecrets{"pds-cursor": {"CURSOR_API_KEY": "cur-test"}}, agents))

	w.say("how is it?", thread)

	opened := w.platform.opened()
	require.Len(t, opened, 1, "one message carries the whole answer")
	assert.Contains(t, opened[0].text(), "answer")
	assert.Equal(t, []string{"cursor-first/"}, agents.opened, "a new agent for the turn, on the listed model")
	assert.Equal(t, []string{"agent-1"}, agents.deleted, "the agent does not outlive the turn")
}

func TestASlackTurnOnCursorThatFailsStillDeletesItsAgent(t *testing.T) {
	agents := newFakeCursorAgents()
	agents.failRun = errors.New("cursor is down")
	w := newTurnWorld(t)
	w.wire(t, keyedChat(scopedSecrets{"pds-cursor": {"CURSOR_API_KEY": "cur-test"}}, agents))

	w.say("how is it?", thread)

	assert.Equal(t, []string{"Something went wrong while answering. Send your message again."}, w.said())
	assert.Equal(t, []string{"agent-1"}, agents.deleted)
}

func TestAnEmptyMessageIsIgnored(t *testing.T) {
	w := newTurnWorld(t)

	w.say("   ", thread)

	assert.Empty(t, w.said())
	assert.Empty(t, w.platform.statusLines())
}
