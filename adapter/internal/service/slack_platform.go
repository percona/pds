package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// slackMaxSkew is how far a request's timestamp may be from the clock. Slack
// signs the timestamp, so a recorded request cannot be replayed later.
const slackMaxSkew = 5 * time.Minute

// SlackPlatform is Slack's side of ChatPlatform.
type SlackPlatform struct {
	signingSecret []byte
}

// NewSlackPlatform returns the Slack platform. An empty signing secret
// authenticates nothing.
func NewSlackPlatform(signingSecret string) *SlackPlatform {
	return &SlackPlatform{signingSecret: []byte(signingSecret)}
}

// Authenticate checks Slack's v0 signature, an HMAC-SHA256 of the version, the
// timestamp and the body, in constant time, and that the timestamp is recent.
func (p *SlackPlatform) Authenticate(header http.Header, body []byte, now time.Time) error {
	if len(p.signingSecret) == 0 {
		return refuseChat("no signing secret")
	}

	stamp := header.Get("X-Slack-Request-Timestamp")
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return refuseChat("timestamp unreadable")
	}
	if skew := now.Sub(time.Unix(seconds, 0)); skew > slackMaxSkew || skew < -slackMaxSkew {
		return refuseChat("timestamp out of range")
	}

	signature, ok := strings.CutPrefix(header.Get("X-Slack-Signature"), "v0=")
	if !ok {
		return refuseChat("signature missing")
	}
	given, err := hex.DecodeString(signature)
	if err != nil {
		return refuseChat("signature unreadable")
	}

	mac := hmac.New(sha256.New, p.signingSecret)
	mac.Write([]byte("v0:" + stamp + ":"))
	mac.Write(body)
	if !hmac.Equal(given, mac.Sum(nil)) {
		return refuseChat("signature does not match")
	}

	return nil
}

// slackEnvelope is the part of an Events API request the core reads.
type slackEnvelope struct {
	Type      string `json:"type"`
	Challenge string `json:"challenge"`
	TeamID    string `json:"team_id"`
	AppID     string `json:"api_app_id"`
	EventID   string `json:"event_id"`
	Event     struct {
		Type string `json:"type"`
	} `json:"event"`
}

// slackInteraction is the part of an interaction payload the core reads.
type slackInteraction struct {
	AppID string `json:"api_app_id"`
	Team  struct {
		ID string `json:"id"`
	} `json:"team"`
}

// Decode reads an Events API request, or an interaction, whose body is a form
// with one JSON field.
func (p *SlackPlatform) Decode(contentType string, body []byte) (ChatDelivery, error) {
	if media, _, _ := mime.ParseMediaType(contentType); media == "application/x-www-form-urlencoded" {
		return decodeSlackInteraction(body)
	}

	var envelope slackEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return ChatDelivery{}, refuseChat("event unreadable")
	}
	if envelope.Type == "url_verification" {
		return ChatDelivery{Challenge: envelope.Challenge}, nil
	}
	if envelope.TeamID == "" || envelope.AppID == "" {
		return ChatDelivery{}, refuseChat("event names no workspace")
	}

	delivery := ChatDelivery{WorkspaceID: envelope.TeamID, AppID: envelope.AppID, EventID: envelope.EventID}
	switch envelope.Event.Type {
	case "app_uninstalled", "tokens_revoked":
		delivery.Event = ChatEventUninstalled
	}

	return delivery, nil
}

func decodeSlackInteraction(body []byte) (ChatDelivery, error) {
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return ChatDelivery{}, refuseChat("interaction unreadable")
	}

	var payload slackInteraction
	if err := json.Unmarshal([]byte(form.Get("payload")), &payload); err != nil {
		return ChatDelivery{}, refuseChat("interaction unreadable")
	}
	if payload.Team.ID == "" || payload.AppID == "" {
		return ChatDelivery{}, refuseChat("interaction names no workspace")
	}

	return ChatDelivery{WorkspaceID: payload.Team.ID, AppID: payload.AppID}, nil
}
