package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/percona/pds/adapter/internal/store"
)

// What the app says to a person who has not linked, or whose link is gone.
const (
	chatConnectPrompt = "Connect your PDS account to use PDS here."
	chatMembersOnly   = "Only members of this workspace can use PDS here."
	chatLinkedFormat  = "Connected as %s, team %s. Ask again."
)

// ChatLinkNotice says in the chat that a person linked their account.
type ChatLinkNotice struct {
	out    *ChatOutbound
	logger *slog.Logger
}

// NewChatLinkNotice returns the notifier OAuth tells when a chat account is
// linked.
func NewChatLinkNotice(out *ChatOutbound, logger *slog.Logger) *ChatLinkNotice {
	return &ChatLinkNotice{out: out, logger: logger}
}

// Linked posts one message in the thread where the person asked.
func (n *ChatLinkNotice) Linked(ctx context.Context, link store.ChatLink, summary ChatLinkSummary) {
	to := ChatTarget{WorkspaceID: link.Workspace, UserID: link.User, Channel: link.Channel, Thread: link.Thread}
	if err := n.out.Say(ctx, to, fmt.Sprintf(chatLinkedFormat, summary.Username, summary.Team)); err != nil {
		n.logger.WarnContext(ctx, "the link confirmation was not sent", "err", err)
	}
}

// ChatLinking runs the part of a conversation that comes before the person has
// a PDS user: offering the link, ending a link that no longer holds, and the
// app's home view.
type ChatLinking struct {
	platform  ChatPlatform
	out       *ChatOutbound
	oauth     *OAuth
	workspace *SlackConnection
	logger    *slog.Logger
	turns     *ChatTurns
}

// ChatLinkingOption configures a ChatLinking.
type ChatLinkingOption func(*ChatLinking)

// WithLinkingTurns sets who answers the messages of a linked person. Without
// it such a message is ignored.
func WithLinkingTurns(turns *ChatTurns) ChatLinkingOption {
	return func(l *ChatLinking) { l.turns = turns }
}

// NewChatLinking returns the linking side of the chat integration.
func NewChatLinking(
	platform ChatPlatform, out *ChatOutbound, oauth *OAuth, workspace *SlackConnection, logger *slog.Logger, options ...ChatLinkingOption,
) *ChatLinking {
	l := &ChatLinking{platform: platform, out: out, oauth: oauth, workspace: workspace, logger: logger}
	for _, option := range options {
		option(l)
	}

	return l
}

// Handle acts on one event about a person.
func (l *ChatLinking) Handle(ctx context.Context, d ChatDelivery) {
	var err error
	switch d.Event {
	case ChatEventMessage:
		err = l.message(ctx, d)
	case ChatEventHomeOpened:
		err = l.home(ctx, d)
	case ChatEventDisconnect:
		if err = l.oauth.UnlinkChat(ctx, d.WorkspaceID, d.UserID, ""); err == nil {
			err = l.home(ctx, d)
		}
	case ChatEventUserLeft:
		err = l.oauth.UnlinkChat(ctx, d.WorkspaceID, d.UserID, ActorSystem)
	case ChatEventStopped:
		if l.turns != nil {
			l.turns.Stop(d)
		}
	case ChatEventDecision:
		if l.turns != nil {
			l.turns.Decide(ctx, d, func(ctx context.Context) (AgentCaller, error) {
				return l.oauth.AuthenticateChat(ctx, d.WorkspaceID, d.UserID)
			})
		}
	}
	if err != nil {
		l.logger.ErrorContext(ctx, "a chat event was not handled", "event", string(d.Event), "err", err)
	}
}

func (l *ChatLinking) message(ctx context.Context, d ChatDelivery) error {
	to := ChatTarget{WorkspaceID: d.WorkspaceID, UserID: d.UserID, Channel: d.Channel, Thread: d.Thread}

	caller, err := l.oauth.AuthenticateChat(ctx, d.WorkspaceID, d.UserID)
	var ended *ChatSessionEnded
	switch {
	case err == nil:
		if l.turns != nil {
			l.turns.Ask(ctx, d, caller)
		}

		return nil
	case errors.Is(err, ErrChatNotLinked):
		return l.offer(ctx, d, to, chatConnectPrompt)
	case errors.As(err, &ended):
		return l.offer(ctx, d, to, ended.Message())
	default:
		return err
	}
}

// offer sends the Connect button to someone who is a member of the workspace,
// and the reason they cannot link to someone who is not.
func (l *ChatLinking) offer(ctx context.Context, d ChatDelivery, to ChatTarget, text string) error {
	link, notice, err := l.connectURL(ctx, d, to)
	if err != nil {
		return err
	}
	if notice != "" {
		return l.out.Say(ctx, to, notice)
	}

	return l.out.OfferConnect(ctx, to, text, link)
}

// connectURL parks a link for the person and returns where it opens. A person
// who may not link gets the sentence that says so and no link.
func (l *ChatLinking) connectURL(ctx context.Context, d ChatDelivery, to ChatTarget) (link, notice string, err error) {
	person, err := l.platform.Person(ctx, d.WorkspaceID, d.UserID)
	if err != nil {
		return "", "", fmt.Errorf("look up the chat account: %w", err)
	}
	if !person.Member {
		return "", chatMembersOnly, nil
	}

	name, err := l.workspace.WorkspaceName(ctx, d.WorkspaceID)
	if err != nil {
		return "", "", err
	}
	token, err := l.oauth.StartChatLink(ctx, store.ChatLink{
		Workspace: d.WorkspaceID, WorkspaceName: name, User: d.UserID, UserName: person.DisplayName,
		Email: person.Email, Channel: to.Channel, Thread: to.Thread,
	})
	if err != nil {
		return "", "", err
	}

	return l.oauth.ChatLinkURL(token), "", nil
}

func (l *ChatLinking) home(ctx context.Context, d ChatDelivery) error {
	home := ChatHome{}

	caller, err := l.oauth.AuthenticateChat(ctx, d.WorkspaceID, d.UserID)
	var ended *ChatSessionEnded
	switch {
	case err == nil:
		scope := caller.Caller.Identity.Scope
		home = ChatHome{Linked: true, Username: scope.UserName, Team: scope.Team.Name}
	case errors.Is(err, ErrChatNotLinked):
	case errors.As(err, &ended):
		home.Notice = ended.Message()
	default:
		return err
	}

	if !home.Linked {
		link, notice, err := l.connectURL(ctx, d, ChatTarget{})
		switch {
		case errors.Is(err, ErrChatLinkRate):
		case err != nil:
			return err
		case notice != "":
			home.Notice = notice
		default:
			home.ConnectURL = link
		}
	}

	return l.out.ShowHome(ctx, d.WorkspaceID, d.UserID, home)
}
