package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// chatMaxBody is the most a request may carry.
	chatMaxBody = 1 << 20
	// chatEventMemory is how long an event id is remembered. Platforms retry
	// within minutes, so an hour covers every retry.
	chatEventMemory = time.Hour
	// chatHandlerTimeout bounds work started by an event, which outlives the
	// request that carried it.
	chatHandlerTimeout = time.Minute
	// chatMaxWork is how much work started by events may run at once. Slack
	// retries a request that is told to wait.
	chatMaxWork = 64
)

// ErrChatInboundBusy means the work already running is at its limit, so the request
// is not started. The platform retries it.
var ErrChatInboundBusy = errors.New("the chat endpoint is busy")

// ChatAck is the answer to a request that passed every check.
type ChatAck struct {
	// Challenge is what the platform's endpoint check expects back.
	Challenge string
}

// ChatInbound takes requests from a chat platform in. It runs the checks that
// hold on every platform, refusing before anything is acted on, and
// acknowledges at once: what an event asks for runs after the answer, because
// platforms give an endpoint seconds to reply.
type ChatInbound struct {
	platform   ChatPlatform
	connection *SlackConnection
	linking    *ChatLinking
	logger     *slog.Logger
	now        func() time.Time
	enabled    func(context.Context) bool
	limit      int
	running    atomic.Int32

	mu   sync.Mutex
	seen map[string]time.Time
	work sync.WaitGroup
}

// ChatInboundOption configures a ChatInbound.
type ChatInboundOption func(*ChatInbound)

// WithInboundClock sets the clock event ids and timestamps are judged by.
func WithInboundClock(now func() time.Time) ChatInboundOption {
	return func(c *ChatInbound) { c.now = now }
}

// WithInboundEnabled sets the check every request makes before it is acted on.
// While it says no, a signed request gets the refusal an unknown workspace
// gets, so turning Slack off stops it without a restart.
func WithInboundEnabled(enabled func(context.Context) bool) ChatInboundOption {
	return func(c *ChatInbound) { c.enabled = enabled }
}

// WithInboundLimit sets how many started tasks may run at once.
func WithInboundLimit(limit int) ChatInboundOption {
	return func(c *ChatInbound) { c.limit = limit }
}

// WithInboundLinking sets who answers the events about a person.
func WithInboundLinking(linking *ChatLinking) ChatInboundOption {
	return func(c *ChatInbound) { c.linking = linking }
}

// WithInboundLogger sets the logger. It is given a reason for each refusal and
// never a body, a token or a secret.
func WithInboundLogger(logger *slog.Logger) ChatInboundOption {
	return func(c *ChatInbound) { c.logger = logger }
}

// NewChatInbound returns the inbound side of the chat integration for one
// platform and the connection it serves.
func NewChatInbound(platform ChatPlatform, connection *SlackConnection, options ...ChatInboundOption) *ChatInbound {
	c := &ChatInbound{
		platform: platform, connection: connection, logger: slog.Default(), now: time.Now, limit: chatMaxWork,
		seen: map[string]time.Time{},
	}
	for _, option := range options {
		option(c)
	}

	return c
}

// Receive checks one request and starts what it asks for. A request that fails
// a check wraps ErrChatRefused and one line is logged with the reason alone.
// The body is read to a limit, authenticated as raw bytes, and only then
// parsed.
func (c *ChatInbound) Receive(ctx context.Context, header http.Header, body io.Reader) (ChatAck, error) {
	ack, err := c.receive(ctx, header, body)
	if reason := ChatRefusalReason(err); reason != "" {
		c.logger.WarnContext(ctx, "chat request refused", "reason", reason)
	}

	return ack, err
}

func (c *ChatInbound) receive(ctx context.Context, header http.Header, body io.Reader) (ChatAck, error) {
	raw, err := io.ReadAll(io.LimitReader(body, chatMaxBody+1))
	if err != nil {
		return ChatAck{}, refuseChat("body unreadable")
	}
	if len(raw) > chatMaxBody {
		return ChatAck{}, refuseChat("body too large")
	}

	now := c.now()
	if err := c.platform.Authenticate(header, raw, now); err != nil {
		return ChatAck{}, err
	}
	delivery, err := c.platform.Decode(header.Get("Content-Type"), raw)
	if err != nil {
		return ChatAck{}, err
	}
	if delivery.Challenge != "" {
		return ChatAck{Challenge: delivery.Challenge}, nil
	}

	if c.enabled != nil && !c.enabled(ctx) {
		return ChatAck{}, refuseChat("slack is not enabled")
	}
	if err := c.connection.Known(ctx, delivery.WorkspaceID, delivery.AppID); err != nil {
		if errors.Is(err, ErrSlackNotConnected) || errors.Is(err, ErrSlackUnavailable) {
			return ChatAck{}, refuseChat("workspace or app not connected")
		}

		return ChatAck{}, fmt.Errorf("check the chat connection: %w", err)
	}
	if int(c.running.Load()) >= c.limit {
		return ChatAck{}, ErrChatInboundBusy
	}
	if c.repeated(delivery.EventID, now) {
		return ChatAck{}, nil
	}

	switch delivery.Event {
	case ChatEventUninstalled:
		c.start(ctx, func(ctx context.Context) {
			if err := c.connection.Uninstalled(ctx, delivery.WorkspaceID); err != nil {
				c.logger.ErrorContext(ctx, "slack uninstall cleanup failed", "err", err)
			}
		})
	case ChatEventMessage, ChatEventHomeOpened, ChatEventDisconnect, ChatEventUserLeft, ChatEventStopped, ChatEventDecision:
		if c.linking != nil {
			c.start(ctx, func(ctx context.Context) { c.linking.Handle(ctx, delivery) })
		}
	}

	return ChatAck{}, nil
}

// repeated reports whether an event id was already taken in the last hour, and
// remembers it if not. A delivery without an id is never a repeat.
func (c *ChatInbound) repeated(eventID string, now time.Time) bool {
	if eventID == "" {
		return false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	for id, at := range c.seen {
		if now.Sub(at) >= chatEventMemory {
			delete(c.seen, id)
		}
	}
	if _, ok := c.seen[eventID]; ok {
		return true
	}
	c.seen[eventID] = now

	return false
}

// start runs work after the request has been answered.
func (c *ChatInbound) start(ctx context.Context, work func(context.Context)) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), chatHandlerTimeout)

	c.work.Add(1)
	c.running.Add(1)
	go func() {
		defer c.work.Done()
		defer c.running.Add(-1)
		defer cancel()

		work(ctx)
	}()
}

// Wait blocks until the work started by received events is done.
func (c *ChatInbound) Wait() { c.work.Wait() }
