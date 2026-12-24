package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/log"
	"github.com/percona/pds/adapter/internal/store"
)

// chatOfferLimit is how many links one chat account may be sent in a link's
// lifetime, so messaging the app over and over parks no more than a few rows.
const chatOfferLimit = 5

// chatLinkScope is what a link asks for. A Slack session is never offered more.
const chatLinkScope = "pds:read pds:change"

// chatLinkPath is the route that opens a link.
const chatLinkPath = "/oauth/chat-link?request="

// chatLinkDonePath is where a finished or refused link sends the browser. The
// console lives under /app/ because the root of a host can be the public site.
const chatLinkDonePath = "/app/"

// Errors a caller outside the token endpoints tells apart when a person links
// a chat account.
var (
	// ErrChatOrganization means the person's Organization is not the one the
	// chat workspace is connected to.
	ErrChatOrganization = errors.New("this Slack workspace is connected to a different organization")
	// ErrChatEmail means the chat account and the User both have an email and
	// the two differ.
	ErrChatEmail = errors.New("the Slack account and the PDS user have different emails")
	// ErrChatNotLinked means no PDS User is linked to the chat account.
	ErrChatNotLinked = errors.New("that chat account is not linked")
	// ErrChatLinkRate means the chat account asked for too many links.
	ErrChatLinkRate = errors.New("too many link requests")
)

// ChatEndReason is why a chat session stopped holding.
type ChatEndReason string

// The reasons a link ends when a message arrives.
const (
	ChatEndExpired ChatEndReason = "expired"
	ChatEndAccess  ChatEndReason = "access"
	ChatEndTeam    ChatEndReason = "team"
)

// ChatSessionEnded is the answer to a message from an account whose session
// failed a check. The session is already deleted.
type ChatSessionEnded struct{ Reason ChatEndReason }

func (e *ChatSessionEnded) Error() string { return "the chat session ended: " + string(e.Reason) }

// Message is a sentence for the person that says what to do.
func (e *ChatSessionEnded) Message() string {
	switch e.Reason {
	case ChatEndAccess:
		return "You no longer have access in PDS. Ask an admin to add you, then connect again."
	case ChatEndTeam:
		return "Your team changed. Connect again."
	default:
		return "Your PDS connection expired. Connect again."
	}
}

// ChatIdentity is the chat account a pending link is for.
type ChatIdentity struct {
	WorkspaceID   string
	WorkspaceName string
	UserName      string
}

func chatIdentityOf(row store.OAuthRequest) *ChatIdentity {
	if row.Chat.User == "" {
		return nil
	}

	return &ChatIdentity{WorkspaceID: row.Chat.Workspace, WorkspaceName: row.Chat.WorkspaceName, UserName: row.Chat.UserName}
}

// ChatWorkspaces says which Organization a chat workspace is connected to.
type ChatWorkspaces interface {
	WorkspaceOrganization(ctx context.Context, workspaceID string) (uint, error)
}

// ChatLinkSummary is who a chat account was linked to, for the message that
// says it worked.
type ChatLinkSummary struct {
	Username string
	Team     string
}

// ChatLinkNotifier is told when a chat account is linked.
type ChatLinkNotifier interface {
	Linked(ctx context.Context, link store.ChatLink, summary ChatLinkSummary)
}

type chatLinks struct {
	workspaces ChatWorkspaces
	notifier   ChatLinkNotifier
}

// WithOAuthChat lets people link a chat account: it names where a workspace's
// Organization is read and who hears that a link was made.
func WithOAuthChat(workspaces ChatWorkspaces, notifier ChatLinkNotifier) OAuthOption {
	return func(o *OAuth) { o.chat = chatLinks{workspaces: workspaces, notifier: notifier} }
}

// StartChatLink parks a link for a chat account and returns the one time token
// that opens the consent page. The link is bound to the chat identity, not to
// a User, so the page warns whoever opens it to continue only for their own
// account.
func (o *OAuth) StartChatLink(ctx context.Context, link store.ChatLink) (string, error) {
	if !o.chatOffers.allow(link.Workspace + "/" + link.User) {
		return "", ErrChatLinkRate
	}
	if err := o.store.PurgeOAuth(ctx, o.now()); err != nil {
		log.FromContext(ctx).WarnContext(ctx, "expired authorization state was not purged", "err", err)
	}

	token, hash, err := auth.NewToken()
	if err != nil {
		return "", fmt.Errorf("make a link: %w", err)
	}

	now := o.now()
	if err := o.store.CreateRequest(ctx, store.OAuthRequest{
		Hash: hash, ClientID: store.ChatSessionKind, ClientName: "Slack", ClientKind: store.ChatSessionKind,
		Scope: chatLinkScope, Resource: o.resource, CreatedAt: now, ExpiresAt: now.Add(pendingRequestLifetime), Chat: link,
	}); err != nil {
		return "", fmt.Errorf("park the link: %w", err)
	}

	return token, nil
}

// chatOrganization is the Organization a workspace is connected to.
func (o *OAuth) chatOrganization(ctx context.Context, workspaceID string) (uint, error) {
	if o.chat.workspaces == nil {
		return 0, ErrChatOrganization
	}

	organization, err := o.chat.workspaces.WorkspaceOrganization(ctx, workspaceID)
	if errors.Is(err, store.ErrSlackWorkspaceUnknown) {
		return 0, ErrChatOrganization
	}
	if err != nil {
		return 0, fmt.Errorf("read the chat workspace: %w", err)
	}

	return organization, nil
}

// approveChat links the chat account to the person who consented: the
// workspace must be their Organization's, and when both sides know an email
// the two must match. The new session replaces any older link of the person or
// of the chat account.
func (o *OAuth) approveChat(
	ctx context.Context, who auth.Identity, token string, row store.OAuthRequest, placement store.Placement, consent Consent,
) (string, error) {
	organization, err := o.chatOrganization(ctx, row.Chat.Workspace)
	if err != nil {
		return "", err
	}
	if organization != placement.OrganizationID {
		return "", ErrChatOrganization
	}
	if row.Chat.Email != "" && placement.Email != "" && !strings.EqualFold(row.Chat.Email, placement.Email) {
		return "", ErrChatEmail
	}

	if _, err := o.store.TakeRequest(ctx, auth.HashToken(token), o.now()); err != nil {
		if errors.Is(err, store.ErrOAuthRequestUnknown) {
			return "", ErrAuthorizationGone
		}

		return "", err
	}

	id, err := randomID("", 16)
	if err != nil {
		return "", err
	}
	now := o.now()
	replaced, err := o.store.ReplaceChatSession(ctx, store.AgentSession{
		ID: id, UserID: who.Scope.UserID, OrganizationID: placement.OrganizationID, TeamID: consent.TeamID, Method: who.Method,
		Access: string(consent.Grants.Access), ClientID: row.ClientID, ClientName: row.ClientName,
		ClientKind: row.ClientKind, Resource: row.Resource,
		CreatedAt: now, LastUsedAt: now, ExpiresAt: now.Add(o.lifetime),
		ChatWorkspace: row.Chat.Workspace, ChatWorkspaceName: row.Chat.WorkspaceName,
		ChatUser: row.Chat.User, ChatUserName: row.Chat.UserName,
	})
	if err != nil {
		return "", fmt.Errorf("link the chat account: %w", err)
	}

	for _, old := range replaced {
		o.recordChat(asSessionUser(ctx, old), ActionSlackUnlink, old, "")
	}
	team, err := o.resolveTeam(ctx, placement, consent.TeamID)
	if err != nil {
		return "", err
	}
	linked := store.AgentSession{
		UserID: who.Scope.UserID, OrganizationID: placement.OrganizationID, TeamID: team.ID,
		ChatWorkspaceName: row.Chat.WorkspaceName, ChatUserName: row.Chat.UserName,
	}
	o.recordChat(asSessionUser(ctx, linked), ActionSlackLink, linked, "")
	log.FromContext(ctx).InfoContext(ctx, "a chat account was linked",
		"user", who.Scope.UserID, "organization", placement.OrganizationID, "team", team.ID, "access", consent.Grants.Access)

	if o.chat.notifier != nil {
		o.chat.notifier.Linked(ctx, row.Chat, ChatLinkSummary{Username: placement.Username, Team: team.Name})
	}

	return o.issuer + chatLinkDonePath, nil
}

// AuthenticateChat resolves a chat account to the person it is linked to, with
// the checks a bearer token gets: they must still belong where the link was
// made, in the Team it acts in, within the Organization's AI limit, and the
// link must be inside its lifetime and idle window. A link that fails one is
// deleted and answered with *ChatSessionEnded.
func (o *OAuth) AuthenticateChat(ctx context.Context, workspaceID, userID string) (AgentCaller, error) {
	session, err := o.store.ChatSession(ctx, workspaceID, userID)
	if errors.Is(err, store.ErrAgentSessionUnknown) {
		return AgentCaller{}, ErrChatNotLinked
	}
	if err != nil {
		return AgentCaller{}, fmt.Errorf("read the chat link: %w", err)
	}

	now := o.now()
	if !o.alive(session, now) {
		return AgentCaller{}, o.endChat(ctx, session, ChatEndExpired)
	}
	caller, ended, err := o.sessionCaller(ctx, session, now)
	if ended != "" {
		return AgentCaller{}, o.endChat(ctx, session, ended)
	}
	if err != nil {
		return AgentCaller{}, err
	}

	return caller, nil
}

func (o *OAuth) endChat(ctx context.Context, session store.AgentSession, reason ChatEndReason) error {
	if err := o.store.DeleteAgentSession(ctx, session.ID); err != nil {
		return fmt.Errorf("end the chat link: %w", err)
	}
	o.recordChat(ctx, ActionSlackUnlink, session, ActorSystem)

	return &ChatSessionEnded{Reason: reason}
}

// UnlinkChat deletes the link of a chat account. actor is who is named in
// Activity, or empty for the person the link belonged to. A link that is not
// there is not an error.
func (o *OAuth) UnlinkChat(ctx context.Context, workspaceID, userID, actor string) error {
	session, err := o.store.ChatSession(ctx, workspaceID, userID)
	if errors.Is(err, store.ErrAgentSessionUnknown) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the chat link: %w", err)
	}

	if err := o.store.DeleteAgentSession(ctx, session.ID); err != nil {
		return fmt.Errorf("unlink the chat account: %w", err)
	}
	if actor == "" {
		ctx = asSessionUser(ctx, session)
	}
	o.recordChat(ctx, ActionSlackUnlink, session, actor)

	return nil
}

// asSessionUser acts as the person a session belongs to, so Activity names
// them for what they did through the chat.
func asSessionUser(ctx context.Context, session store.AgentSession) context.Context {
	return auth.WithIdentity(ctx, auth.Identity{
		Subject: fmt.Sprintf("user:%d", session.UserID),
		Scope: auth.Scope{
			UserID: session.UserID, OrganizationID: session.OrganizationID, Team: auth.Team{ID: session.TeamID},
		},
	})
}

// recordChat writes a link or an unlink to Activity, naming the chat user. An
// empty actor is whoever ctx acts as.
func (o *OAuth) recordChat(ctx context.Context, action string, session store.AgentSession, actor string) {
	if o.recorder == nil {
		return
	}

	o.recorder.Record(ctx, ActivityEvent{
		Actor: actor, Action: action, Outcome: OutcomeSucceeded,
		Target: clampActivityText(Sanitize(session.ChatUserName)),
		Detail: clampActivityText(Sanitize("Slack workspace " + session.ChatWorkspaceName + ".")),
	})
}

// ChatLinkURL is the address a person opens to link a chat account. It signs
// them in first, then shows the consent page.
func (o *OAuth) ChatLinkURL(token string) string {
	return o.issuer + chatLinkPath + url.QueryEscape(token)
}
