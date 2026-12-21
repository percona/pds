package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/client/claude"
	"github.com/percona/pds/adapter/internal/store"
)

const (
	// chatTranscriptWindow is how long a conversation's transcript is kept after
	// its last message.
	chatTranscriptWindow = 24 * time.Hour
	// chatMessageLimit is how much of an answer one message holds before the
	// answer continues in another.
	chatMessageLimit = 12000
	chatContinued    = "Continued from the message above."
)

// What the app says when a turn cannot run or does not finish.
const (
	chatTooLong       = "That message is too long. Keep it under 8,000 characters."
	chatBusy          = "Still answering your last message. Send this again once the reply is in."
	chatNoKey         = "The Assistant needs an Anthropic key. Ask an organization admin to add one under Connections."
	chatPaidPlan      = "Conversations need a paid Slack plan. Alerts still arrive in your channels."
	chatThreadGone    = "PDS keeps a conversation for 24 hours, so the earlier messages in this thread are gone. This answer uses only your latest message."
	chatTurnFailed    = "Something went wrong while answering. Send your message again."
	chatTurnTimedOut  = "That took too long. Send your message again."
	chatSlackOff      = "Slack conversations are turned off for your organization. Contact your organization admin."
	chatSlackReadOnly = "Changes from Slack are turned off for your organization. You can still ask questions here, or make the change in the console."
	chatTooFast       = "You're sending messages faster than PDS can answer. Try again in a few minutes."
	chatTurnNotStored = "Your answer was sent, but PDS could not keep this conversation. Earlier messages may be missing next time."
)

// The most one person and one workspace may send, in any sliding window.
const (
	chatPersonLimit     = 20
	chatPersonWindow    = 10 * time.Minute
	chatWorkspaceLimit  = 200
	chatWorkspaceWindow = time.Hour
	chatLimiterKeys     = 10000
)

// ChatTranscripts keeps the thread of each conversation on a chat platform.
type ChatTranscriptStore interface {
	Load(ctx context.Context, organization uint, platform, ref string, now time.Time) (store.ChatTranscript, error)
	Save(ctx context.Context, transcript store.ChatTranscript, now time.Time) error
}

// ChatTurns answers the messages of linked people. A turn is the console Chat's
// own, run on a transcript kept here instead of a saved conversation, with its
// progress and text shown through the platform.
type ChatTurns struct {
	out         *ChatOutbound
	chat        *Chat
	transcripts ChatTranscriptStore
	logger      *slog.Logger
	now         func() time.Time

	mu      sync.Mutex
	running map[string]struct{}

	people     *rateLimiter
	workspaces *rateLimiter
}

// ChatTurnsOption configures ChatTurns.
type ChatTurnsOption func(*ChatTurns)

// WithTurnClock sets the clock transcripts expire by.
func WithTurnClock(now func() time.Time) ChatTurnsOption {
	return func(t *ChatTurns) { t.now = now }
}

// NewChatTurns returns the turn runner.
func NewChatTurns(out *ChatOutbound, chat *Chat, transcripts ChatTranscriptStore, logger *slog.Logger, options ...ChatTurnsOption) *ChatTurns {
	t := &ChatTurns{out: out, chat: chat, transcripts: transcripts, logger: logger, now: time.Now, running: map[string]struct{}{}}
	for _, option := range options {
		option(t)
	}
	clock := func() time.Time { return t.now() }
	t.people = newRateLimiter(chatPersonLimit, chatPersonWindow, chatLimiterKeys, clock)
	t.workspaces = newRateLimiter(chatWorkspaceLimit, chatWorkspaceWindow, chatLimiterKeys, clock)

	return t
}

// Ask runs one turn for a linked person and returns when it is over. It runs
// on its own context: the event that carried the message was answered long
// ago, and a turn outlives the time an event handler is given.
//
// Nothing the person wrote or the model answered is logged.
func (t *ChatTurns) Ask(ctx context.Context, d ChatDelivery, caller AgentCaller) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), chatBudget+time.Minute)
	defer cancel()

	to := ChatTarget{WorkspaceID: d.WorkspaceID, UserID: d.UserID, Channel: d.Channel, Thread: d.Thread}
	message := strings.TrimSpace(d.Text)
	if message == "" {
		return
	}
	if caller.SlackConversations == store.SlackOff {
		t.say(ctx, to, chatSlackOff)

		return
	}
	if !t.people.allow(d.WorkspaceID+"/"+d.UserID) || !t.workspaces.allow(d.WorkspaceID) {
		t.say(ctx, to, chatTooFast)

		return
	}
	if utf8.RuneCountInString(message) > maxChatChars {
		t.say(ctx, to, chatTooLong)

		return
	}

	scope := caller.Caller.Identity.Scope
	key := fmt.Sprintf("%d/%s/%s", scope.OrganizationID, d.Channel, d.Thread)
	if !t.begin(key) {
		t.say(ctx, to, chatBusy)

		return
	}
	defer t.end(key)

	if err := t.chat.Ready(ctx); err != nil {
		t.say(ctx, to, turnFailure(err))

		return
	}
	if err := t.out.SetStatus(ctx, to, "Thinking"); errors.Is(err, ErrChatNoAgentExperience) {
		t.say(ctx, to, chatPaidPlan)

		return
	} else if err != nil {
		t.logger.WarnContext(ctx, "the status line was not set")
	}

	history, ok := t.history(ctx, d, to, scope.OrganizationID)
	if !ok {
		return
	}

	out := &turnStream{ctx: ctx, out: t.out, to: to, logger: t.logger}
	var refused atomic.Bool
	facts := newTurnFacts()
	request := ChatRequest{
		Provider: ProviderAnthropic, Model: claude.DefaultModel, Message: message, Transcript: history,
		Access: caller.Caller.Access,
		Progress: func(p ChatProgress) {
			if err := t.out.SetStatus(ctx, to, p.Label); err != nil {
				t.logger.WarnContext(ctx, "the status line was not set")
			}
		},
		Text: out.write, ToolResult: facts.hear,
	}
	if caller.SlackConversations != store.SlackChange {
		request.NoChanges, request.Refused = chatSlackReadOnly, func() { refused.Store(true) }
	}
	reply, err := t.chat.Reply(auth.WithIdentity(ctx, caller.Caller.Identity), request)
	if err != nil {
		t.logger.WarnContext(ctx, "a chat turn did not finish", "reason", turnReason(err))
		out.fail(turnFailure(err))

		return
	}

	out.finish(reply.Text)
	if refused.Load() {
		t.say(ctx, to, chatSlackReadOnly)
	}
	if out.noAgent {
		t.say(ctx, to, chatPaidPlan)
	} else {
		t.show(ctx, to, facts)
	}
	t.keep(ctx, d, scope, history, reply.Messages)
}

// show follows the streamed answer with the facts the turn's tools read, as a
// message of their own in the thread.
func (t *ChatTurns) show(ctx context.Context, to ChatTarget, facts *turnFacts) {
	message, ok := facts.facts(t.out.publicURL)
	if !ok {
		return
	}
	if err := t.out.Show(ctx, to, message); err != nil {
		t.logger.WarnContext(ctx, "the facts were not sent")
	}
}

func (t *ChatTurns) begin(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if _, busy := t.running[key]; busy {
		return false
	}
	t.running[key] = struct{}{}

	return true
}

func (t *ChatTurns) end(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	delete(t.running, key)
}

func (t *ChatTurns) say(ctx context.Context, to ChatTarget, text string) {
	if err := t.out.Say(ctx, to, text); err != nil {
		t.logger.WarnContext(ctx, "a reply was not sent")
	}
}

// history is the thread a message continues. A thread whose transcript is gone
// is answered on its own, and the person is told when it is old enough that the
// transcript expired.
func (t *ChatTurns) history(ctx context.Context, d ChatDelivery, to ChatTarget, organization uint) ([]ChatMessage, bool) {
	now := t.now()
	transcript, err := t.transcripts.Load(ctx, organization, store.PlatformSlack, conversationRef(d), now)
	switch {
	case err == nil:
		messages := make([]ChatMessage, 0, len(transcript.Messages))
		for _, m := range transcript.Messages {
			messages = append(messages, ChatMessage{Role: m.Role, Content: m.Content})
		}

		return messages, true
	case errors.Is(err, store.ErrTranscriptNotFound):
		if !d.ThreadAt.IsZero() && now.Sub(d.ThreadAt) > chatTranscriptWindow {
			t.say(ctx, to, chatThreadGone)
		}

		return []ChatMessage{}, true
	default:
		t.logger.ErrorContext(ctx, "a transcript could not be read")
		t.say(ctx, to, chatTurnFailed)

		return nil, false
	}
}

// keep saves the thread with the turn's two new messages, and the last 32 are
// all a later turn reads.
func (t *ChatTurns) keep(ctx context.Context, d ChatDelivery, scope auth.Scope, history, added []ChatMessage) {
	messages := append(append([]ChatMessage(nil), history...), added...)
	if len(messages) > maxChatMessages {
		messages = messages[len(messages)-maxChatMessages:]
	}
	kept := make([]store.TranscriptMessage, 0, len(messages))
	for _, m := range messages {
		kept = append(kept, store.TranscriptMessage{Role: m.Role, Content: m.Content})
	}

	now := t.now()
	err := t.transcripts.Save(ctx, store.ChatTranscript{
		OrganizationID: scope.OrganizationID, Platform: store.PlatformSlack, Ref: conversationRef(d), Account: d.UserID,
		TeamID: scope.Team.ID, Messages: kept, ExpiresAt: now.Add(chatTranscriptWindow),
	}, now)
	if err != nil {
		t.logger.ErrorContext(ctx, "a transcript could not be saved")
	}
}

// conversationRef names a conversation inside its Chat connection: Slack's
// channel and thread.
func conversationRef(d ChatDelivery) string { return d.Channel + "/" + d.Thread }

func turnFailure(err error) string {
	switch {
	case errors.Is(err, ErrAssistantUnavailable):
		return chatNoKey
	case errors.Is(err, context.DeadlineExceeded):
		return chatTurnTimedOut
	default:
		return chatTurnFailed
	}
}

// turnReason is a short name for why a turn failed, which says nothing a person
// or a model wrote.
func turnReason(err error) string {
	switch {
	case errors.Is(err, ErrAssistantUnavailable):
		return "no key"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "model or tool error"
	}
}

// turnStream puts an answer in one message, and in a second when the first is
// full.
type turnStream struct {
	ctx    context.Context
	out    *ChatOutbound
	to     ChatTarget
	logger *slog.Logger

	stream ChatStream
	// size is how many characters the open message holds.
	size int
	// sent is the answer written so far, without the lines that join messages,
	// to tell what a finished reply adds.
	sent    strings.Builder
	broken  bool
	noAgent bool
}

// write adds a piece of the answer.
func (s *turnStream) write(text string) {
	for text != "" && !s.broken {
		if s.stream != nil && s.size >= chatMessageLimit {
			s.rotate()
		}
		if s.stream == nil && !s.open() {
			return
		}

		piece, rest := splitAt(text, chatMessageLimit-s.size)
		if s.add(piece) {
			s.sent.WriteString(piece)
		}
		text = rest
	}
}

// splitAt cuts text to at most limit characters, after a space when there is
// one near the end so a word, a link or a credential is not cut.
func splitAt(text string, limit int) (piece, rest string) {
	runes := []rune(text)
	if len(runes) <= limit {
		return text, ""
	}
	cut := limit
	for i := limit; i > limit*8/10; i-- {
		if runes[i-1] == ' ' || runes[i-1] == '\n' {
			cut = i

			break
		}
	}

	return string(runes[:cut]), string(runes[cut:])
}

// add appends text to the open message and says whether Slack took it.
func (s *turnStream) add(text string) bool {
	if err := s.stream.Append(s.ctx, text); err != nil {
		s.logger.WarnContext(s.ctx, "the reply could not be streamed")
		s.broken = true

		return false
	}
	s.size += utf8.RuneCountInString(text)

	return true
}

func (s *turnStream) open() bool {
	stream, err := s.out.OpenStream(s.ctx, s.to)
	if err != nil {
		s.broken = true
		s.noAgent = errors.Is(err, ErrChatNoAgentExperience)
		s.logger.WarnContext(s.ctx, "the reply could not be started")

		return false
	}
	s.stream, s.size = stream, 0

	return true
}

// rotate ends the full message and starts the next, which says it continues.
func (s *turnStream) rotate() {
	s.stop()
	if !s.open() {
		return
	}
	s.add(chatContinued + "\n\n")
}

func (s *turnStream) stop() {
	if s.stream == nil {
		return
	}
	if err := s.stream.Stop(s.ctx); err != nil {
		s.logger.WarnContext(s.ctx, "the reply could not be ended")
	}
	s.stream = nil
}

// finish adds what the reply holds beyond what was streamed, which is all of it
// for an answer that arrived whole and the sentence that replaces a refusal,
// and ends the message.
func (s *turnStream) finish(reply string) {
	streamed := strings.TrimRight(s.sent.String(), " \n")
	switch {
	case s.sent.Len() == 0:
		s.write(reply)
	case strings.HasPrefix(reply, streamed):
		s.write(reply[len(streamed):])
	default:
		s.write("\n\n" + reply)
	}
	s.stop()
}

// fail ends the answer with a sentence about what went wrong, in the message
// the partial answer is in, or alone when there is none.
func (s *turnStream) fail(sentence string) {
	if s.stream == nil {
		if err := s.out.Say(s.ctx, s.to, sentence); err != nil {
			s.logger.WarnContext(s.ctx, "a reply was not sent")
		}

		return
	}
	s.write("\n\n" + sentence)
	s.stop()
}
