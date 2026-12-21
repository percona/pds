package service_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/auth"
	slackclient "github.com/percona/pds/adapter/internal/client/slack"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

const (
	slackSession = "session-cookie-value"
	slackBotTok  = "xoxb-the-bot-token"
	slackRefresh = "xoxe-the-refresh-token"
)

// fakeWorkspaces keeps what the store keeps, with the store's refusals.
type fakeWorkspaces struct {
	mu sync.Mutex
	// releaseGate, when set, holds ReleaseWorkspace until it is closed.
	releaseGate chan struct{}
	workspaces  map[string]uint
	mappings    map[uint]store.ChannelMapping
	states      map[string]store.SlackInstallState
}

func newFakeWorkspaces() *fakeWorkspaces {
	return &fakeWorkspaces{workspaces: map[string]uint{}, states: map[string]store.SlackInstallState{}}
}

func (f *fakeWorkspaces) ClaimWorkspace(_ context.Context, workspace string, org uint) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if held, ok := f.workspaces[workspace]; ok {
		if held != org {
			return store.ErrSlackWorkspaceTaken
		}

		return nil
	}
	for _, held := range f.workspaces {
		if held == org {
			return store.ErrSlackOrganizationConnected
		}
	}
	f.workspaces[workspace] = org

	return nil
}

func (f *fakeWorkspaces) WorkspaceOrganization(_ context.Context, workspace string) (uint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if org, ok := f.workspaces[workspace]; ok {
		return org, nil
	}

	return 0, store.ErrSlackWorkspaceUnknown
}

func (f *fakeWorkspaces) OrganizationWorkspace(_ context.Context, org uint) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for workspace, held := range f.workspaces {
		if held == org {
			return workspace, nil
		}
	}

	return "", store.ErrSlackWorkspaceUnknown
}

func (f *fakeWorkspaces) ReleaseWorkspace(_ context.Context, org uint) error {
	if f.releaseGate != nil {
		<-f.releaseGate
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	for workspace, held := range f.workspaces {
		if held == org {
			delete(f.workspaces, workspace)
		}
	}

	return nil
}

func (f *fakeWorkspaces) SaveInstallState(_ context.Context, state store.SlackInstallState) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.states[state.Hash] = state

	return nil
}

func (f *fakeWorkspaces) SpendInstallState(_ context.Context, hash string, now time.Time) (store.SlackInstallState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	state, ok := f.states[hash]
	delete(f.states, hash)
	if !ok || !state.ExpiresAt.After(now) {
		return store.SlackInstallState{}, store.ErrSlackStateUnknown
	}

	return state, nil
}

type fakeSlackAPI struct {
	mu         sync.Mutex
	install    slackclient.Install
	rotation   slackclient.Rotation
	refreshErr error
	// onRefused runs when a refresh is refused, the way another replica rotating
	// the same token meanwhile would show.
	onRefused  func()
	refreshed  []string
	exchange   error
	revokeErr  error
	revoked    []string
	exchanged  []string
	redirected []string
	// channels is what Slack says the bot is in.
	channels      []slackclient.Channel
	channelsErr   error
	channelTokens []string
}

func (f *fakeSlackAPI) Exchange(_ context.Context, _, _, code, redirect string) (slackclient.Install, error) {
	f.exchanged = append(f.exchanged, code)
	f.redirected = append(f.redirected, redirect)
	if f.exchange != nil {
		return slackclient.Install{}, f.exchange
	}

	return f.install, nil
}

func (f *fakeSlackAPI) Refresh(_ context.Context, _, _, refreshToken string) (slackclient.Rotation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.refreshed = append(f.refreshed, refreshToken)
	if f.refreshErr != nil {
		if f.onRefused != nil {
			f.onRefused()
		}

		return slackclient.Rotation{}, f.refreshErr
	}

	return f.rotation, nil
}

func (f *fakeSlackAPI) refreshCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.refreshed...)
}

func (f *fakeSlackAPI) Revoke(_ context.Context, token string) error {
	f.revoked = append(f.revoked, token)

	return f.revokeErr
}

type slackWorld struct {
	svc        *service.SlackConnection
	workspaces *fakeWorkspaces
	secrets    *fakeStore
	api        *fakeSlackAPI
	events     *recordingSpy
	sessions   *fakeChatSessions
	teams      fakeTeams
	now        time.Time
}

// fakeChatSessions remembers whose Slack sessions were deleted.
type fakeChatSessions struct {
	mu      sync.Mutex
	deleted []uint
}

func (f *fakeChatSessions) DeleteChatSessions(_ context.Context, organization uint) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.deleted = append(f.deleted, organization)

	return nil
}

func newSlackWorld(t *testing.T, mutate ...func(*service.SlackOptions)) *slackWorld {
	t.Helper()

	w := &slackWorld{
		workspaces: newFakeWorkspaces(),
		secrets:    &fakeStore{},
		events:     &recordingSpy{},
		sessions:   &fakeChatSessions{},
		now:        time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC),
		api: &fakeSlackAPI{install: slackclient.Install{
			BotToken: slackBotTok, RefreshToken: slackRefresh, ExpiresIn: 43200,
			BotUserID: "U0BOT", AppID: "A0APP", WorkspaceID: "T0ACME", WorkspaceName: "Acme",
		}},
	}
	opts := service.SlackOptions{
		ClientID: "111.222", ClientSecret: "client-secret", PublicURL: "https://pds.example/",
		Now: func() time.Time { return w.now },
	}
	for _, m := range mutate {
		m(&opts)
	}
	w.svc = service.NewSlackConnection(w.secrets, w.workspaces, w.api, opts,
		service.WithSlackRecorder(w.events), service.WithSlackSessions(w.sessions))

	return w
}

func slackAdmin(org uint, user uint) context.Context {
	return auth.WithIdentity(context.Background(), auth.Identity{
		Subject: "ada",
		Scope:   auth.Scope{UserID: user, UserName: "Ada", OrganizationID: org, Role: auth.RoleAdmin, Team: auth.Team{ID: org * 10}},
	})
}

func slackMember(org uint, user uint) context.Context {
	return auth.WithIdentity(context.Background(), auth.Identity{
		Subject: "bob",
		Scope:   auth.Scope{UserID: user, UserName: "Bob", OrganizationID: org, Role: auth.RoleUser, Team: auth.Team{ID: org * 10}},
	})
}

func stateOf(t *testing.T, authorize string) string {
	t.Helper()

	parsed, err := url.Parse(authorize)
	require.NoError(t, err)

	return parsed.Query().Get("state")
}

func install(t *testing.T, w *slackWorld, ctx context.Context) error {
	t.Helper()

	authorize, err := w.svc.StartInstall(ctx, slackSession)
	require.NoError(t, err)

	return w.svc.CompleteInstall(ctx, slackSession, stateOf(t, authorize), "the-code")
}

func TestTheInstallLinkAsksForTheScopesTheAppNeeds(t *testing.T) {
	w := newSlackWorld(t)

	authorize, err := w.svc.StartInstall(slackAdmin(1, 7), slackSession)
	require.NoError(t, err)

	parsed, err := url.Parse(authorize)
	require.NoError(t, err)
	assert.Equal(t, "slack.com", parsed.Host)
	assert.Equal(t, "/oauth/v2/authorize", parsed.Path)
	query := parsed.Query()
	assert.Equal(t, "111.222", query.Get("client_id"))
	assert.Equal(t, "https://pds.example/api/slack/oauth/callback", query.Get("redirect_uri"))
	scopes := strings.Split(query.Get("scope"), ",")
	assert.Subset(t, scopes, []string{"chat:write", "im:history", "users:read.email"})
	assert.NotContains(t, scopes, "chat:write.public")
	assert.NotEmpty(t, query.Get("state"))
	assert.NotContains(t, authorize, "client-secret")
}

func TestOnlyAnAdminStartsAnInstall(t *testing.T) {
	w := newSlackWorld(t)

	_, err := w.svc.StartInstall(slackMember(1, 8), slackSession)

	require.ErrorIs(t, err, service.ErrSlackForbidden)
}

func TestWithoutASlackAppThereIsNothingToInstall(t *testing.T) {
	w := newSlackWorld(t, func(o *service.SlackOptions) { o.ClientSecret = "" })

	_, err := w.svc.StartInstall(slackAdmin(1, 7), slackSession)

	require.ErrorIs(t, err, service.ErrSlackUnavailable)
	status, err := w.svc.Status(slackAdmin(1, 7))
	require.NoError(t, err)
	assert.False(t, status.Available)
	assert.Equal(t, service.SlackNotConfigured, status.Reason)
}

func TestACompletedInstallSavesTheConnectionAndTheLookup(t *testing.T) {
	w := newSlackWorld(t)
	ctx := slackAdmin(1, 7)

	require.NoError(t, install(t, w, ctx))

	assert.Equal(t, []string{"the-code"}, w.api.exchanged)
	assert.Equal(t, []string{"https://pds.example/api/slack/oauth/callback"}, w.api.redirected)
	workspace, err := w.workspaces.OrganizationWorkspace(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, "T0ACME", workspace)

	saved := w.secrets.secrets["pds/pds-slack"]
	assert.Equal(t, slackBotTok, saved["bot_token"])
	assert.Equal(t, slackRefresh, saved["refresh_token"])
	assert.Equal(t, "U0BOT", saved["bot_user_id"])
	assert.Equal(t, "Ada", saved["installed_by"])
	assert.Equal(t, w.now.Format(time.RFC3339), saved["installed_at"])
	assert.Equal(t, w.now.Add(43200*time.Second).Format(time.RFC3339), saved["expires_at"])

	status, err := w.svc.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, service.SlackStatus{
		Available: true, Connected: true, WorkspaceName: "Acme", InstalledBy: "Ada", InstalledAt: w.now,
	}, status)
}

func TestAnInstallRecordsOneActivityEntryWithoutSecrets(t *testing.T) {
	w := newSlackWorld(t)

	require.NoError(t, install(t, w, slackAdmin(1, 7)))

	event := w.events.only(t)
	assert.Equal(t, service.ActionSlackConnect, event.Action)
	assert.Equal(t, service.OutcomeSucceeded, event.Outcome)
	for _, field := range []string{event.Target, event.Detail, event.Error, event.ResourceName} {
		assert.NotContains(t, field, slackBotTok)
		assert.NotContains(t, field, slackRefresh)
	}
}

func TestAnInstallStateWorksOnce(t *testing.T) {
	w := newSlackWorld(t)
	ctx := slackAdmin(1, 7)
	authorize, err := w.svc.StartInstall(ctx, slackSession)
	require.NoError(t, err)
	state := stateOf(t, authorize)

	require.NoError(t, w.svc.CompleteInstall(ctx, slackSession, state, "code-1"))

	err = w.svc.CompleteInstall(ctx, slackSession, state, "code-2")
	require.ErrorIs(t, err, service.ErrSlackNotSaved)
	assert.Equal(t, []string{"code-1"}, w.api.exchanged, "a spent state never reaches Slack")
}

func TestAnInstallStateExpiresAfterTenMinutes(t *testing.T) {
	w := newSlackWorld(t)
	ctx := slackAdmin(1, 7)
	authorize, err := w.svc.StartInstall(ctx, slackSession)
	require.NoError(t, err)

	w.now = w.now.Add(10*time.Minute + time.Second)
	err = w.svc.CompleteInstall(ctx, slackSession, stateOf(t, authorize), "code")

	require.ErrorIs(t, err, service.ErrSlackNotSaved)
	assert.Empty(t, w.api.exchanged)
	assert.Empty(t, w.secrets.secrets)
}

func TestAnInstallStateStillWorksJustInsideTenMinutes(t *testing.T) {
	w := newSlackWorld(t)
	ctx := slackAdmin(1, 7)
	authorize, err := w.svc.StartInstall(ctx, slackSession)
	require.NoError(t, err)

	w.now = w.now.Add(10*time.Minute - time.Second)

	require.NoError(t, w.svc.CompleteInstall(ctx, slackSession, stateOf(t, authorize), "code"))
}

func TestAnInstallStateIsBoundToTheSessionTheUserAndTheOrganization(t *testing.T) {
	tests := []struct {
		name    string
		session string
		ctx     context.Context
	}{
		{"another session", "another-cookie", slackAdmin(1, 7)},
		{"another admin", slackSession, slackAdmin(1, 9)},
		{"another organization", slackSession, slackAdmin(2, 7)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := newSlackWorld(t)
			authorize, err := w.svc.StartInstall(slackAdmin(1, 7), slackSession)
			require.NoError(t, err)

			err = w.svc.CompleteInstall(tc.ctx, tc.session, stateOf(t, authorize), "code")

			require.ErrorIs(t, err, service.ErrSlackNotSaved)
			assert.Empty(t, w.api.exchanged)
			assert.Empty(t, w.secrets.secrets)
			assert.Empty(t, w.workspaces.workspaces)
		})
	}
}

func TestTheCallbackRechecksThatTheSameAdminIsStillAnAdmin(t *testing.T) {
	w := newSlackWorld(t)
	authorize, err := w.svc.StartInstall(slackAdmin(1, 7), slackSession)
	require.NoError(t, err)

	err = w.svc.CompleteInstall(slackMember(1, 7), slackSession, stateOf(t, authorize), "code")

	require.ErrorIs(t, err, service.ErrSlackNotSaved)
	assert.Empty(t, w.secrets.secrets)
	assert.Empty(t, w.workspaces.workspaces)
}

func TestTheCallbackWithoutASignedInAdminSavesNothing(t *testing.T) {
	w := newSlackWorld(t)
	authorize, err := w.svc.StartInstall(slackAdmin(1, 7), slackSession)
	require.NoError(t, err)

	err = w.svc.CompleteInstall(context.Background(), slackSession, stateOf(t, authorize), "code")

	require.ErrorIs(t, err, service.ErrSlackNotSaved)
}

func TestAStateNobodyIssuedSavesNothing(t *testing.T) {
	w := newSlackWorld(t)

	err := w.svc.CompleteInstall(slackAdmin(1, 7), slackSession, "forged", "code")

	require.ErrorIs(t, err, service.ErrSlackNotSaved)
	assert.Empty(t, w.api.exchanged)
}

func TestASlackRefusalOfTheCodeSavesNothing(t *testing.T) {
	w := newSlackWorld(t)
	w.api.exchange = errors.New("slack: oauth.v2.access refused: invalid_code")

	err := install(t, w, slackAdmin(1, 7))

	require.ErrorIs(t, err, service.ErrSlackNotSaved)
	assert.Empty(t, w.secrets.secrets)
	assert.Empty(t, w.workspaces.workspaces)
	assert.Empty(t, w.events.all(), "nothing connected, nothing to record")
}

func TestASecondOrganizationCannotInstallIntoAConnectedWorkspace(t *testing.T) {
	w := newSlackWorld(t)
	require.NoError(t, install(t, w, slackAdmin(1, 7)))

	err := install(t, w, slackAdmin(2, 20))

	require.ErrorIs(t, err, service.ErrSlackWorkspaceTaken)
	assert.Equal(t, uint(1), w.workspaces.workspaces["T0ACME"])
	assert.Len(t, w.secrets.secrets, 1, "the second organization saved nothing")
}

func TestAnOrganizationWithAWorkspaceCannotInstallIntoAnother(t *testing.T) {
	w := newSlackWorld(t)
	require.NoError(t, install(t, w, slackAdmin(1, 7)))
	w.api.install.WorkspaceID = "T0OTHER"

	err := install(t, w, slackAdmin(1, 7))

	require.ErrorIs(t, err, service.ErrSlackAlreadyConnected)
	assert.Equal(t, "T0ACME", func() string { s, _ := w.workspaces.OrganizationWorkspace(context.Background(), 1); return s }())
}

func TestAFailedSaveReleasesTheLookupItJustTook(t *testing.T) {
	w := newSlackWorld(t)
	w.secrets.putErr = errors.New("database is down")

	err := install(t, w, slackAdmin(1, 7))

	require.Error(t, err)
	assert.Empty(t, w.workspaces.workspaces)
	assert.NotContains(t, err.Error(), slackBotTok)
}

func TestDisconnectRevokesDeletesAndRecordsOnce(t *testing.T) {
	w := newSlackWorld(t)
	ctx := slackAdmin(1, 7)
	require.NoError(t, install(t, w, ctx))

	require.NoError(t, w.svc.Disconnect(ctx))

	assert.Equal(t, []string{slackBotTok}, w.api.revoked)
	assert.Empty(t, w.secrets.secrets)
	assert.Empty(t, w.workspaces.workspaces)
	events := w.events.all()
	require.Len(t, events, 2, "the connect and the disconnect")
	assert.Equal(t, service.ActionSlackDisconnect, events[1].Action)
	assert.Equal(t, service.OutcomeSucceeded, events[1].Outcome)

	status, err := w.svc.Status(ctx)
	require.NoError(t, err)
	assert.False(t, status.Connected)
}

func TestDisconnectKeepsTheConnectionWhenSlackWillNotRevoke(t *testing.T) {
	w := newSlackWorld(t)
	ctx := slackAdmin(1, 7)
	require.NoError(t, install(t, w, ctx))
	w.api.revokeErr = errors.New("slack: auth.revoke refused: ratelimited")

	err := w.svc.Disconnect(ctx)

	require.ErrorIs(t, err, service.ErrSlackRevoke)
	assert.NotEmpty(t, w.secrets.secrets)
	assert.NotEmpty(t, w.workspaces.workspaces)
	assert.Len(t, w.events.all(), 1, "only the connect, the disconnect did not happen")
}

func TestOnlyAnAdminDisconnects(t *testing.T) {
	w := newSlackWorld(t)
	require.NoError(t, install(t, w, slackAdmin(1, 7)))

	err := w.svc.Disconnect(slackMember(1, 8))

	require.ErrorIs(t, err, service.ErrSlackForbidden)
	assert.Empty(t, w.api.revoked)
}

func TestDisconnectingNothingSaysSo(t *testing.T) {
	w := newSlackWorld(t)

	err := w.svc.Disconnect(slackAdmin(1, 7))

	require.ErrorIs(t, err, service.ErrSlackNotConnected)
}

func TestAnotherOrganizationNeverSeesTheConnection(t *testing.T) {
	w := newSlackWorld(t)
	require.NoError(t, install(t, w, slackAdmin(1, 7)))

	status, err := w.svc.Status(slackAdmin(2, 20))

	require.NoError(t, err)
	assert.False(t, status.Connected)
}

func TestAMemberSeesWhetherSlackIsConnected(t *testing.T) {
	w := newSlackWorld(t)
	require.NoError(t, install(t, w, slackAdmin(1, 7)))

	status, err := w.svc.Status(slackMember(1, 8))

	require.NoError(t, err)
	assert.True(t, status.Connected)
	assert.Equal(t, "Acme", status.WorkspaceName)
}

func TestDisconnectingRevokesEverySlackSessionOfTheOrganization(t *testing.T) {
	w := newSlackWorld(t)
	ctx := slackAdmin(1, 7)
	require.NoError(t, install(t, w, ctx))

	require.NoError(t, w.svc.Disconnect(ctx))

	assert.Equal(t, []uint{1}, w.sessions.deleted)
}
