package api_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/service"
)

const uninstallEvent = `{"type":"event_callback","team_id":"T0ACME","api_app_id":"A0APP","event_id":"Ev1","event":{"type":"app_uninstalled"}}`

// signedSlackRequest builds what Slack would send, signed at the given time.
func signedSlackRequest(path, contentType, body, secret string, at time.Time) *http.Request {
	stamp := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + stamp + ":" + body))

	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-Slack-Request-Timestamp", stamp)
	req.Header.Set("X-Slack-Signature", "v0="+hex.EncodeToString(mac.Sum(nil)))

	return req
}

func (f slackFixture) deliver(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	f.server.ServeHTTP(rec, req)

	return rec
}

func (f slackFixture) connected(t *testing.T) slackFixture {
	t.Helper()

	require.Equal(t, http.StatusFound, f.install(t, f.admin).Code)

	return f
}

func eventRequest(body string) *http.Request {
	return signedSlackRequest("/api/slack/events", "application/json", body, apiSlackSigningSecret, time.Now())
}

func TestSlackEventsNeedNoSession(t *testing.T) {
	f := newSlackFixture(t, slackOn, nil).connected(t)

	rec := f.deliver(eventRequest(`{"type":"url_verification","challenge":"abc123"}`))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, map[string]any{"challenge": "abc123"}, decodeBody(t, rec))
}

func TestAnUninstallFromSlackDisconnectsLikeTheConsole(t *testing.T) {
	f := newSlackFixture(t, slackOn, nil).connected(t)

	rec := f.deliver(eventRequest(uninstallEvent))
	f.inbound.Wait()

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, false, decodeBody(t, f.request(t, f.admin, http.MethodGet, "/api/slack/connection"))["connected"])
	var disconnects []service.ActivityEvent
	for _, e := range f.events.events {
		if e.Action == service.ActionSlackDisconnect {
			disconnects = append(disconnects, e)
		}
	}
	require.Len(t, disconnects, 1)
	assert.Equal(t, service.ActorSystem, disconnects[0].Actor)
	assert.Empty(t, f.slack.revoked, "Slack already withdrew the token")
}

func TestAnInteractionIsVerifiedAndAcknowledged(t *testing.T) {
	f := newSlackFixture(t, slackOn, nil).connected(t)
	body := url.Values{"payload": {`{"type":"block_actions","team":{"id":"T0ACME"},"api_app_id":"A0APP"}`}}.Encode()

	rec := f.deliver(signedSlackRequest("/api/slack/interactions", "application/x-www-form-urlencoded", body, apiSlackSigningSecret, time.Now()))

	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestForgedSlackRequestsAreRefusedWithNoDetail(t *testing.T) {
	cases := map[string]func() *http.Request{
		"a forged signature": func() *http.Request {
			return signedSlackRequest("/api/slack/events", "application/json", uninstallEvent, "not-the-secret", time.Now())
		},
		"a stale timestamp": func() *http.Request {
			return signedSlackRequest("/api/slack/events", "application/json", uninstallEvent, apiSlackSigningSecret, time.Now().Add(-6*time.Minute))
		},
		"an unknown workspace": func() *http.Request {
			return eventRequest(strings.Replace(uninstallEvent, "T0ACME", "T0STRANGER", 1))
		},
		"the wrong app": func() *http.Request {
			return eventRequest(strings.Replace(uninstallEvent, "A0APP", "A0OTHER", 1))
		},
		"an oversized body": func() *http.Request {
			return eventRequest(`{"pad":"` + strings.Repeat("a", 1<<20) + `"}`)
		},
		"no signature": func() *http.Request {
			req := eventRequest(uninstallEvent)
			req.Header.Del("X-Slack-Signature")

			return req
		},
		"an interaction forged": func() *http.Request {
			return signedSlackRequest("/api/slack/interactions", "application/x-www-form-urlencoded", "payload=%7B%7D", "not-the-secret", time.Now())
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			f := newSlackFixture(t, slackOn, nil).connected(t)

			rec := f.deliver(build())
			f.inbound.Wait()

			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			assert.Empty(t, rec.Body.String(), "a refusal says nothing about which check failed")
			assert.Equal(t, 1, strings.Count(f.logs.String(), "\n"), "one log line: %s", f.logs.String())
			assert.NotContains(t, f.logs.String(), apiSlackSigningSecret)
			assert.NotContains(t, f.logs.String(), "T0STRANGER")
			assert.Equal(t, true, decodeBody(t, f.request(t, f.admin, http.MethodGet, "/api/slack/connection"))["connected"])
		})
	}
}

func TestARepeatedSlackEventIDIsAcknowledgedAndDropped(t *testing.T) {
	f := newSlackFixture(t, slackOn, nil).connected(t)

	require.Equal(t, http.StatusOK, f.deliver(eventRequest(uninstallEvent)).Code)
	f.inbound.Wait()
	f.connected(t)
	repeat := f.deliver(eventRequest(uninstallEvent))
	f.inbound.Wait()

	assert.Equal(t, http.StatusOK, repeat.Code, "Slack retries what it is not told it got")
	assert.Equal(t, true, decodeBody(t, f.request(t, f.admin, http.MethodGet, "/api/slack/connection"))["connected"])
}

func TestSlackEventsAreNotServedWithoutASlackApp(t *testing.T) {
	f := newSlackFixture(t, slackOn, func(o *service.SlackOptions) { o.ClientID = "" })

	rec := f.deliver(eventRequest(uninstallEvent))

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}
