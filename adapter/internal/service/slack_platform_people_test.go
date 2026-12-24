package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	slackclient "github.com/percona/pds/adapter/internal/client/slack"
	"github.com/percona/pds/adapter/internal/service"
)

func event(body string) string {
	return `{"type":"event_callback","team_id":"T0ACME","api_app_id":"A0APP","event_id":"Ev1","event":` + body + `}`
}

func TestSlackPlatformReadsWhatAPersonDoes(t *testing.T) {
	platform := service.NewSlackPlatform(slackSigningSecret)
	base := service.ChatDelivery{WorkspaceID: "T0ACME", AppID: "A0APP", EventID: "Ev1"}
	with := func(kind service.ChatEventKind, user, channel, thread string) service.ChatDelivery {
		d := base
		d.Event, d.UserID, d.Channel, d.Thread = kind, user, channel, thread

		return d
	}

	withText := func(d service.ChatDelivery, text string, at time.Time) service.ChatDelivery {
		d.Text, d.ThreadAt = text, at

		return d
	}

	cases := map[string]struct {
		body string
		want service.ChatDelivery
	}{
		"a direct message starts its own thread": {
			event(`{"type":"message","channel_type":"im","user":"U1","channel":"D1","ts":"1700000000.000100","text":"how is orders-db?"}`),
			withText(with(service.ChatEventMessage, "U1", "D1", "1700000000.000100"), "how is orders-db?", time.Time{}),
		},
		"a reply stays in its thread": {
			event(`{"type":"message","channel_type":"im","user":"U1","channel":"D1","ts":"1700000009.000200","thread_ts":"1700000000.000100"}`),
			withText(with(service.ChatEventMessage, "U1", "D1", "1700000000.000100"), "", time.Unix(1700000000, 0)),
		},
		"a message in a channel": {
			event(`{"type":"message","channel_type":"channel","user":"U1","channel":"C1","ts":"1.1"}`), base,
		},
		"a bot's message": {
			event(`{"type":"message","channel_type":"im","user":"U1","bot_id":"B1","channel":"D1","ts":"1.1"}`), base,
		},
		"an edit": {
			event(`{"type":"message","subtype":"message_changed","channel_type":"im","channel":"D1","ts":"1.1"}`), base,
		},
		"the home view opened": {
			event(`{"type":"app_home_opened","user":"U1","tab":"home","channel":"D1"}`),
			with(service.ChatEventHomeOpened, "U1", "", ""),
		},
		"the stop button pressed on a reply": {
			event(`{"type":"agent_session_stopped","user":"U1","channel":"D1","thread_ts":"1700000000.000100"}`),
			with(service.ChatEventStopped, "U1", "D1", "1700000000.000100"),
		},
		"a stop that names no thread": {
			event(`{"type":"agent_session_stopped","user":"U1","channel":"D1"}`), base,
		},
		"the messages tab opened": {
			event(`{"type":"app_home_opened","user":"U1","tab":"messages","channel":"D1"}`), base,
		},
		"an account deactivated": {
			event(`{"type":"user_change","user":{"id":"U1","deleted":true}}`),
			with(service.ChatEventUserLeft, "U1", "", ""),
		},
		"an account changed": {
			event(`{"type":"user_change","user":{"id":"U1","deleted":false}}`), base,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := platform.Decode("application/json", []byte(c.body))

			require.NoError(t, err)
			got.ThreadAt = got.ThreadAt.UTC()
			c.want.ThreadAt = c.want.ThreadAt.UTC()
			assert.Equal(t, c.want, got)
		})
	}
}

func TestSlackPlatformReadsTheDisconnectButton(t *testing.T) {
	platform := service.NewSlackPlatform(slackSigningSecret)
	payload := `{"type":"block_actions","team":{"id":"T0ACME"},"api_app_id":"A0APP","user":{"id":"U1"},` +
		`"actions":[{"action_id":"pds_disconnect"}]}`

	got, err := platform.Decode("application/x-www-form-urlencoded", []byte(url.Values{"payload": {payload}}.Encode()))

	require.NoError(t, err)
	assert.Equal(t, service.ChatDelivery{
		WorkspaceID: "T0ACME", AppID: "A0APP", Event: service.ChatEventDisconnect, UserID: "U1",
	}, got)
}

func TestSlackPlatformIgnoresOtherButtons(t *testing.T) {
	platform := service.NewSlackPlatform(slackSigningSecret)
	payload := `{"type":"block_actions","team":{"id":"T0ACME"},"api_app_id":"A0APP","user":{"id":"U1"},"actions":[{"action_id":"open"}]}`

	got, err := platform.Decode("application/x-www-form-urlencoded", []byte(url.Values{"payload": {payload}}.Encode()))

	require.NoError(t, err)
	assert.Empty(t, got.Event)
}

type sentToSlack struct {
	method string
	token  string
	fields map[string]any
}

// fakeSlackMessenger records what the platform sends and answers from a fixed
// account.
type fakeSlackMessenger struct {
	mu   sync.Mutex
	sent []sentToSlack
	user slackclient.User
	err  error
}

func (f *fakeSlackMessenger) record(method, token string, fields map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.sent = append(f.sent, sentToSlack{method, token, fields})

	return f.err
}

func (f *fakeSlackMessenger) UserInfo(_ context.Context, token, workspaceID, userID string) (slackclient.User, error) {
	return f.user, f.record("users.info", token, map[string]any{"workspace": workspaceID, "user": userID})
}

func (f *fakeSlackMessenger) PostMessage(
	_ context.Context, token, channel, thread string, message slackclient.Message,
) (string, error) {
	return "1700000000.000200", f.record("chat.postMessage", token, map[string]any{
		"channel": channel, "thread": thread, "text": message.Text, "blocks": message.Blocks,
	})
}

func (f *fakeSlackMessenger) PostEphemeral(
	_ context.Context, token, channel, user, thread string, message slackclient.Message,
) error {
	return f.record("chat.postEphemeral", token, map[string]any{
		"channel": channel, "user": user, "thread": thread, "text": message.Text, "blocks": message.Blocks,
	})
}

func (f *fakeSlackMessenger) PublishHome(_ context.Context, token, userID string, view map[string]any) error {
	return f.record("views.publish", token, map[string]any{"user": userID, "view": view})
}

type fakeSlackTokens struct{ err error }

func (f fakeSlackTokens) WorkspaceToken(_ context.Context, workspaceID string) (string, error) {
	if f.err != nil {
		return "", f.err
	}

	return "xoxb-" + workspaceID, nil
}

func slackSender(t *testing.T) (*service.SlackPlatform, *fakeSlackMessenger) {
	t.Helper()

	messenger := &fakeSlackMessenger{user: slackclient.User{DisplayName: "ana", Email: "ana@example.com", Member: true}}

	return service.NewSlackPlatform(slackSigningSecret, service.WithSlackPeople(messenger, fakeSlackTokens{})), messenger
}

// asJSON is a value as Slack would receive it, so a test reads blocks the way
// Slack does.
func asJSON(t *testing.T, v any) map[string]any {
	t.Helper()

	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))

	return out
}

func TestSlackPlatformDescribesAPerson(t *testing.T) {
	platform, messenger := slackSender(t)

	got, err := platform.Person(t.Context(), "T0ACME", "U1")

	require.NoError(t, err)
	assert.Equal(t, service.ChatPerson{DisplayName: "ana", Email: "ana@example.com", Member: true}, got)
	assert.Equal(t, "xoxb-T0ACME", messenger.sent[0].token)
	assert.Equal(t, "T0ACME", messenger.sent[0].fields["workspace"])
}

func TestSlackPlatformOffersConnectAsAnEphemeralMessageWithAButton(t *testing.T) {
	platform, messenger := slackSender(t)
	to := service.ChatTarget{WorkspaceID: "T0ACME", UserID: "U1", Channel: "D1", Thread: "1.1"}

	require.NoError(t, platform.OfferConnect(t.Context(), to, "Connect your PDS account to use PDS here.", "https://pds.example/oauth/chat-link?request=abc"))

	require.Len(t, messenger.sent, 1)
	sent := messenger.sent[0]
	assert.Equal(t, "chat.postEphemeral", sent.method)
	assert.Equal(t, "D1", sent.fields["channel"])
	assert.Equal(t, "U1", sent.fields["user"], "only the person sees it")
	assert.Equal(t, "1.1", sent.fields["thread"])
	assert.Equal(t, "Connect your PDS account to use PDS here.", sent.fields["text"])

	blocks, err := json.Marshal(sent.fields["blocks"])
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"type":"section","text":{"type":"plain_text","text":"Connect your PDS account to use PDS here."}},
		{"type":"actions","elements":[{"type":"button","text":{"type":"plain_text","text":"Connect"},
			"url":"https://pds.example/oauth/chat-link?request=abc"}]}
	]`, string(blocks))
}

func TestSlackPlatformSaysOneMessageInTheThread(t *testing.T) {
	platform, messenger := slackSender(t)

	require.NoError(t, platform.Say(t.Context(), service.ChatTarget{WorkspaceID: "T0ACME", Channel: "D1", Thread: "1.1"}, "Connected as Ada, team payments. Ask again."))

	assert.Equal(t, []sentToSlack{{"chat.postMessage", "xoxb-T0ACME", map[string]any{
		"channel": "D1", "thread": "1.1", "text": "Connected as Ada, team payments. Ask again.",
		"blocks": []map[string]any(nil),
	}}}, messenger.sent)
}

func TestSlackPlatformHomeShowsWhoIsConnectedWithDisconnect(t *testing.T) {
	platform, messenger := slackSender(t)

	require.NoError(t, platform.ShowHome(t.Context(), "T0ACME", "U1", service.ChatHome{Linked: true, Username: "Ada <ops>", Team: "payments"}))

	view := asJSON(t, messenger.sent[0].fields["view"])
	assert.Equal(t, "home", view["type"])
	raw, err := json.Marshal(view["blocks"])
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"type":"section","text":{"type":"plain_text","text":"Connected as Ada <ops>, team payments"}},
		{"type":"actions","elements":[{"type":"button","text":{"type":"plain_text","text":"Disconnect"},"action_id":"pds_disconnect"}]}
	]`, string(raw))
}

func TestSlackPlatformHomeOffersConnectOrSaysWhyNot(t *testing.T) {
	platform, messenger := slackSender(t)

	require.NoError(t, platform.ShowHome(t.Context(), "T0ACME", "U1", service.ChatHome{ConnectURL: "https://pds.example/oauth/chat-link?request=abc", Notice: "Your PDS connection expired. Connect again."}))
	require.NoError(t, platform.ShowHome(t.Context(), "T0ACME", "U2", service.ChatHome{Notice: "Only members of this workspace can use PDS here."}))

	first, err := json.Marshal(asJSON(t, messenger.sent[0].fields["view"])["blocks"])
	require.NoError(t, err)
	assert.Contains(t, string(first), "Your PDS connection expired. Connect again.")
	assert.Contains(t, string(first), `"url":"https://pds.example/oauth/chat-link?request=abc"`)
	second, err := json.Marshal(asJSON(t, messenger.sent[1].fields["view"])["blocks"])
	require.NoError(t, err)
	assert.Contains(t, string(second), "Only members of this workspace can use PDS here.")
	assert.NotContains(t, string(second), `"button"`, "no button without a link")
}

func TestSlackPlatformReportsATokenItCannotGet(t *testing.T) {
	messenger := &fakeSlackMessenger{}
	platform := service.NewSlackPlatform(slackSigningSecret,
		service.WithSlackPeople(messenger, fakeSlackTokens{err: service.ErrSlackBroken}))

	_, err := platform.Person(t.Context(), "T0ACME", "U1")
	assert.ErrorIs(t, err, service.ErrSlackBroken)
	assert.ErrorIs(t, platform.Say(t.Context(), service.ChatTarget{WorkspaceID: "T0ACME"}, "hi"), service.ErrSlackBroken)
	assert.Empty(t, messenger.sent)
}

func TestSlackPlatformWithNoSenderCannotSend(t *testing.T) {
	platform := service.NewSlackPlatform(slackSigningSecret)

	assert.ErrorIs(t, platform.Say(t.Context(), service.ChatTarget{}, "hi"), service.ErrSlackUnavailable)
}

func TestSlackPlatformPassesSlacksRefusalOn(t *testing.T) {
	platform, messenger := slackSender(t)
	messenger.err = errors.Join(slackclient.ErrRefused)

	err := platform.Say(t.Context(), service.ChatTarget{WorkspaceID: "T0ACME"}, "hi")

	assert.ErrorIs(t, err, slackclient.ErrRefused)
}

func (f *fakeSlackMessenger) SetThreadStatus(_ context.Context, token, channel, thread, status string) error {
	return f.record("assistant.threads.setStatus", token, map[string]any{"channel": channel, "thread": thread, "status": status})
}

func (f *fakeSlackMessenger) StartStream(_ context.Context, token, channel, thread, workspaceID, userID string) (string, error) {
	return "1700000001.000300", f.record("chat.startStream", token, map[string]any{
		"channel": channel, "thread": thread, "workspace": workspaceID, "user": userID,
	})
}

func (f *fakeSlackMessenger) AppendStream(_ context.Context, token, channel, ts, markdown string) error {
	return f.record("chat.appendStream", token, map[string]any{"channel": channel, "ts": ts, "markdown": markdown})
}

func (f *fakeSlackMessenger) StopStream(_ context.Context, token, channel, ts string) error {
	return f.record("chat.stopStream", token, map[string]any{"channel": channel, "ts": ts})
}

func TestSlackPlatformReadsWhatAPersonWroteAndWhenTheirThreadBegan(t *testing.T) {
	platform := service.NewSlackPlatform(slackSigningSecret)
	body := event(`{"type":"message","channel_type":"im","channel":"D1","user":"U1","ts":"1700000100.000200","thread_ts":"1700000000.000100","text":"how is orders-dev?"}`)

	got, err := platform.Decode("application/json", []byte(body))

	require.NoError(t, err)
	assert.Equal(t, "how is orders-dev?", got.Text)
	assert.Equal(t, "1700000000.000100", got.Thread)
	assert.Equal(t, time.Unix(1700000000, 0).UTC(), got.ThreadAt.UTC())
}

func TestATopLevelMessageHasNoThreadYet(t *testing.T) {
	platform := service.NewSlackPlatform(slackSigningSecret)
	body := event(`{"type":"message","channel_type":"im","channel":"D1","user":"U1","ts":"1700000100.000200","text":"hi"}`)

	got, err := platform.Decode("application/json", []byte(body))

	require.NoError(t, err)
	assert.Equal(t, "1700000100.000200", got.Thread, "the answer goes in a thread under it")
	assert.True(t, got.ThreadAt.IsZero())
}

func TestSlackPlatformSetsTheStatusLineOfTheThread(t *testing.T) {
	platform, messenger := slackSender(t)
	to := service.ChatTarget{WorkspaceID: "T0ACME", UserID: "U1", Channel: "D1", Thread: "1.1"}

	require.NoError(t, platform.SetStatus(t.Context(), to, "Reading metrics for orders-db"))

	require.Len(t, messenger.sent, 1)
	assert.Equal(t, "assistant.threads.setStatus", messenger.sent[0].method)
	assert.Equal(t, map[string]any{"channel": "D1", "thread": "1.1", "status": "Reading metrics for orders-db"}, messenger.sent[0].fields)
}

func TestSlackPlatformStreamsTextIntoOneMessageAndEscapesWhatSlackWouldParse(t *testing.T) {
	platform, messenger := slackSender(t)
	to := service.ChatTarget{WorkspaceID: "T0ACME", UserID: "U1", Channel: "D1", Thread: "1.1"}

	stream, err := platform.OpenStream(t.Context(), to)
	require.NoError(t, err)
	require.NoError(t, stream.Append(t.Context(), "ping <@U2> & <!here> "))
	require.NoError(t, stream.Stop(t.Context()))

	var methods []string
	for _, sent := range messenger.sent {
		methods = append(methods, sent.method)
	}
	assert.Equal(t, []string{"chat.startStream", "chat.appendStream", "chat.stopStream"}, methods)
	assert.Equal(t, map[string]any{"channel": "D1", "thread": "1.1", "workspace": "T0ACME", "user": "U1"}, messenger.sent[0].fields)
	assert.Equal(t, "ping &lt;@U2&gt; &amp; &lt;!here&gt; ", messenger.sent[1].fields["markdown"])
	assert.Equal(t, "1700000001.000300", messenger.sent[2].fields["ts"])
}

func TestAPlanWithoutTheAgentExperienceIsReportedAsThat(t *testing.T) {
	platform, messenger := slackSender(t)
	messenger.err = slackclient.ErrNoAgentExperience
	to := service.ChatTarget{WorkspaceID: "T0ACME", UserID: "U1", Channel: "D1", Thread: "1.1"}

	assert.ErrorIs(t, platform.SetStatus(t.Context(), to, "Thinking"), service.ErrChatNoAgentExperience)
	_, err := platform.OpenStream(t.Context(), to)
	assert.ErrorIs(t, err, service.ErrChatNoAgentExperience)
}

func TestSlackPlatformEndsAStreamAnEarlierProcessOpenedFromItsRef(t *testing.T) {
	platform, messenger := slackSender(t)
	to := service.ChatTarget{WorkspaceID: "T0ACME", UserID: "U1", Channel: "D1", Thread: "1.1"}
	opened, err := platform.OpenStream(t.Context(), to)
	require.NoError(t, err)

	resumed, err := platform.ResumeStream(t.Context(), opened.Ref())
	require.NoError(t, err)
	require.NoError(t, resumed.Append(t.Context(), "interrupted"))
	require.NoError(t, resumed.Stop(t.Context()))

	last := messenger.sent[len(messenger.sent)-1]
	assert.Equal(t, "chat.stopStream", last.method)
	assert.Equal(t, "1700000001.000300", last.fields["ts"])
	assert.Equal(t, "D1", last.fields["channel"])
	_, err = platform.ResumeStream(t.Context(), "not-a-ref")
	assert.Error(t, err)
}
