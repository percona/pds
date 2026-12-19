package slack_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/client/slack"
)

func newClient(t *testing.T, handler http.HandlerFunc) *slack.Client {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	return slack.New(slack.Options{BaseURL: server.URL})
}

func TestExchangeTradesTheCodeForARotatingBotToken(t *testing.T) {
	var form map[string]string
	client := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/oauth.v2.access", r.URL.Path)
		require.NoError(t, r.ParseForm())
		form = map[string]string{
			"code": r.PostForm.Get("code"), "redirect_uri": r.PostForm.Get("redirect_uri"),
			"client_id": r.PostForm.Get("client_id"), "client_secret": r.PostForm.Get("client_secret"),
		}
		assert.Empty(t, r.URL.RawQuery, "the secret never rides in the query")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "access_token": "xoxb-bot", "refresh_token": "xoxe-refresh", "expires_in": 43200,
			"bot_user_id": "U0BOT", "app_id": "A0APP",
			"team": map[string]string{"id": "T0TEAM", "name": "Acme"},
		})
	})

	got, err := client.Exchange(context.Background(), "cid", "csecret", "the-code", "https://pds.example/api/slack/oauth/callback")

	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"code": "the-code", "redirect_uri": "https://pds.example/api/slack/oauth/callback",
		"client_id": "cid", "client_secret": "csecret",
	}, form)
	assert.Equal(t, slack.Install{
		BotToken: "xoxb-bot", RefreshToken: "xoxe-refresh", ExpiresIn: 43200,
		BotUserID: "U0BOT", AppID: "A0APP", WorkspaceID: "T0TEAM", WorkspaceName: "Acme",
	}, got)
}

func TestExchangeRefusalNamesTheCodeButNotTheSecrets(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_code"})
	})

	_, err := client.Exchange(context.Background(), "cid", "csecret-value", "code-value", "https://pds.example/cb")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid_code")
	assert.NotContains(t, err.Error(), "csecret-value")
	assert.NotContains(t, err.Error(), "code-value")
}

func TestExchangeRefusesAnAnswerWithoutAToken(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "team": map[string]string{"id": "T0TEAM"}})
	})

	_, err := client.Exchange(context.Background(), "cid", "csecret", "code", "https://pds.example/cb")

	require.Error(t, err)
}

func TestExchangeRefusesATokenForNoWorkspace(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "access_token": "xoxb-bot", "refresh_token": "xoxe-r", "expires_in": 1,
		})
	})

	_, err := client.Exchange(context.Background(), "cid", "csecret", "code", "https://pds.example/cb")

	require.Error(t, err)
}

func TestExchangeOnAServerErrorReportsOnlyTheStatus(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom xoxb-leaked", http.StatusBadGateway)
	})

	_, err := client.Exchange(context.Background(), "cid", "csecret", "code", "https://pds.example/cb")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "502")
	assert.NotContains(t, err.Error(), "xoxb-leaked")
}

func TestRevokeSendsTheTokenAsABearer(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/auth.revoke", r.URL.Path)
		assert.Equal(t, "Bearer xoxb-bot", r.Header.Get("Authorization"))
		assert.Empty(t, r.URL.RawQuery)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "revoked": true})
	})

	require.NoError(t, client.Revoke(context.Background(), "xoxb-bot"))
}

func TestRevokingATokenSlackAlreadyRevokedIsDone(t *testing.T) {
	for _, code := range []string{"token_revoked", "invalid_auth", "account_inactive"} {
		client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": code})
		})

		assert.NoError(t, client.Revoke(context.Background(), "xoxb-bot"), code)
	}
}

func TestRevokeReportsAFailureWithoutTheToken(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "ratelimited"})
	})

	err := client.Revoke(context.Background(), "xoxb-bot-secret")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "ratelimited")
	assert.NotContains(t, err.Error(), "xoxb-bot-secret")
}

func TestRefreshTradesTheRefreshTokenForANewPair(t *testing.T) {
	var form map[string]string
	client := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/oauth.v2.access", r.URL.Path)
		require.NoError(t, r.ParseForm())
		form = map[string]string{
			"grant_type": r.PostForm.Get("grant_type"), "refresh_token": r.PostForm.Get("refresh_token"),
			"client_id": r.PostForm.Get("client_id"), "client_secret": r.PostForm.Get("client_secret"),
		}
		assert.Empty(t, r.URL.RawQuery, "the secret never rides in the query")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "access_token": "xoxb-new", "refresh_token": "xoxe-new", "expires_in": 43200,
		})
	})

	got, err := client.Refresh(context.Background(), "cid", "csecret", "xoxe-old")

	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"grant_type": "refresh_token", "refresh_token": "xoxe-old", "client_id": "cid", "client_secret": "csecret",
	}, form)
	assert.Equal(t, slack.Rotation{BotToken: "xoxb-new", RefreshToken: "xoxe-new", ExpiresIn: 43200}, got)
}

func TestRefreshRefusedBySlackIsErrRefused(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_refresh_token"})
	})

	_, err := client.Refresh(context.Background(), "cid", "csecret-value", "xoxe-secret-value")

	require.ErrorIs(t, err, slack.ErrRefused)
	assert.Contains(t, err.Error(), "invalid_refresh_token")
	assert.NotContains(t, err.Error(), "csecret-value")
	assert.NotContains(t, err.Error(), "xoxe-secret-value")
}

func TestRefreshThatDidNotReachSlackIsNotARefusal(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})

	_, err := client.Refresh(context.Background(), "cid", "csecret", "xoxe-old")

	require.Error(t, err)
	assert.NotErrorIs(t, err, slack.ErrRefused)
}

func TestRefreshWithoutANewPairIsNotATokenToUse(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "access_token": "xoxb-new"})
	})

	_, err := client.Refresh(context.Background(), "cid", "csecret", "xoxe-old")

	require.Error(t, err)
	assert.NotErrorIs(t, err, slack.ErrRefused)
}
