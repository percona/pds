package service

import (
	"context"
	"crypto/rand"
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
	chatSlackNoDelete = "Deleting a database is not available from Slack. Open the database in the console to delete it."
	chatSlackReadOnly = "Changes from Slack are turned off for your organization. You can still ask questions here, or make the change in the console."
	chatTooFast       = "You're sending messages faster than PDS can answer. Try again in a few minutes."
	chatTurnNotStored = "Your answer was sent, but PDS could not keep this conversation. Earlier messages may be missing next time."
	chatStopped       = "Stopped."
	chatInterrupted   = "This reply was interrupted. Send your message again."
)

// The most one person and one workspace may send, in any sliding window.
const (
	chatPersonLimit     = 20
	chatPersonWindow    = 10 * time.Minute
	chatWorkspaceLimit  = 200
	chatWorkspaceWindow = time.Hour
	chatLimiterKeys     = 10000
	// turnLimit is the longest a turn can run, so a reply left open for longer
	// than this has no process writing it.
	turnLimit = chatBudget + time.Minute
)

// ChatTranscripts keeps the thread of each conversation on a chat platform.
type ChatTranscriptStore interface {
	Load(ctx context.Context, organization uint, platform, ref, account string, team uint, now time.Time) (store.ChatTranscript, error)
	Save(ctx context.Context, transcript store.ChatTranscript, now time.Time) error
	// OpenStreams lists the replies a platform's conversations left open.
	OpenStreams(ctx context.Context, platform string) ([]store.OpenStream, error)
	// CloseStream records that a conversation's open reply was ended.
	CloseStream(ctx context.Context, organization uint, platform, ref string) error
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
	// recoverEvery is how long recovery waits to try again while the transcripts
	// cannot be read.
	recoverEvery time.Duration
	// id names this process on the replies it streams, and started is when it
	// began, so recovery closes only what an earlier process left.
	id      string
	started time.Time

	mu      sync.Mutex
	running map[string]*turnRun
	// cards are the approval cards posted and not yet forgotten, by approval id.
	cards map[string]*turnCard

	people     *rateLimiter
	workspaces *rateLimiter
}

// turnRun is a turn that is answering, and what a stop for it must match.
type turnRun struct {
	workspace, user, channel, thread string
	stop                             chan struct{}
}

// ChatTurnsOption configures ChatTurns.
type ChatTurnsOption func(*ChatTurns)

// WithTurnClock sets the clock transcripts expire by.
func WithTurnClock(now func() time.Time) ChatTurnsOption {
	return func(t *ChatTurns) { t.now = now }
}

// NewChatTurns returns the turn runner.
func NewChatTurns(out *ChatOutbound, chat *Chat, transcripts ChatTranscriptStore, logger *slog.Logger, options ...ChatTurnsOption) *ChatTurns {
	t := &ChatTurns{out: out, chat: chat, transcripts: transcripts, logger: logger, now: time.Now, recoverEvery: 5 * time.Second, id: rand.Text(), running: map[string]*turnRun{}, cards: map[string]*turnCard{}}
	for _, option := range options {
		option(t)
	}
	t.started = t.now()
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
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), turnLimit)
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
	run := &turnRun{workspace: d.WorkspaceID, user: d.UserID, channel: d.Channel, thread: d.Thread, stop: make(chan struct{})}
	if !t.begin(key, run) {
		t.say(ctx, to, chatBusy)

		return
	}
	defer t.end(key)

	// The key is the asker's Organization's, so Ready reads it as the asker.
	asker := auth.WithIdentity(ctx, caller.Caller.Identity)
	if err := t.chat.Ready(asker); err != nil {
		t.logger.WarnContext(ctx, "a chat turn could not start", "reason", turnReason(err))
		t.say(ctx, to, turnFailure(err))

		return
	}
	if err := t.out.SetStatus(ctx, to, "Thinking"); errors.Is(err, ErrChatNoAgentExperience) {
		t.say(ctx, to, chatPaidPlan)

		return
	} else if err != nil {
		t.logger.WarnContext(ctx, "the status line was not set")
	}

	history, ok := t.history(ctx, d, to, scope)
	if !ok {
		return
	}

	out := &turnStream{ctx: ctx, out: t.out, to: to, logger: t.logger}
	out.opened = func(ref string) { t.keep(ctx, d, scope, history, nil, ref) }
	var refused, deleteAsked atomic.Bool
	facts := newTurnFacts()
	request := ChatRequest{
		Provider: ProviderAnthropic, Model: claude.DefaultModel, Message: message, Transcript: history, Stop: run.stop,
		Progress: func(p ChatProgress) {
			if err := t.out.SetStatus(ctx, to, p.Label); err != nil {
				t.logger.WarnContext(ctx, "the status line was not set")
			}
		},
		Text: out.write, ToolResult: facts.hear,
		Approval: func(approval ChatApproval) {
			out.stop()
			t.showCard(asker, to, caller.Caller.Identity, approval)
		},
		Settled: func(end ChatApprovalEnd) { t.settleCard(ctx, end) },
	}
	if !caller.Caller.Access.Allows(auth.AccessChange) {
		// Below the change tier the tools are served at the link's access, so no
		// change tool exists and no card can be asked for. At the change tier
		// the Chat's own tier stands, so a delete reaches the approver, which
		// points the person to the console.
		request.Access = caller.Caller.Access
	}
	if caller.SlackConversations != store.SlackChange {
		request.NoChanges, request.Refused = chatSlackReadOnly, func() { refused.Store(true) }
	}
	request.DeleteRefused = func() { deleteAsked.Store(true) }
	reply, err := t.chat.Reply(asker, request)
	if err != nil {
		t.logger.WarnContext(ctx, "a chat turn did not finish", "reason", turnReason(err))
		out.fail(turnFailure(err))
		t.closeStream(ctx, d, scope, out)

		return
	}

	if reply.Stopped {
		out.flush(reply.Text)
		out.fail(stoppedSentence(reply))
		t.closeStream(ctx, d, scope, out)

		return
	}

	out.finish(reply.Text)
	if refused.Load() {
		t.say(ctx, to, chatSlackReadOnly)
	}
	if deleteAsked.Load() {
		t.say(ctx, to, chatSlackNoDelete)
	}
	if out.noAgent {
		t.say(ctx, to, chatPaidPlan)
	} else {
		t.show(ctx, to, facts)
	}
	t.keep(ctx, d, scope, history, reply.Messages, "")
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

func (t *ChatTurns) begin(key string, run *turnRun) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if _, busy := t.running[key]; busy {
		return false
	}
	t.running[key] = run

	return true
}

// Stop ends the turn answering the person in the thread, if there is one. A
// stop for anyone else's thread, or for a turn that already ended, does nothing.
func (t *ChatTurns) Stop(d ChatDelivery) {
	t.mu.Lock()
	defer t.mu.Unlock()

	for _, run := range t.running {
		if run.workspace == d.WorkspaceID && run.user == d.UserID && run.channel == d.Channel && run.thread == d.Thread {
			select {
			case <-run.stop:
			default:
				close(run.stop)
			}
		}
	}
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
func (t *ChatTurns) history(ctx context.Context, d ChatDelivery, to ChatTarget, scope auth.Scope) ([]ChatMessage, bool) {
	now := t.now()
	transcript, err := t.transcripts.Load(ctx, scope.OrganizationID, store.PlatformSlack, conversationRef(d), d.UserID, scope.Team.ID, now)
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
//
// open names the reply being streamed while the turn runs, and is empty once it
// ended.
func (t *ChatTurns) keep(ctx context.Context, d ChatDelivery, scope auth.Scope, history, added []ChatMessage, open string) {
	messages := append(append([]ChatMessage(nil), history...), added...)
	if len(messages) > maxChatMessages {
		messages = messages[len(messages)-maxChatMessages:]
	}
	kept := make([]store.TranscriptMessage, 0, len(messages))
	for _, m := range messages {
		kept = append(kept, store.TranscriptMessage{Role: m.Role, Content: m.Content})
	}

	var owner string
	if open != "" {
		owner = t.id
	}
	now := t.now()
	err := t.transcripts.Save(ctx, store.ChatTranscript{
		OrganizationID: scope.OrganizationID, Platform: store.PlatformSlack, Ref: conversationRef(d), Account: d.UserID,
		TeamID: scope.Team.ID, Messages: kept, ExpiresAt: now.Add(chatTranscriptWindow), OpenStream: open, StreamOwner: owner,
	}, now)
	if err != nil {
		t.logger.ErrorContext(ctx, "a transcript could not be saved")
	}
}

// closeStream records that a turn that streamed a reply ended it. A turn that
// never opened one has nothing to clear.
func (t *ChatTurns) closeStream(ctx context.Context, d ChatDelivery, scope auth.Scope, out *turnStream) {
	if !out.marked {
		return
	}
	if err := t.transcripts.CloseStream(ctx, scope.OrganizationID, store.PlatformSlack, conversationRef(d)); err != nil {
		t.logger.ErrorContext(ctx, "an open reply could not be cleared from a transcript")
	}
}

// Recover ends the replies an earlier process left open, so Slack stops showing
// them as being written. It leaves alone a reply this process is writing, one a
// process that started after this one opened, and one another process wrote to
// within a turn's time limit, which may still be live: it looks again for that
// one until it is old. It waits and tries again while the transcripts cannot be
// read, which is until the database is up, and returns when nothing is left to
// close or ctx ends. A reply Slack no longer finds is forgotten, so it is not
// tried again.
func (t *ChatTurns) Recover(ctx context.Context) {
	for {
		open, err := t.transcripts.OpenStreams(ctx, store.PlatformSlack)
		if err == nil {
			waiting := false
			for _, stream := range open {
				switch {
				case stream.Owner == t.id || stream.OpenedAt.After(t.started):
				case t.now().Sub(stream.OpenedAt) < turnLimit:
					waiting = true
				default:
					t.interrupted(ctx, stream)
				}
			}
			if !waiting {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(t.recoverEvery):
		}
	}
}

func (t *ChatTurns) interrupted(ctx context.Context, open store.OpenStream) {
	stream, err := t.out.ResumeStream(ctx, open.Stream)
	if err == nil {
		err = stream.Append(ctx, chatInterrupted)
	}
	if err == nil {
		err = stream.Stop(ctx)
	}
	if err != nil {
		t.logger.WarnContext(ctx, "a reply left open by a restart could not be closed")
	}
	if err := t.transcripts.CloseStream(ctx, open.OrganizationID, open.Platform, open.Ref); err != nil {
		t.logger.ErrorContext(ctx, "an open reply could not be cleared from a transcript")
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

// changeNouns say what each change tool does, for a sentence about a change
// that keeps running.
var changeNouns = map[string]string{
	"create_database":     "creation",
	"scale_database":      "scaling",
	"backup_database":     "backup",
	"restore_database":    "restore",
	"delete_database":     "deletion",
	"set_backup_schedule": "backup schedule change",
}

// stoppedSentence ends a reply that was stopped, and says so when a change had
// already been submitted, because a stop does not cancel it.
func stoppedSentence(reply *ChatReply) string {
	if !reply.ChangeStarted {
		return chatStopped
	}
	change, known := changeNouns[reply.ChangeTool]
	if !known {
		change = "change"
	}
	if reply.ChangeDatabase == "" {
		return chatStopped + " The " + change + " was already started and keeps running. You can follow it in Activity."
	}
	return chatStopped + " The " + change + " of " + reply.ChangeDatabase + " was already started and keeps running. You can follow it in Activity."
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
	// opened hears the reference of each message the reply opens, and marked
	// is set once one was reported.
	opened func(ref string)
	marked bool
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
	if s.opened != nil {
		s.opened(stream.Ref())
		s.marked = true
	}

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
	s.flush(reply)
	s.stop()
}

func (s *turnStream) flush(reply string) {
	streamed := strings.TrimRight(s.sent.String(), " \n")
	switch {
	case s.sent.Len() == 0:
		s.write(reply)
	case strings.HasPrefix(reply, streamed):
		s.write(reply[len(streamed):])
	default:
		s.write("\n\n" + reply)
	}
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
