package service

import (
	"context"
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

	slackclient "github.com/percona/pds/adapter/internal/client/slack"
)

// The ids of the buttons the app shows, which come back with a press.
const (
	slackActionConnect    = "pds_connect"
	slackActionDisconnect = "pds_disconnect"
)

// slackMaxSkew is how far a request's timestamp may be from the clock. Slack
// signs the timestamp, so a recorded request cannot be replayed later.
const slackMaxSkew = 5 * time.Minute

// SlackPlatform is Slack's side of ChatPlatform.
type SlackPlatform struct {
	signingSecret []byte
	messenger     SlackMessenger
	tokens        SlackTokens
}

// SlackMessenger is the part of Slack's Web API the platform sends through.
type SlackMessenger interface {
	UserInfo(ctx context.Context, token, workspaceID, userID string) (slackclient.User, error)
	PostMessage(ctx context.Context, token, channel, thread, text string) error
	PostEphemeral(ctx context.Context, token, channel, user, thread, text string, blocks []map[string]any) error
	PublishHome(ctx context.Context, token, userID string, view map[string]any) error
}

// SlackTokens gives the bot token of a connected workspace.
type SlackTokens interface {
	WorkspaceToken(ctx context.Context, workspaceID string) (string, error)
}

// SlackPlatformOption configures a SlackPlatform.
type SlackPlatformOption func(*SlackPlatform)

// WithSlackSender lets the platform send to Slack with the workspace's token.
func WithSlackSender(messenger SlackMessenger, tokens SlackTokens) SlackPlatformOption {
	return func(p *SlackPlatform) { p.messenger, p.tokens = messenger, tokens }
}

// NewSlackPlatform returns the Slack platform. An empty signing secret
// authenticates nothing, and without a sender it receives and sends nothing.
func NewSlackPlatform(signingSecret string, options ...SlackPlatformOption) *SlackPlatform {
	p := &SlackPlatform{signingSecret: []byte(signingSecret)}
	for _, option := range options {
		option(p)
	}

	return p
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
		Type        string `json:"type"`
		Subtype     string `json:"subtype"`
		ChannelType string `json:"channel_type"`
		Tab         string `json:"tab"`
		Channel     string `json:"channel"`
		TS          string `json:"ts"`
		ThreadTS    string `json:"thread_ts"`
		BotID       string `json:"bot_id"`
		// User is an id for a message and the home view, and the whole account
		// for a change of account.
		User json.RawMessage `json:"user"`
	} `json:"event"`
}

// slackInteraction is the part of an interaction payload the core reads.
type slackInteraction struct {
	AppID string `json:"api_app_id"`
	Team  struct {
		ID string `json:"id"`
	} `json:"team"`
	User struct {
		ID string `json:"id"`
	} `json:"user"`
	Actions []struct {
		ActionID string `json:"action_id"`
	} `json:"actions"`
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
	switch event := envelope.Event; event.Type {
	case "app_uninstalled", "tokens_revoked":
		delivery.Event = ChatEventUninstalled
	case "message":
		// Only a person writing to the app in a direct message. A bot's message,
		// an edit or a deletion carries a subtype or a bot id.
		if event.ChannelType == "im" && event.Subtype == "" && event.BotID == "" {
			if user := rawString(event.User); user != "" {
				thread := event.ThreadTS
				if thread == "" {
					thread = event.TS
				}
				delivery.Event, delivery.UserID, delivery.Channel, delivery.Thread = ChatEventMessage, user, event.Channel, thread
			}
		}
	case "app_home_opened":
		if event.Tab == "home" {
			delivery.Event, delivery.UserID = ChatEventHomeOpened, rawString(event.User)
		}
	case "user_change":
		var account struct {
			ID      string `json:"id"`
			Deleted bool   `json:"deleted"`
		}
		if json.Unmarshal(event.User, &account) == nil && account.Deleted && account.ID != "" {
			delivery.Event, delivery.UserID = ChatEventUserLeft, account.ID
		}
	}

	return delivery, nil
}

// rawString reads a JSON string, and is empty for anything else.
func rawString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}

	return s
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

	delivery := ChatDelivery{WorkspaceID: payload.Team.ID, AppID: payload.AppID}
	for _, action := range payload.Actions {
		if action.ActionID == slackActionDisconnect {
			delivery.Event, delivery.UserID = ChatEventDisconnect, payload.User.ID
		}
	}

	return delivery, nil
}
