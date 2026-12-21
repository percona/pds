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

// The id of the button the home view shows, which comes back with a press.
const slackActionDisconnect = "pds_disconnect"

// slackMaxSkew is how far a request's timestamp may be from the clock. Slack
// signs the timestamp, so a recorded request cannot be replayed later.
const slackMaxSkew = 5 * time.Minute

// SlackSender is what the platform needs from Slack to put a message out.
type SlackSender interface {
	PostMessage(ctx context.Context, token, channel, threadTS string, message slackclient.Message) (string, error)
	UpdateMessage(ctx context.Context, token, channel, ts string, message slackclient.Message) error
}

// SlackPeople is what the platform needs from Slack to deal with one person: to
// read who they are and to answer them where they asked or on their home view.
type SlackPeople interface {
	UserInfo(ctx context.Context, token, workspaceID, userID string) (slackclient.User, error)
	PostMessage(ctx context.Context, token, channel, threadTS string, message slackclient.Message) (string, error)
	PostEphemeral(ctx context.Context, token, channel, user, thread string, message slackclient.Message) error
	PublishHome(ctx context.Context, token, userID string, view map[string]any) error
	SetThreadStatus(ctx context.Context, token, channel, threadTS, status string) error
	StartStream(ctx context.Context, token, channel, threadTS, workspaceID, userID string) (string, error)
	AppendStream(ctx context.Context, token, channel, ts, markdown string) error
	StopStream(ctx context.Context, token, channel, ts string) error
}

// SlackPlatform is Slack's side of ChatPlatform.
type SlackPlatform struct {
	signingSecret []byte
	sender        SlackSender
	people        SlackPeople
	tokens        SlackTokens
}

// SlackTokens gives the bot token of a connected workspace, for what the
// platform sends to a person.
type SlackTokens interface {
	WorkspaceToken(ctx context.Context, workspaceID string) (string, error)
}

// SlackPlatformOption configures a SlackPlatform.
type SlackPlatformOption func(*SlackPlatform)

// WithSlackSender lets the platform post and edit messages. Without one it
// only takes requests in.
func WithSlackSender(sender SlackSender) SlackPlatformOption {
	return func(p *SlackPlatform) { p.sender = sender }
}

// WithSlackPeople lets the platform read who a person is and answer them, with
// the workspace's bot token looked up by workspace.
func WithSlackPeople(people SlackPeople, tokens SlackTokens) SlackPlatformOption {
	return func(p *SlackPlatform) { p.people, p.tokens = people, tokens }
}

// NewSlackPlatform returns the Slack platform. An empty signing secret
// authenticates nothing, and without a sender it only takes requests in.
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
	for _, batch := range inBatches(message.Fields, slackFieldsMax) {
		fields := make([]map[string]any, 0, len(batch))
		for _, field := range batch {
			fields = append(fields, plain(field.Name+"\n"+field.Value, slackFieldMax))
		}
		blocks = append(blocks, map[string]any{"type": "section", "fields": fields})
	}
	if len(message.Actions) > 0 {
		buttons := make([]map[string]any, 0, len(message.Actions))
		for _, action := range message.Actions {
			button := slackButton(action.Label)
			button["action_id"], button["value"] = action.ID, action.Value
			buttons = append(buttons, button)
		}
		blocks = append(blocks, map[string]any{"type": "actions", "elements": buttons})
	}
	if button := message.Button; button != nil {
		link := slackButton(button.Label)
		link["url"] = button.URL
		blocks = append(blocks, map[string]any{"type": "actions", "elements": []map[string]any{link}})
	}

	return slackclient.Message{Text: message.Heading, Blocks: blocks}
}

// slackButtonLabelMax is the most characters Slack shows on a button.
const slackButtonLabelMax = 75

// slackButton is a button with its label, to which the caller adds what the
// press does.
func slackButton(label string) map[string]any {
	return map[string]any{"type": "button", "text": map[string]any{"type": "plain_text", "text": truncateRunes(label, slackButtonLabelMax)}}
}

// inBatches splits items into batches of at most size, the most fields a
// section holds.
func inBatches[T any](items []T, size int) [][]T {
	var out [][]T
	for start := 0; start < len(items); start += size {
		out = append(out, items[start:min(len(items), start+size)])
	}

	return out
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
		Type        string `json:"type"`
		Subtype     string `json:"subtype"`
		ChannelType string `json:"channel_type"`
		Tab         string `json:"tab"`
		Channel     string `json:"channel"`
		TS          string `json:"ts"`
		ThreadTS    string `json:"thread_ts"`
		BotID       string `json:"bot_id"`
		Text        string `json:"text"`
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
	Channel struct {
		ID string `json:"id"`
	} `json:"channel"`
	Message struct {
		ThreadTS string `json:"thread_ts"`
	} `json:"message"`
	Actions []struct {
		ActionID string `json:"action_id"`
		Value    string `json:"value"`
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
				} else {
					delivery.ThreadAt = slackTime(thread)
				}
				delivery.Event, delivery.UserID, delivery.Channel, delivery.Thread = ChatEventMessage, user, event.Channel, thread
				delivery.Text = event.Text
			}
		}
	case "agent_session_stopped":
		if user := rawString(event.User); user != "" && event.Channel != "" && event.ThreadTS != "" {
			delivery.Event, delivery.UserID, delivery.Channel, delivery.Thread = ChatEventStopped, user, event.Channel, event.ThreadTS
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

// slackTime is the moment a message timestamp names, or zero for one that is
// not a timestamp.
func slackTime(ts string) time.Time {
	seconds, _, _ := strings.Cut(ts, ".")
	value, err := strconv.ParseInt(seconds, 10, 64)
	if err != nil {
		return time.Time{}
	}

	return time.Unix(value, 0)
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
		switch action.ActionID {
		case slackActionDisconnect:
			delivery.Event, delivery.UserID = ChatEventDisconnect, payload.User.ID
		case slackActionApprove, slackActionDecline:
			delivery.Event, delivery.UserID = ChatEventDecision, payload.User.ID
			delivery.Channel, delivery.Thread = payload.Channel.ID, payload.Message.ThreadTS
			delivery.ApprovalID, delivery.Approve = action.Value, action.ActionID == slackActionApprove
		}
	}

	return delivery, nil
}
