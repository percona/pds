package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/percona/pds/adapter/internal/auth"
	slackclient "github.com/percona/pds/adapter/internal/client/slack"
	"github.com/percona/pds/adapter/internal/store"
)

// Slack connection errors the HTTP layer maps onto the API error contract.
var (
	// ErrSlackUnavailable means this deployment has no Slack app to install.
	ErrSlackUnavailable = errors.New("slack is not available on this control plane")
	// ErrSlackForbidden means the caller is not an Organization admin.
	ErrSlackForbidden = errors.New("only an organization admin can change the Slack connection")
	// ErrSlackNotSaved means the install did not finish and nothing was saved.
	// It covers every way the callback can be refused, so a refusal says
	// nothing about which check failed.
	ErrSlackNotSaved = errors.New("the Slack connection was not saved")
	// ErrSlackWorkspaceTaken means another Organization holds the workspace.
	ErrSlackWorkspaceTaken = errors.New("that Slack workspace is connected to another organization")
	// ErrSlackAlreadyConnected means the Organization holds a different workspace.
	ErrSlackAlreadyConnected = errors.New("the organization is already connected to a Slack workspace")
	// ErrSlackNotConnected means there is no connection to remove.
	ErrSlackNotConnected = errors.New("the organization has no Slack connection")
	// ErrSlackRevoke means Slack would not revoke the token, so the connection
	// was kept.
	ErrSlackRevoke = errors.New("slack did not revoke the token")
	// ErrSlackBroken means Slack rejected the connection's refresh token. No
	// token is available until an admin reconnects the workspace.
	ErrSlackBroken = errors.New("slack stopped accepting the connection")
)

// SlackUnavailableReason says why Add to Slack is not offered.
type SlackUnavailableReason string

const (
	// SlackNotConfigured means the deployment has no Slack app.
	SlackNotConfigured SlackUnavailableReason = "not_configured"
	// SlackTurnedOff means the deployment has the app and the flag is off.
	SlackTurnedOff SlackUnavailableReason = "off"
)

const (
	// slackStateTTL is how long an Add to Slack attempt can be finished in.
	slackStateTTL = 10 * time.Minute
	// slackAuthorizeURL is where the install starts.
	slackAuthorizeURL = "https://slack.com/oauth/v2/authorize"
	// SlackCallbackPath is where Slack returns the admin, under the one prefix
	// the app manifest points events and interactions at too.
	SlackCallbackPath = "/api/slack/oauth/callback"
)

// slackScopes are the bot scopes the app asks for. chat:write.public is left
// out on purpose: the app has to be invited to a channel before it can post.
// channels:read and groups:read let the console list the channels it was
// invited to. users:read and users:read.email tell who a person is, so an
// account can be linked to a PDS User.
var slackScopes = []string{
	"chat:write", "assistant:write", "im:history", "users:read", "users:read.email", "channels:read", "groups:read",
}

// SlackScopes returns the bot scopes an install asks for.
func SlackScopes() []string { return slices.Clone(slackScopes) }

// The fields of the sealed Slack connection.
const (
	slackFieldBotToken      = "bot_token"
	slackFieldRefreshToken  = "refresh_token"
	slackFieldExpiresAt     = "expires_at"
	slackFieldBotUserID     = "bot_user_id"
	slackFieldAppID         = "app_id"
	slackFieldWorkspaceID   = "workspace_id"
	slackFieldWorkspaceName = "workspace_name"
	slackFieldInstalledBy   = "installed_by"
	slackFieldInstalledAt   = "installed_at"
	// slackFieldBrokenAt is set when Slack refuses the refresh token and cleared
	// when the workspace is connected again.
	slackFieldBrokenAt = "broken_at"
)

// ConnectionSlack is the Slack connection's kind in the activity log.
const ConnectionSlack ConnectionKind = "slack"

// SlackWorkspaceStore is the lookup and the install states.
type SlackWorkspaceStore interface {
	ClaimWorkspace(ctx context.Context, workspaceID string, organization uint) error
	OrganizationWorkspace(ctx context.Context, organization uint) (string, error)
	ReleaseWorkspace(ctx context.Context, organization uint) error
	WorkspaceOrganization(ctx context.Context, workspaceID string) (uint, error)
	SaveInstallState(ctx context.Context, state store.SlackInstallState) error
	SpendInstallState(ctx context.Context, hash string, now time.Time) (store.SlackInstallState, error)
	SaveMapping(ctx context.Context, mapping store.ChannelMapping) (store.ChannelMapping, error)
	Mappings(ctx context.Context, organization uint) ([]store.ChannelMapping, error)
	DeleteMapping(ctx context.Context, organization, team uint) (store.ChannelMapping, error)
}

// SlackAPI is what the connection needs from Slack.
type SlackAPI interface {
	Exchange(ctx context.Context, clientID, clientSecret, code, redirectURI string) (slackclient.Install, error)
	Refresh(ctx context.Context, clientID, clientSecret, refreshToken string) (slackclient.Rotation, error)
	Revoke(ctx context.Context, token string) error
	Channels(ctx context.Context, token string) ([]slackclient.Channel, error)
}

// SlackTeams names an Organization's Teams, oldest first. A request that comes
// from Slack has no session, so it acts in the Organization's first Team to
// reach the connection and the activity log.
type SlackTeams interface {
	Teams(ctx context.Context, organizationID uint) ([]store.Team, error)
}

// SlackOptions configures the connection.
type SlackOptions struct {
	ClientID     string
	ClientSecret string
	// PublicURL is the address Slack sends the admin back to. It is the
	// configured one, never the request's Host.
	PublicURL string
	// Namespace and SecretName name the sealed connection. Empty means pds and
	// pds-slack.
	Namespace  string
	SecretName string
	// Now is the clock. Nil means the real one.
	Now func() time.Time
}

// SlackConnection connects and disconnects an Organization's Slack workspace.
type SlackConnection struct {
	secrets    SecretStore
	workspaces SlackWorkspaceStore
	api        SlackAPI
	opts       SlackOptions
	recorder   ActivityRecorder
	logger     *slog.Logger
	teams      SlackTeams
	sessions   SlackSessions
	// locks holds one mutex per workspace, so a refresh or a cleanup never runs
	// twice at once for the same connection.
	locks sync.Map
}

// SlackOption configures a SlackConnection.
type SlackOption func(*SlackConnection)

// WithSlackRecorder wires the activity log.
func WithSlackRecorder(recorder ActivityRecorder) SlackOption {
	return func(c *SlackConnection) { c.recorder = recorder }
}

// SlackSessions holds the sessions of people who linked their Slack account.
type SlackSessions interface {
	DeleteChatSessions(ctx context.Context, organization uint) error
}

// WithSlackSessions lets a disconnect or an uninstall end every Slack session
// of the Organization.
func WithSlackSessions(sessions SlackSessions) SlackOption {
	return func(c *SlackConnection) { c.sessions = sessions }
}

// WithSlackTeams lets work that starts in Slack act in an Organization.
func WithSlackTeams(teams SlackTeams) SlackOption {
	return func(c *SlackConnection) { c.teams = teams }
}

// WithSlackLogger sets the logger. Nothing logged carries a token or a code.
func WithSlackLogger(logger *slog.Logger) SlackOption {
	return func(c *SlackConnection) { c.logger = logger }
}

// NewSlackConnection returns the Slack connection service. A nil secrets or
// workspaces store is a deployment without a database, where Slack is
// unavailable.
func NewSlackConnection(secrets SecretStore, workspaces SlackWorkspaceStore, api SlackAPI, opts SlackOptions, options ...SlackOption) *SlackConnection {
	if strings.TrimSpace(opts.Namespace) == "" {
		opts.Namespace = "pds"
	}
	if strings.TrimSpace(opts.SecretName) == "" {
		opts.SecretName = "pds-slack"
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	opts.PublicURL = strings.TrimRight(strings.TrimSpace(opts.PublicURL), "/")

	c := &SlackConnection{secrets: secrets, workspaces: workspaces, api: api, opts: opts, logger: slog.Default()}
	for _, option := range options {
		option(c)
	}

	return c
}

// SlackStatus is what the console's Slack connection page reads. It carries
// no secret.
type SlackStatus struct {
	// Available is whether Add to Slack can be offered. Reason says why not.
	Available bool                   `json:"available"`
	Reason    SlackUnavailableReason `json:"reason,omitempty"`
	Connected bool                   `json:"connected"`
	// WorkspaceName, InstalledBy and InstalledAt describe a connection.
	WorkspaceName string    `json:"workspaceName,omitempty"`
	InstalledBy   string    `json:"installedBy,omitempty"`
	InstalledAt   time.Time `json:"installedAt,omitzero"`
	// Broken is true when Slack rejected the connection's refresh token. The
	// workspace stays connected until an admin reconnects or disconnects it.
	Broken bool `json:"broken,omitempty"`
}

// configured reports whether there is a Slack app and somewhere to keep what
// an install returns.
func (c *SlackConnection) configured() bool {
	return c != nil && c.secrets != nil && c.workspaces != nil && c.api != nil &&
		c.opts.ClientID != "" && c.opts.ClientSecret != "" && c.opts.PublicURL != ""
}

func (c *SlackConnection) redirectURI() string { return c.opts.PublicURL + SlackCallbackPath }

// Status reports whether Slack can be connected and whether it is. Any signed
// in member may read it. The flag is the HTTP layer's: a route behind a turned
// off flag never reaches here.
func (c *SlackConnection) Status(ctx context.Context) (SlackStatus, error) {
	if !c.configured() {
		return SlackStatus{Reason: SlackNotConfigured}, nil
	}

	scope, ok := auth.ScopeFromContext(ctx)
	if !ok {
		return SlackStatus{Available: true}, nil
	}

	out := SlackStatus{Available: true}
	if _, err := c.workspaces.OrganizationWorkspace(ctx, scope.OrganizationID); err != nil {
		if errors.Is(err, store.ErrSlackWorkspaceUnknown) {
			return out, nil
		}

		return SlackStatus{}, fmt.Errorf("read the Slack connection: %w", err)
	}

	values, err := c.secrets.GetSecret(ctx, c.opts.Namespace, c.opts.SecretName)
	if err != nil {
		return SlackStatus{}, fmt.Errorf("read the Slack connection: %w", err)
	}

	out.Connected = true
	out.WorkspaceName = values[slackFieldWorkspaceName]
	out.InstalledBy = values[slackFieldInstalledBy]
	out.InstalledAt, _ = time.Parse(time.RFC3339, values[slackFieldInstalledAt])
	out.Broken = values[slackFieldBrokenAt] != ""

	return out, nil
}

// StartInstall begins Add to Slack for an admin and returns where to send the
// browser. The attempt is bound to the session cookie, the User and the
// Organization, and is good for ten minutes and one use.
func (c *SlackConnection) StartInstall(ctx context.Context, session string) (string, error) {
	if !c.configured() {
		return "", ErrSlackUnavailable
	}
	scope, ok := auth.ScopeFromContext(ctx)
	if !ok || !scope.Admin() {
		return "", ErrSlackForbidden
	}

	state, hash, err := auth.NewToken()
	if err != nil {
		return "", fmt.Errorf("make the Slack install state: %w", err)
	}
	err = c.workspaces.SaveInstallState(ctx, store.SlackInstallState{
		Hash: hash, SessionHash: auth.HashToken(session), UserID: scope.UserID,
		OrganizationID: scope.OrganizationID, ExpiresAt: c.opts.Now().Add(slackStateTTL),
	})
	if err != nil {
		return "", err
	}

	query := url.Values{
		"client_id":    {c.opts.ClientID},
		"scope":        {strings.Join(slackScopes, ",")},
		"redirect_uri": {c.redirectURI()},
		"state":        {state},
	}

	return slackAuthorizeURL + "?" + query.Encode(), nil
}

// CompleteInstall finishes Add to Slack. It saves nothing unless the same
// admin that started the attempt is signed in from the same session and is
// still an admin. Every refusal before Slack's answer is ErrSlackNotSaved.
func (c *SlackConnection) CompleteInstall(ctx context.Context, session, state, code string) error {
	if !c.configured() {
		return ErrSlackUnavailable
	}
	scope, ok := auth.ScopeFromContext(ctx)
	if !ok || !scope.Admin() || state == "" || code == "" {
		return ErrSlackNotSaved
	}

	attempt, err := c.workspaces.SpendInstallState(ctx, auth.HashToken(state), c.opts.Now())
	if err != nil {
		if errors.Is(err, store.ErrSlackStateUnknown) {
			return ErrSlackNotSaved
		}

		return err
	}
	if attempt.SessionHash != auth.HashToken(session) || attempt.UserID != scope.UserID || attempt.OrganizationID != scope.OrganizationID {
		return ErrSlackNotSaved
	}

	install, err := c.api.Exchange(ctx, c.opts.ClientID, c.opts.ClientSecret, code, c.redirectURI())
	if err != nil {
		c.logger.WarnContext(ctx, "slack install was refused by Slack", "err", err)

		return ErrSlackNotSaved
	}

	held, err := c.workspaces.OrganizationWorkspace(ctx, scope.OrganizationID)
	fresh := errors.Is(err, store.ErrSlackWorkspaceUnknown)
	if err != nil && !fresh {
		return fmt.Errorf("read the Slack connection: %w", err)
	}
	if !fresh && held != install.WorkspaceID {
		return ErrSlackAlreadyConnected
	}

	if err := c.workspaces.ClaimWorkspace(ctx, install.WorkspaceID, scope.OrganizationID); err != nil {
		switch {
		case errors.Is(err, store.ErrSlackWorkspaceTaken):
			return ErrSlackWorkspaceTaken
		case errors.Is(err, store.ErrSlackOrganizationConnected):
			return ErrSlackAlreadyConnected
		}

		return err
	}

	now := c.opts.Now().UTC()
	values := map[string]string{
		slackFieldBotToken:      install.BotToken,
		slackFieldRefreshToken:  install.RefreshToken,
		slackFieldExpiresAt:     now.Add(time.Duration(install.ExpiresIn) * time.Second).Format(time.RFC3339),
		slackFieldBotUserID:     install.BotUserID,
		slackFieldAppID:         install.AppID,
		slackFieldWorkspaceID:   install.WorkspaceID,
		slackFieldWorkspaceName: install.WorkspaceName,
		slackFieldInstalledBy:   scope.UserName,
		slackFieldInstalledAt:   now.Format(time.RFC3339),
		slackFieldBrokenAt:      "",
	}
	if err := c.secrets.PutSecret(ctx, c.opts.Namespace, c.opts.SecretName, values); err != nil {
		if fresh {
			// Nothing was stored, so the lookup must not route a workspace to
			// an Organization with no token.
			if releaseErr := c.workspaces.ReleaseWorkspace(ctx, scope.OrganizationID); releaseErr != nil {
				c.logger.ErrorContext(ctx, "slack lookup could not be released after a failed save", "err", releaseErr)
			}
		}

		return fmt.Errorf("store the Slack connection: %w", err)
	}

	c.record(ctx, "", ActionSlackConnect, OutcomeSucceeded, install.WorkspaceName)

	return nil
}

// Disconnect revokes the token with Slack, then deletes the connection and its
// lookup entry. A token Slack will not revoke leaves the connection as it was,
// so the admin can try again.
func (c *SlackConnection) Disconnect(ctx context.Context) error {
	if !c.configured() {
		return ErrSlackUnavailable
	}
	scope, ok := auth.ScopeFromContext(ctx)
	if !ok || !scope.Admin() {
		return ErrSlackForbidden
	}

	workspace, err := c.workspaces.OrganizationWorkspace(ctx, scope.OrganizationID)
	if err != nil {
		if errors.Is(err, store.ErrSlackWorkspaceUnknown) {
			return ErrSlackNotConnected
		}

		return fmt.Errorf("read the Slack connection: %w", err)
	}

	lock := c.workspaceLock(workspace)
	lock.Lock()
	defer lock.Unlock()

	values, err := c.secrets.GetSecret(ctx, c.opts.Namespace, c.opts.SecretName)
	if err != nil {
		return fmt.Errorf("read the Slack connection: %w", err)
	}

	if token := values[slackFieldBotToken]; token != "" {
		if err := c.api.Revoke(ctx, token); err != nil {
			c.logger.WarnContext(ctx, "slack would not revoke the token", "err", err)

			return ErrSlackRevoke
		}
	}

	return c.remove(ctx, scope.OrganizationID, values[slackFieldWorkspaceName], "")
}

// remove is what both ways of ending a connection do once Slack's side is
// settled: delete the sealed connection and its lookup entry, then record it.
// actor is empty for an admin's request and ActorSystem for Slack's own
// notice.
func (c *SlackConnection) remove(ctx context.Context, organization uint, workspaceName, actor string) error {
	if c.sessions != nil {
		if err := c.sessions.DeleteChatSessions(ctx, organization); err != nil {
			return fmt.Errorf("delete the Slack sessions: %w", err)
		}
	}
	if err := c.secrets.DeleteSecret(ctx, c.opts.Namespace, c.opts.SecretName); err != nil {
		return fmt.Errorf("delete the Slack connection: %w", err)
	}
	if err := c.workspaces.ReleaseWorkspace(ctx, organization); err != nil {
		return fmt.Errorf("delete the Slack lookup: %w", err)
	}

	c.record(ctx, actor, ActionSlackDisconnect, OutcomeSucceeded, workspaceName)

	return nil
}

// record writes one activity entry. The workspace name is the whole detail:
// no token, code or secret is ever passed here.
func (c *SlackConnection) record(ctx context.Context, actor, action, outcome, workspace string) {
	if c.recorder == nil {
		return
	}

	c.recorder.Record(ctx, ActivityEvent{
		Actor: actor, Action: action, Target: string(ConnectionSlack), Outcome: outcome, Detail: workspace,
	})
}

// workspaceLock returns the mutex for one workspace.
func (c *SlackConnection) workspaceLock(workspaceID string) *sync.Mutex {
	lock, _ := c.locks.LoadOrStore(workspaceID, &sync.Mutex{})

	return lock.(*sync.Mutex)
}

// inOrganization returns a context that acts in an Organization's oldest Team,
// for work that starts in Slack and so carries no session.
func (c *SlackConnection) inOrganization(ctx context.Context, organization uint) (context.Context, error) {
	if c.teams == nil {
		return ctx, nil
	}

	teams, err := c.teams.Teams(ctx, organization)
	if err != nil {
		return nil, fmt.Errorf("find the organization's team: %w", err)
	}
	if len(teams) == 0 {
		return nil, errors.New("the organization has no team")
	}

	return auth.WithActingTeam(ctx, auth.Team{ID: teams[0].ID, Name: teams[0].Name}), nil
}
