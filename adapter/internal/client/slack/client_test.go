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

func TestChannelsListsPublicAndPrivateChannelsTheAppIsIn(t *testing.T) {
	var cursors []string
	client := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/users.conversations", r.URL.Path)
		assert.Equal(t, "Bearer xoxb-bot", r.Header.Get("Authorization"))
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "public_channel,private_channel", r.PostForm.Get("types"))
		assert.Equal(t, "true", r.PostForm.Get("exclude_archived"))
		cursors = append(cursors, r.PostForm.Get("cursor"))

		if r.PostForm.Get("cursor") == "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "channels": []map[string]any{{"id": "C0ONE", "name": "alerts", "is_private": false}},
				"response_metadata": map[string]string{"next_cursor": "page2"},
			})

			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "channels": []map[string]any{{"id": "G0TWO", "name": "secret-ops", "is_private": true}},
			"response_metadata": map[string]string{"next_cursor": ""},
		})
	})

	got, err := client.Channels(context.Background(), "xoxb-bot")

	require.NoError(t, err)
	assert.Equal(t, []string{"", "page2"}, cursors)
	assert.Equal(t, []slack.Channel{
		{ID: "C0ONE", Name: "alerts"},
		{ID: "G0TWO", Name: "secret-ops", Private: true},
	}, got)
}

func TestChannelsRefusalNamesTheCodeButNotTheToken(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "missing_scope"})
	})

	_, err := client.Channels(context.Background(), "xoxb-secret-token")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing_scope")
	assert.NotContains(t, err.Error(), "xoxb-secret-token")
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

func TestUserInfoReadsTheDisplayNameEmailAndMembership(t *testing.T) {
	cases := map[string]struct {
		user   map[string]any
		member bool
	}{
		"member": {map[string]any{"id": "U1", "team_id": "T1"}, true},
		"guest":  {map[string]any{"id": "U1", "team_id": "T1", "is_restricted": true}, false},
		"single channel guest": {
			map[string]any{"id": "U1", "team_id": "T1", "is_ultra_restricted": true}, false,
		},
		"external": {map[string]any{"id": "U1", "team_id": "T9"}, false},
		"stranger": {map[string]any{"id": "U1", "team_id": "T1", "is_stranger": true}, false},
		"bot":      {map[string]any{"id": "U1", "team_id": "T1", "is_bot": true}, false},
		"deleted":  {map[string]any{"id": "U1", "team_id": "T1", "deleted": true}, false},
	}
	for name, tc := range cases {
		client := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/api/users.info", r.URL.Path)
			assert.Equal(t, "Bearer xoxb-bot", r.Header.Get("Authorization"))
			require.NoError(t, r.ParseForm())
			assert.Equal(t, "U1", r.PostForm.Get("user"))
			tc.user["profile"] = map[string]any{"display_name": "ana", "real_name": "Ana Lopez", "email": "ana@example.com"}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": tc.user})
		})

		got, err := client.UserInfo(context.Background(), "xoxb-bot", "T1", "U1")

		require.NoError(t, err, name)
		assert.Equal(t, slack.User{DisplayName: "ana", Email: "ana@example.com", Member: tc.member}, got, name)
	}
}

func TestUserInfoFallsBackToTheRealNameWhenThereIsNoDisplayName(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": map[string]any{
			"id": "U1", "team_id": "T1", "profile": map[string]any{"real_name": "Ana Lopez"},
		}})
	})

	got, err := client.UserInfo(context.Background(), "xoxb-bot", "T1", "U1")

	require.NoError(t, err)
	assert.Equal(t, "Ana Lopez", got.DisplayName)
}

func TestUserInfoRefusedNamesTheCodeAndNotTheToken(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "user_not_found"})
	})

	_, err := client.UserInfo(context.Background(), "xoxb-secret", "T1", "U1")

	require.ErrorIs(t, err, slack.ErrRefused)
	assert.Contains(t, err.Error(), "user_not_found")
	assert.NotContains(t, err.Error(), "xoxb-secret")
}

func TestPostEphemeralCarriesTheBlocksAndTheRecipient(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/chat.postEphemeral", r.URL.Path)
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "U1", r.PostForm.Get("user"))
		assert.Equal(t, "D1", r.PostForm.Get("channel"))
		assert.Equal(t, "1700000000.000100", r.PostForm.Get("thread_ts"))
		assert.Equal(t, "text", r.PostForm.Get("text"))
		assert.Equal(t, "false", r.PostForm.Get("unfurl_links"))
		assert.JSONEq(t, `[{"type":"section"}]`, r.PostForm.Get("blocks"))
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})

	err := client.PostEphemeral(context.Background(), "xoxb-bot", "D1", "U1", "1700000000.000100",
		slack.Message{Text: "text", Blocks: []map[string]any{{"type": "section"}}})

	require.NoError(t, err)
}

func TestPublishHomeSendsTheViewAsJSON(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/views.publish", r.URL.Path)
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "U1", r.PostForm.Get("user_id"))
		assert.JSONEq(t, `{"type":"home","blocks":[]}`, r.PostForm.Get("view"))
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})

	require.NoError(t, client.PublishHome(context.Background(), "xoxb-bot", "U1", map[string]any{"type": "home", "blocks": []any{}}))
}

func TestASendSlackRefusesIsAnErrorThatNamesTheCode(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "channel_not_found"})
	})

	err := client.PostEphemeral(context.Background(), "xoxb-bot", "D1", "U1", "", slack.Message{Text: "hello"})

	require.ErrorIs(t, err, slack.ErrRefused)
	assert.Contains(t, err.Error(), "channel_not_found")
}

func TestPostMessageSendsBlocksWithPreviewsOffAndReturnsTheTimestamp(t *testing.T) {
	var form map[string]string
	var auth string
	client := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/chat.postMessage", r.URL.Path)
		require.NoError(t, r.ParseForm())
		auth = r.Header.Get("Authorization")
		form = map[string]string{
			"channel": r.PostForm.Get("channel"), "text": r.PostForm.Get("text"), "blocks": r.PostForm.Get("blocks"),
			"thread_ts": r.PostForm.Get("thread_ts"), "unfurl_links": r.PostForm.Get("unfurl_links"),
			"unfurl_media": r.PostForm.Get("unfurl_media"), "parse": r.PostForm.Get("parse"),
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ts": "1700000000.000100"})
	})

	ts, err := client.PostMessage(context.Background(), "xoxb-bot", "C0AAAA1", "1699999999.000001", slack.Message{
		Text: "hello", Blocks: []map[string]any{{"type": "section"}},
	})

	require.NoError(t, err)
	assert.Equal(t, "1700000000.000100", ts)
	assert.Equal(t, "Bearer xoxb-bot", auth)
	assert.Equal(t, map[string]string{
		"channel": "C0AAAA1", "text": "hello", "blocks": `[{"type":"section"}]`, "thread_ts": "1699999999.000001",
		"unfurl_links": "false", "unfurl_media": "false", "parse": "none",
	}, form)
}

func TestUpdateMessageNamesTheMessageByItsTimestamp(t *testing.T) {
	var form map[string]string
	client := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/chat.update", r.URL.Path)
		require.NoError(t, r.ParseForm())
		form = map[string]string{"channel": r.PostForm.Get("channel"), "ts": r.PostForm.Get("ts"), "text": r.PostForm.Get("text")}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})

	err := client.UpdateMessage(context.Background(), "xoxb-bot", "C0AAAA1", "1700000000.000100", slack.Message{Text: "done"})

	require.NoError(t, err)
	assert.Equal(t, map[string]string{"channel": "C0AAAA1", "ts": "1700000000.000100", "text": "done"}, form)
}

func TestPostMessageRefusalNamesTheCodeButNotTheToken(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "not_in_channel"})
	})

	_, err := client.PostMessage(context.Background(), "xoxb-secret-token", "C0AAAA1", "", slack.Message{Text: "hello"})

	require.ErrorIs(t, err, slack.ErrRefused)
	assert.Contains(t, err.Error(), "not_in_channel")
	assert.NotContains(t, err.Error(), "xoxb-secret-token")
}

func TestPostMessageWithoutATimestampIsNotAPostedMessage(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})

	_, err := client.PostMessage(context.Background(), "xoxb-bot", "C0AAAA1", "", slack.Message{Text: "hello"})

	require.Error(t, err)
}

func TestSetThreadStatusNamesTheThreadAndTheStatus(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/assistant.threads.setStatus", r.URL.Path)
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "D1", r.PostForm.Get("channel_id"))
		assert.Equal(t, "1700000000.000100", r.PostForm.Get("thread_ts"))
		assert.Equal(t, "Reading metrics for orders-db", r.PostForm.Get("status"))
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})

	require.NoError(t, client.SetThreadStatus(context.Background(), "xoxb-bot", "D1", "1700000000.000100", "Reading metrics for orders-db"))
}

func TestAStreamIsStartedAppendedAndStoppedOnTheMessageSlackNamed(t *testing.T) {
	var seen []string
	client := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path)
		require.NoError(t, r.ParseForm())
		switch r.URL.Path {
		case "/api/chat.startStream":
			assert.Equal(t, "D1", r.PostForm.Get("channel"))
			assert.Equal(t, "1700000000.000100", r.PostForm.Get("thread_ts"))
			assert.Equal(t, "T1", r.PostForm.Get("recipient_team_id"))
			assert.Equal(t, "U1", r.PostForm.Get("recipient_user_id"))
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ts": "1700000001.000200"})
		case "/api/chat.appendStream":
			assert.Equal(t, "1700000001.000200", r.PostForm.Get("ts"))
			assert.Equal(t, "hello", r.PostForm.Get("markdown_text"))
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/api/chat.stopStream":
			assert.Equal(t, "1700000001.000200", r.PostForm.Get("ts"))
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	})
	ctx := context.Background()

	ts, err := client.StartStream(ctx, "xoxb-bot", "D1", "1700000000.000100", "T1", "U1")
	require.NoError(t, err)
	require.NoError(t, client.AppendStream(ctx, "xoxb-bot", "D1", ts, "hello"))
	require.NoError(t, client.StopStream(ctx, "xoxb-bot", "D1", ts))

	assert.Equal(t, []string{"/api/chat.startStream", "/api/chat.appendStream", "/api/chat.stopStream"}, seen)
}

func TestAWorkspaceWithoutTheAgentExperienceIsToldApart(t *testing.T) {
	client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "feature_not_enabled"})
	})

	err := client.SetThreadStatus(context.Background(), "xoxb-bot", "D1", "1.1", "Thinking")

	require.ErrorIs(t, err, slack.ErrNoAgentExperience)
	assert.ErrorIs(t, err, slack.ErrRefused)
}
