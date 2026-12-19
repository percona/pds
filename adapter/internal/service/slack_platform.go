package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	slackclient "github.com/percona/pds/adapter/internal/client/slack"
)

// slackMaxSkew is how far a request's timestamp may be from the clock. Slack
// signs the timestamp, so a recorded request cannot be replayed later.
const slackMaxSkew = 5 * time.Minute

// SlackSender is what the platform needs from Slack to put a message out.
type SlackSender interface {
	PostMessage(ctx context.Context, token, channel, threadTS string, message slackclient.Message) (string, error)
	UpdateMessage(ctx context.Context, token, channel, ts string, message slackclient.Message) error
}

// SlackPlatform is Slack's side of ChatPlatform.
type SlackPlatform struct {
	signingSecret []byte
	sender        SlackSender
}

// SlackPlatformOption configures a SlackPlatform.
type SlackPlatformOption func(*SlackPlatform)

// WithSlackSender lets the platform post and edit messages. Without one it
// only takes requests in.
func WithSlackSender(sender SlackSender) SlackPlatformOption {
	return func(p *SlackPlatform) { p.sender = sender }
}

// NewSlackPlatform returns the Slack platform. An empty signing secret
// authenticates nothing.
func NewSlackPlatform(signingSecret string, options ...SlackPlatformOption) *SlackPlatform {
	p := &SlackPlatform{signingSecret: []byte(signingSecret)}
	for _, option := range options {
		option(p)
	}

	return p
}

var errSlackCannotSend = errors.New("this Slack platform has no way to send")

// Post sends a message to a channel.
func (p *SlackPlatform) Post(ctx context.Context, token, channel string, message ChatCard) (string, error) {
	if p.sender == nil {
		return "", errSlackCannotSend
	}

	return p.sender.PostMessage(ctx, token, channel, "", slackMessage(message))
}

// Update edits a message in place.
func (p *SlackPlatform) Update(ctx context.Context, token, channel, ref string, message ChatCard) error {
	if p.sender == nil {
		return errSlackCannotSend
	}

	return p.sender.UpdateMessage(ctx, token, channel, ref, slackMessage(message))
}

// Reply adds a line to the thread under a message.
func (p *SlackPlatform) Reply(ctx context.Context, token, channel, ref, text string) error {
	if p.sender == nil {
		return errSlackCannotSend
	}
	if _, err := p.sender.PostMessage(ctx, token, channel, ref, slackclient.Message{Text: text}); err != nil {
		return fmt.Errorf("reply in the thread: %w", err)
	}

	return nil
}

// Slack limits what one block may hold.
const (
	slackHeaderMax  = 150
	slackSectionMax = 3000
	slackFieldMax   = 2000
	slackFieldsMax  = 10
)

// slackMessage lays a message out in blocks. Every text is plain text, which
// Slack does not read for links, mentions or formatting, so what a database
// reported cannot ping a channel or hide a link behind a label.
func slackMessage(message ChatCard) slackclient.Message {
	plain := func(text string, limit int) map[string]any {
		return map[string]any{"type": "plain_text", "text": truncateRunes(text, limit)}
	}

	var blocks []map[string]any
	if message.Heading != "" {
		heading := plain(message.Heading, slackHeaderMax)
		heading["emoji"] = true
		blocks = append(blocks, map[string]any{"type": "header", "text": heading})
	}
	if message.Text != "" {
		blocks = append(blocks, map[string]any{"type": "section", "text": plain(message.Text, slackSectionMax)})
	}
	if len(message.Fields) > 0 {
		fields := make([]map[string]any, 0, len(message.Fields))
		for _, field := range message.Fields[:min(len(message.Fields), slackFieldsMax)] {
			fields = append(fields, plain(field.Name+"\n"+field.Value, slackFieldMax))
		}
		blocks = append(blocks, map[string]any{"type": "section", "fields": fields})
	}
	if button := message.Button; button != nil {
		blocks = append(blocks, map[string]any{"type": "actions", "elements": []map[string]any{{
			"type": "button", "text": map[string]any{"type": "plain_text", "text": truncateRunes(button.Label, 75)}, "url": button.URL,
		}}})
	}

	return slackclient.Message{Text: message.Heading, Blocks: blocks}
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}

	return string(runes[:limit-1]) + "…"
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
