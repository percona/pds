package service_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	slackclient "github.com/percona/pds/adapter/internal/client/slack"
	"github.com/percona/pds/adapter/internal/service"
)

type sentSlackMessage struct {
	token, channel, ts, thread string
	message                    slackclient.Message
}

type fakeSlackSender struct {
	posted  []sentSlackMessage
	updated []sentSlackMessage
	err     error
}

func (f *fakeSlackSender) PostMessage(_ context.Context, token, channel, thread string, m slackclient.Message) (string, error) {
	f.posted = append(f.posted, sentSlackMessage{token: token, channel: channel, thread: thread, message: m})

	return "1700000000.000100", f.err
}

func (f *fakeSlackSender) UpdateMessage(_ context.Context, token, channel, ts string, m slackclient.Message) error {
	f.updated = append(f.updated, sentSlackMessage{token: token, channel: channel, ts: ts, message: m})

	return f.err
}

func TestSlackPlatformPostsAMessageAsPlainTextBlocks(t *testing.T) {
	sender := &fakeSlackSender{}
	platform := service.NewSlackPlatform(slackSigningSecret, service.WithSlackSender(sender))

	ref, err := platform.Post(t.Context(), "xoxb-bot", "C0AAAA1", service.ChatCard{
		Heading: "🔴 Critical: Database node is down",
		Text:    "The node a stopped reporting.",
		Fields:  []service.ChatField{{Name: "Database", Value: "orders"}, {Name: "Team", Value: "payments"}},
		Button:  &service.ChatButton{Label: "View environment", URL: "https://pds.example/environments/prod"},
	})

	require.NoError(t, err)
	assert.Equal(t, "1700000000.000100", ref)
	require.Len(t, sender.posted, 1)
	sent := sender.posted[0]
	assert.Equal(t, "xoxb-bot", sent.token)
	assert.Equal(t, "C0AAAA1", sent.channel)
	assert.Empty(t, sent.thread)
	assert.Equal(t, "🔴 Critical: Database node is down", sent.message.Text)

	require.Len(t, sent.message.Blocks, 4)
	assert.Equal(t, "header", sent.message.Blocks[0]["type"])
	assert.Equal(t, map[string]any{"type": "plain_text", "text": "🔴 Critical: Database node is down", "emoji": true}, sent.message.Blocks[0]["text"])
	assert.Equal(t, "section", sent.message.Blocks[1]["type"])
	assert.Equal(t, map[string]any{"type": "plain_text", "text": "The node a stopped reporting."}, sent.message.Blocks[1]["text"])
	assert.Equal(t, []map[string]any{
		{"type": "plain_text", "text": "Database\norders"},
		{"type": "plain_text", "text": "Team\npayments"},
	}, sent.message.Blocks[2]["fields"])
	assert.Equal(t, "actions", sent.message.Blocks[3]["type"])
	assert.Equal(t, []map[string]any{{
		"type": "button", "text": map[string]any{"type": "plain_text", "text": "View environment"}, "url": "https://pds.example/environments/prod",
	}}, sent.message.Blocks[3]["elements"])
}

func TestSlackPlatformLeavesOutABlockThatHasNothingToSay(t *testing.T) {
	sender := &fakeSlackSender{}
	platform := service.NewSlackPlatform(slackSigningSecret, service.WithSlackSender(sender))

	_, err := platform.Post(t.Context(), "xoxb-bot", "C0AAAA1", service.ChatCard{Heading: "✅ done"})

	require.NoError(t, err)
	assert.Len(t, sender.posted[0].message.Blocks, 1)
}

func TestSlackPlatformUpdatesTheMessageByItsReference(t *testing.T) {
	sender := &fakeSlackSender{}
	platform := service.NewSlackPlatform(slackSigningSecret, service.WithSlackSender(sender))

	err := platform.Update(t.Context(), "xoxb-bot", "C0AAAA1", "1700000000.000100", service.ChatCard{Heading: "✅ Resolved"})

	require.NoError(t, err)
	require.Len(t, sender.updated, 1)
	assert.Equal(t, "1700000000.000100", sender.updated[0].ts)
	assert.Equal(t, "C0AAAA1", sender.updated[0].channel)
}

func TestSlackPlatformRepliesInTheThreadOfTheMessage(t *testing.T) {
	sender := &fakeSlackSender{}
	platform := service.NewSlackPlatform(slackSigningSecret, service.WithSlackSender(sender))

	require.NoError(t, platform.Reply(t.Context(), "xoxb-bot", "C0AAAA1", "1699999999.000001", "Resolved after 10 min."))

	require.Len(t, sender.posted, 1)
	assert.Equal(t, "1699999999.000001", sender.posted[0].thread)
	assert.Equal(t, "Resolved after 10 min.", sender.posted[0].message.Text)
}

func TestSlackPlatformWithoutASenderCannotPost(t *testing.T) {
	_, err := service.NewSlackPlatform(slackSigningSecret).Post(t.Context(), "xoxb-bot", "C0AAAA1", service.ChatCard{Heading: "hello"})

	require.Error(t, err)
}

// The inbound fake only takes requests in. It has no message to put out.
func (*fakeChatPlatform) Post(context.Context, string, string, service.ChatCard) (string, error) {
	return "", nil
}

func (*fakeChatPlatform) Update(context.Context, string, string, string, service.ChatCard) error {
	return nil
}

func (*fakeChatPlatform) Reply(context.Context, string, string, string, string) error { return nil }

func TestSlackPlatformShowsActionsAsButtonsThatComeBackWithTheirValue(t *testing.T) {
	sender := &fakeSlackSender{}
	platform := service.NewSlackPlatform(slackSigningSecret, service.WithSlackSender(sender))
	var fields []service.ChatField
	for i := range 12 {
		fields = append(fields, service.ChatField{Name: "Setting", Value: string(rune('a' + i))})
	}

	_, err := platform.Post(t.Context(), "xoxb-bot", "D0ANA", service.ChatCard{
		Heading: "Scale a database", Fields: fields,
		Actions: []service.ChatCardAction{{ID: "pds_approve", Label: "Approve", Value: "abc"}, {ID: "pds_decline", Label: "Reject", Value: "abc"}},
	})

	require.NoError(t, err)
	blocks := sender.posted[0].message.Blocks
	require.Len(t, blocks, 4, "a header, twelve fields in two sections, and the buttons")
	assert.Len(t, blocks[1]["fields"], 10)
	assert.Len(t, blocks[2]["fields"], 2)
	assert.Equal(t, []map[string]any{
		{"type": "button", "text": map[string]any{"type": "plain_text", "text": "Approve"}, "action_id": "pds_approve", "value": "abc"},
		{"type": "button", "text": map[string]any{"type": "plain_text", "text": "Reject"}, "action_id": "pds_decline", "value": "abc"},
	}, blocks[3]["elements"])
}
