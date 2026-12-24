package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/percona/pds/adapter/internal/api"
	"github.com/percona/pds/adapter/internal/auth"
	slackclient "github.com/percona/pds/adapter/internal/client/slack"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/features"
	"github.com/percona/pds/adapter/internal/log"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

const (
	apiSlackBot     = "xoxb-api-bot-token"
	apiSlackRefresh = "xoxe-api-refresh-token"
)

type apiSlack struct {
	install  slackclient.Install
	revoked  []string
	channels []slackclient.Channel
}

func (a *apiSlack) Channels(_ context.Context, _ string) ([]slackclient.Channel, error) {
	return a.channels, nil
}

func (a *apiSlack) Exchange(_ context.Context, _, _, _, _ string) (slackclient.Install, error) {
	return a.install, nil
}

func (a *apiSlack) Refresh(_ context.Context, _, _, _ string) (slackclient.Rotation, error) {
	return slackclient.Rotation{}, nil
}

func (a *apiSlack) Revoke(_ context.Context, token string) error {
	a.revoked = append(a.revoked, token)

	return nil
}

const apiSlackSigningSecret = "the-api-signing-secret"

type slackFixture struct {
	directoryFixture
	slack   *apiSlack
	events  *fakeInviteEvents
	server  *api.Server
	inbound *service.ChatInbound
	logs    *bytes.Buffer
}

func newSlackFixture(t *testing.T, flags map[string]bool, configure func(*service.SlackOptions)) slackFixture {
	t.Helper()

	f := newDirectoryFixture(t)
	identity := service.NewIdentity(f.db.Identity(), service.WithPasswordCost(bcrypt.MinCost), service.WithSignup(openSignup))
	set, err := features.New(flags)
	require.NoError(t, err)
	t.Cleanup(func() { _ = set.Close(context.Background()) })

	cipher, err := store.NewCipher(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32))))
	require.NoError(t, err)
	vault := service.NewVault(func(ctx context.Context) service.ConnectionState {
		team, _ := auth.TeamFromContext(ctx)

		return f.db.Hub(team, cipher)
	})

	remote := &apiSlack{install: slackclient.Install{
		BotToken: apiSlackBot, RefreshToken: apiSlackRefresh, ExpiresIn: 43200,
		BotUserID: "U0BOT", AppID: "A0APP", WorkspaceID: "T0ACME", WorkspaceName: "Acme",
	}, channels: []slackclient.Channel{{ID: "C0ALERTS", Name: "alerts"}, {ID: "G0OPS", Name: "ops", Private: true}}}
	opts := service.SlackOptions{ClientID: "111.222", ClientSecret: "csecret", PublicURL: testConfig().HubPublicURL}
	if configure != nil {
		configure(&opts)
	}
	events := &fakeInviteEvents{}
	directory := service.NewDirectory(f.db.Identity(), events)
	svc := service.NewSlackConnection(vault, f.db.Slack(), remote, opts,
		service.WithSlackRecorder(events), service.WithSlackTeams(directory))
	logs := &bytes.Buffer{}
	inbound := service.NewChatInbound(service.NewSlackPlatform(apiSlackSigningSecret), svc,
		service.WithInboundLogger(slog.New(slog.NewJSONHandler(logs, nil))))

	srv := api.NewServer(api.Deps{
		Config:       testConfig(),
		Logger:       log.New(io.Discard, log.FormatJSON, slog.LevelDebug),
		Auth:         api.NewSessionAuthenticator(identity, ""),
		Identity:     identity,
		Directory:    directory,
		Databases:    service.NewDatabase(engine.NewRegistry()),
		Features:     set,
		Slack:        svc,
		SlackInbound: inbound,
	})

	return slackFixture{directoryFixture: f, slack: remote, events: events, server: srv, inbound: inbound, logs: logs}
}

func (f slackFixture) request(t *testing.T, session *http.Cookie, method, target string) *httptest.ResponseRecorder {
	t.Helper()

	req := withCookie(httptest.NewRequest(method, target, nil), session)
	rec := httptest.NewRecorder()
	f.server.ServeHTTP(rec, req)

	return rec
}

// install runs Add to Slack through the install route and the callback.
func (f slackFixture) install(t *testing.T, session *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()

	start := f.request(t, session, http.MethodPost, "/api/slack/install")
	require.Equal(t, http.StatusOK, start.Code, "body: %s", start.Body.String())
	authorize, err := url.Parse(decodeBody(t, start)["url"].(string))
	require.NoError(t, err)

	return f.request(t, session, http.MethodGet, "/api/slack/oauth/callback?code=the-code&state="+url.QueryEscape(authorize.Query().Get("state")))
}

var slackOn = map[string]bool{features.Slack: true}

func TestAnAdminSeesWhetherSlackIsConnected(t *testing.T) {
	f := newSlackFixture(t, slackOn, nil)

	rec := f.request(t, f.admin, http.MethodGet, "/api/slack/connection")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, map[string]any{"available": true, "connected": false}, decodeBody(t, rec))
}

func TestSlackIsUnavailableWithTheFlagOff(t *testing.T) {
	f := newSlackFixture(t, nil, nil)

	rec := f.request(t, f.admin, http.MethodGet, "/api/slack/connection")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, map[string]any{"available": false, "reason": "off", "connected": false}, decodeBody(t, rec))
	assert.Equal(t, http.StatusNotImplemented, f.request(t, f.admin, http.MethodPost, "/api/slack/install").Code)
}

func TestSlackIsUnavailableWithoutASlackApp(t *testing.T) {
	f := newSlackFixture(t, slackOn, func(o *service.SlackOptions) { o.ClientID = "" })

	rec := f.request(t, f.admin, http.MethodGet, "/api/slack/connection")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, map[string]any{"available": false, "reason": "not_configured", "connected": false}, decodeBody(t, rec))
	assert.Equal(t, http.StatusNotImplemented, f.request(t, f.admin, http.MethodPost, "/api/slack/install").Code)
}

func TestAUserCannotChangeTheSlackConnection(t *testing.T) {
	f := newSlackFixture(t, slackOn, nil)
	f.addUser(t, "auth0|bob", "user")
	bob := f.signInAs(t, "auth0|bob")

	assert.Equal(t, http.StatusForbidden, f.request(t, bob, http.MethodPost, "/api/slack/install").Code)
	assert.Equal(t, http.StatusForbidden, f.request(t, bob, http.MethodDelete, "/api/slack/connection").Code)
}

func TestAdminInstallsAndDisconnectsSlack(t *testing.T) {
	f := newSlackFixture(t, slackOn, nil)

	done := f.install(t, f.admin)

	require.Equal(t, http.StatusFound, done.Code, "body: %s", done.Body.String())
	assert.Equal(t, "/app/connectors?tab=slack&slack=connected", done.Header().Get("Location"))
	status := f.request(t, f.admin, http.MethodGet, "/api/slack/connection")
	body := decodeBody(t, status)
	assert.Equal(t, true, body["connected"])
	assert.Equal(t, "Acme", body["workspaceName"])
	assert.NotContains(t, status.Body.String(), apiSlackBot)
	assert.NotContains(t, status.Body.String(), apiSlackRefresh)

	gone := f.request(t, f.admin, http.MethodDelete, "/api/slack/connection")
	require.Equal(t, http.StatusNoContent, gone.Code, "body: %s", gone.Body.String())
	assert.Equal(t, []string{apiSlackBot}, f.slack.revoked)
	assert.Equal(t, false, decodeBody(t, f.request(t, f.admin, http.MethodGet, "/api/slack/connection"))["connected"])

	again := f.request(t, f.admin, http.MethodDelete, "/api/slack/connection")
	assert.Equal(t, http.StatusNotFound, again.Code)
}

func TestTheCallbackRefusesAStateNobodyIssued(t *testing.T) {
	f := newSlackFixture(t, slackOn, nil)

	rec := f.request(t, f.admin, http.MethodGet, "/api/slack/oauth/callback?code=c&state=forged")

	require.Equal(t, http.StatusFound, rec.Code)
	assert.Equal(t, "/app/connectors?tab=slack&slack=not_saved", rec.Header().Get("Location"))
	assert.Equal(t, false, decodeBody(t, f.request(t, f.admin, http.MethodGet, "/api/slack/connection"))["connected"])
}

func TestTheCallbackRefusesAnotherSession(t *testing.T) {
	f := newSlackFixture(t, slackOn, nil)
	start := f.request(t, f.admin, http.MethodPost, "/api/slack/install")
	require.Equal(t, http.StatusOK, start.Code)
	authorize, err := url.Parse(decodeBody(t, start)["url"].(string))
	require.NoError(t, err)

	f.addUser(t, "auth0|root", "admin")
	other := f.signInAs(t, "auth0|root")
	rec := f.request(t, other, http.MethodGet, "/api/slack/oauth/callback?code=c&state="+url.QueryEscape(authorize.Query().Get("state")))

	require.Equal(t, http.StatusFound, rec.Code)
	assert.Equal(t, "/app/connectors?tab=slack&slack=not_saved", rec.Header().Get("Location"))
}

func TestTheCallbackWithoutAnErrorFromSlackSavesNothing(t *testing.T) {
	f := newSlackFixture(t, slackOn, nil)

	rec := f.request(t, f.admin, http.MethodGet, "/api/slack/oauth/callback?error=access_denied&state=x")

	require.Equal(t, http.StatusFound, rec.Code)
	assert.Equal(t, "/app/connectors?tab=slack&slack=not_saved", rec.Header().Get("Location"))
}

func TestASecondOrganizationIsToldTheWorkspaceIsTaken(t *testing.T) {
	f := newSlackFixture(t, slackOn, nil)
	require.Equal(t, "/app/connectors?tab=slack&slack=connected", f.install(t, f.admin).Header().Get("Location"))

	// A person nobody invited signs up into an Organization of their own.
	rec := f.install(t, f.signInAs(t, "auth0|other-org"))

	require.Equal(t, http.StatusFound, rec.Code)
	assert.Equal(t, "/app/connectors?tab=slack&slack=taken", rec.Header().Get("Location"))
}

func TestSlackSecretsNeverReachTheActivityLog(t *testing.T) {
	f := newSlackFixture(t, slackOn, nil)
	require.Equal(t, http.StatusFound, f.install(t, f.admin).Code)
	require.Equal(t, http.StatusNoContent, f.request(t, f.admin, http.MethodDelete, "/api/slack/connection").Code)

	var actions []string
	for _, event := range f.events.events {
		actions = append(actions, event.Action)
		for _, field := range []string{event.Target, event.Detail, event.Error, event.ResourceName} {
			assert.NotContains(t, field, apiSlackBot)
			assert.NotContains(t, field, apiSlackRefresh)
		}
	}
	assert.Equal(t, []string{service.ActionSlackConnect, service.ActionSlackDisconnect}, actions)
}

func (f slackFixture) send(t *testing.T, session *http.Cookie, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := withCookie(httptest.NewRequest(method, target, strings.NewReader(body)), session)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.server.ServeHTTP(rec, req)

	return rec
}

// connected is a fixture with the workspace installed and a second Team.
func connectedSlack(t *testing.T) (slackFixture, uint, uint) {
	t.Helper()

	f := newSlackFixture(t, slackOn, nil)
	require.Equal(t, "/app/connectors?tab=slack&slack=connected", f.install(t, f.admin).Header().Get("Location"))
	first, err := f.db.Identity().Team(t.Context(), f.org, "default")
	require.NoError(t, err)
	second, err := f.db.Identity().CreateTeam(t.Context(), f.org, "search", time.Now().UTC())
	require.NoError(t, err)

	return f, first.ID, second.ID
}

func mapBody(channel string, confirm bool, events ...string) string {
	body, _ := json.Marshal(map[string]any{"channelId": channel, "events": events, "confirmShared": confirm})

	return string(body)
}

func TestAnAdminListsTheChannelsTheAppIsIn(t *testing.T) {
	f, _, _ := connectedSlack(t)

	rec := f.request(t, f.admin, http.MethodGet, "/api/slack/channels")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `[{"id":"C0ALERTS","name":"alerts"},{"id":"G0OPS","name":"ops","private":true}]`, rec.Body.String())
}

func TestAMemberCannotReadOrChangeMappings(t *testing.T) {
	f, team, _ := connectedSlack(t)
	f.addUser(t, "auth0|bob", "user")
	bob := f.signInAs(t, "auth0|bob")
	target := "/api/slack/mappings/" + strconv.Itoa(int(team))

	assert.Equal(t, http.StatusForbidden, f.request(t, bob, http.MethodGet, "/api/slack/channels").Code)
	assert.Equal(t, http.StatusForbidden, f.request(t, bob, http.MethodGet, "/api/slack/mappings").Code)
	assert.Equal(t, http.StatusForbidden, f.send(t, bob, http.MethodPut, target, mapBody("C0ALERTS", false, "alert_critical")).Code)
	assert.Equal(t, http.StatusForbidden, f.request(t, bob, http.MethodDelete, target).Code)
}

func TestFailedRestoresAreRefusedWithASentence(t *testing.T) {
	f, team, _ := connectedSlack(t)
	target := "/api/slack/mappings/" + strconv.Itoa(int(team))

	rec := f.send(t, f.admin, http.MethodPut, target, mapBody("G0OPS", false, "alert_critical", "restore_failed"))

	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "Failed restores cannot be sent to a channel yet.")
}

func TestAnAdminMapsATeamAndSeesIt(t *testing.T) {
	f, team, other := connectedSlack(t)
	target := "/api/slack/mappings/" + strconv.Itoa(int(team))

	put := f.send(t, f.admin, http.MethodPut, target, mapBody("G0OPS", false, "alert_critical", "alert_warning"))
	require.Equal(t, http.StatusNoContent, put.Code, put.Body.String())

	rec := f.request(t, f.admin, http.MethodGet, "/api/slack/mappings")
	require.Equal(t, http.StatusOK, rec.Code)
	var got service.SlackMappings
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, []service.SlackTeamMapping{
		{TeamID: team, TeamName: "default", ChannelID: "G0OPS", ChannelName: "ops", Private: true, Events: []string{"alert_critical", "alert_warning"}},
		{TeamID: other, TeamName: "search"},
	}, got.Teams)
	assert.Equal(t, []string{"alert_critical", "backup_failed", "stopped_reporting"}, got.DefaultEvents)
	assert.NotContains(t, got.Events, "restore_failed")
}

func TestSharingAChannelAsksForConfirmationFirst(t *testing.T) {
	f, team, other := connectedSlack(t)
	require.Equal(t, http.StatusNoContent, f.send(t, f.admin, http.MethodPut, "/api/slack/mappings/"+strconv.Itoa(int(team)), mapBody("C0ALERTS", false, "alert_critical")).Code)
	target := "/api/slack/mappings/" + strconv.Itoa(int(other))

	refused := f.send(t, f.admin, http.MethodPut, target, mapBody("C0ALERTS", false, "alert_critical"))
	require.Equal(t, http.StatusConflict, refused.Code)
	assert.Equal(t, "Members of this channel will see both teams' alerts.", decodeBody(t, refused)["message"])

	confirmed := f.send(t, f.admin, http.MethodPut, target, mapBody("C0ALERTS", true, "alert_critical"))
	require.Equal(t, http.StatusNoContent, confirmed.Code)
}

func TestAChannelTheAppIsNotInSaysHowToInviteIt(t *testing.T) {
	f, team, _ := connectedSlack(t)

	rec := f.send(t, f.admin, http.MethodPut, "/api/slack/mappings/"+strconv.Itoa(int(team)), mapBody("C0NOPE", false, "alert_critical"))

	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, decodeBody(t, rec)["message"], "/invite")
}

func TestAnAdminUnmapsATeamAndItIsRecorded(t *testing.T) {
	f, team, _ := connectedSlack(t)
	target := "/api/slack/mappings/" + strconv.Itoa(int(team))
	require.Equal(t, http.StatusNoContent, f.send(t, f.admin, http.MethodPut, target, mapBody("C0ALERTS", false, "alert_critical")).Code)

	require.Equal(t, http.StatusNoContent, f.request(t, f.admin, http.MethodDelete, target).Code)
	assert.Equal(t, http.StatusNotFound, f.request(t, f.admin, http.MethodDelete, target).Code)

	var actions []string
	for _, event := range f.events.events {
		actions = append(actions, event.Action)
	}
	assert.Equal(t, []string{service.ActionSlackConnect, service.ActionSlackChannelMap, service.ActionSlackChannelUnmap}, actions)
}

func TestDisconnectingSlackDeletesTheMappings(t *testing.T) {
	f, team, _ := connectedSlack(t)
	require.Equal(t, http.StatusNoContent, f.send(t, f.admin, http.MethodPut, "/api/slack/mappings/"+strconv.Itoa(int(team)), mapBody("C0ALERTS", false, "alert_critical")).Code)

	require.Equal(t, http.StatusNoContent, f.request(t, f.admin, http.MethodDelete, "/api/slack/connection").Code)

	left, err := f.db.Slack().Mappings(t.Context(), f.org)
	require.NoError(t, err)
	assert.Empty(t, left)
}
