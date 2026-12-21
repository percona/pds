package service_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/service"
)

const slackSigningSecret = "the-signing-secret"

var platformNow = time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

// slackSigned returns the headers Slack sends for a body at a time.
func slackSigned(secret string, at time.Time, body string) http.Header {
	stamp := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + stamp + ":" + body))

	header := http.Header{}
	header.Set("X-Slack-Request-Timestamp", stamp)
	header.Set("X-Slack-Signature", "v0="+hex.EncodeToString(mac.Sum(nil)))

	return header
}

func TestSlackPlatformAcceptsAFreshSignedRequest(t *testing.T) {
	platform := service.NewSlackPlatform(slackSigningSecret)
	body := `{"type":"event_callback"}`

	err := platform.Authenticate(slackSigned(slackSigningSecret, platformNow.Add(-time.Minute), body), []byte(body), platformNow)

	assert.NoError(t, err)
}

func TestSlackPlatformRefusesWhatIsNotSignedWithItsSecret(t *testing.T) {
	platform := service.NewSlackPlatform(slackSigningSecret)
	body := `{"type":"event_callback"}`
	good := slackSigned(slackSigningSecret, platformNow, body)

	forged := slackSigned("another-secret", platformNow, body)
	tampered := good.Clone()
	noSignature := good.Clone()
	noSignature.Del("X-Slack-Signature")
	noStamp := good.Clone()
	noStamp.Del("X-Slack-Request-Timestamp")
	wrongVersion := good.Clone()
	wrongVersion.Set("X-Slack-Signature", "v1="+good.Get("X-Slack-Signature")[3:])
	notHex := good.Clone()
	notHex.Set("X-Slack-Signature", "v0=zz")
	badStamp := good.Clone()
	badStamp.Set("X-Slack-Request-Timestamp", "yesterday")

	cases := map[string]struct {
		header http.Header
		body   string
	}{
		"a forged signature":  {forged, body},
		"a tampered body":     {tampered, body + " "},
		"no signature":        {noSignature, body},
		"no timestamp":        {noStamp, body},
		"another version":     {wrongVersion, body},
		"a signature not hex": {notHex, body},
		"an unreadable stamp": {badStamp, body},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := platform.Authenticate(c.header, []byte(c.body), platformNow)

			assert.ErrorIs(t, err, service.ErrChatRefused)
		})
	}
}

func TestSlackPlatformRefusesATimestampMoreThanFiveMinutesOff(t *testing.T) {
	platform := service.NewSlackPlatform(slackSigningSecret)
	body := `{}`

	for name, at := range map[string]time.Time{
		"old":    platformNow.Add(-5*time.Minute - time.Second),
		"future": platformNow.Add(5*time.Minute + time.Second),
	} {
		t.Run(name, func(t *testing.T) {
			err := platform.Authenticate(slackSigned(slackSigningSecret, at, body), []byte(body), platformNow)

			assert.ErrorIs(t, err, service.ErrChatRefused, "a correct signature on a stale request is a replay")
		})
	}
	edge := slackSigned(slackSigningSecret, platformNow.Add(-5*time.Minute), body)
	assert.NoError(t, platform.Authenticate(edge, []byte(body), platformNow))
}

func TestSlackPlatformWithoutASecretVerifiesNothing(t *testing.T) {
	platform := service.NewSlackPlatform("")
	body := `{}`

	err := platform.Authenticate(slackSigned("", platformNow, body), []byte(body), platformNow)

	assert.ErrorIs(t, err, service.ErrChatRefused)
}

func TestSlackPlatformReadsTheEventsItActsOn(t *testing.T) {
	platform := service.NewSlackPlatform(slackSigningSecret)

	cases := map[string]struct {
		body string
		want service.ChatDelivery
	}{
		"an uninstall": {
			`{"type":"event_callback","team_id":"T0ACME","api_app_id":"A0APP","event_id":"Ev1","event":{"type":"app_uninstalled"}}`,
			service.ChatDelivery{WorkspaceID: "T0ACME", AppID: "A0APP", EventID: "Ev1", Event: service.ChatEventUninstalled},
		},
		"revoked tokens": {
			`{"type":"event_callback","team_id":"T0ACME","api_app_id":"A0APP","event_id":"Ev2","event":{"type":"tokens_revoked","tokens":{"bot":["U0BOT"]}}}`,
			service.ChatDelivery{WorkspaceID: "T0ACME", AppID: "A0APP", EventID: "Ev2", Event: service.ChatEventUninstalled},
		},
		"an event nothing acts on yet": {
			`{"type":"event_callback","team_id":"T0ACME","api_app_id":"A0APP","event_id":"Ev3","event":{"type":"message"}}`,
			service.ChatDelivery{WorkspaceID: "T0ACME", AppID: "A0APP", EventID: "Ev3"},
		},
		"the endpoint check": {
			`{"type":"url_verification","challenge":"abc123"}`,
			service.ChatDelivery{Challenge: "abc123"},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := platform.Decode("application/json", []byte(c.body))

			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

func TestSlackPlatformReadsWhoAnInteractionCameFrom(t *testing.T) {
	platform := service.NewSlackPlatform(slackSigningSecret)
	body := url.Values{"payload": {`{"type":"block_actions","team":{"id":"T0ACME"},"api_app_id":"A0APP"}`}}.Encode()

	got, err := platform.Decode("application/x-www-form-urlencoded", []byte(body))

	require.NoError(t, err)
	assert.Equal(t, service.ChatDelivery{WorkspaceID: "T0ACME", AppID: "A0APP"}, got)
}

func TestSlackPlatformRefusesABodyItCannotRead(t *testing.T) {
	platform := service.NewSlackPlatform(slackSigningSecret)

	for name, c := range map[string]struct{ contentType, body string }{
		"json that is not":          {"application/json", `{`},
		"an event with no sender":   {"application/json", `{"type":"event_callback","event":{"type":"app_uninstalled"}}`},
		"an interaction no payload": {"application/x-www-form-urlencoded", `a=b`},
		"an interaction not json":   {"application/x-www-form-urlencoded", `payload=nope`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := platform.Decode(c.contentType, []byte(c.body))

			assert.ErrorIs(t, err, service.ErrChatRefused)
		})
	}
}

func TestSlackPlatformReadsAnApprovalPress(t *testing.T) {
	platform := service.NewSlackPlatform(slackSigningSecret)

	for action, approve := range map[string]bool{"pds_approve": true, "pds_decline": false} {
		payload := `{"type":"block_actions","team":{"id":"T0ACME"},"api_app_id":"A0APP","user":{"id":"U0ANA"},` +
			`"channel":{"id":"D0ANA"},"message":{"ts":"1700000100.000001","thread_ts":"1700000000.000100"},` +
			`"actions":[{"action_id":"` + action + `","value":"abc123"}]}`

		got, err := platform.Decode("application/x-www-form-urlencoded", []byte(url.Values{"payload": {payload}}.Encode()))

		require.NoError(t, err)
		assert.Equal(t, service.ChatDelivery{
			WorkspaceID: "T0ACME", AppID: "A0APP", Event: service.ChatEventDecision, UserID: "U0ANA",
			Channel: "D0ANA", Thread: "1700000000.000100", ApprovalID: "abc123", Approve: approve,
		}, got)
	}
}
