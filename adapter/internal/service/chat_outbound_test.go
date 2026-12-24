package service_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/service"
)

// A sentChat is one call a platform was asked to make.
type sentChat struct {
	Op, Token, Channel, Ref string
	Card                    service.ChatCard
	Text                    string
}

// recordingPlatform is a ChatPlatform that remembers what was put out and
// numbers the messages it posts.
type recordingPlatform struct {
	// ChatPlatform is left nil: the outbound side never calls what a person's
	// conversation needs, and a call that did would panic.
	service.ChatPlatform
	sent    []sentChat
	postErr error
}

func (*recordingPlatform) Authenticate(http.Header, []byte, time.Time) error { return nil }

func (*recordingPlatform) Decode(string, []byte) (service.ChatDelivery, error) {
	return service.ChatDelivery{}, nil
}

func (p *recordingPlatform) Post(_ context.Context, token, channel string, card service.ChatCard) (string, error) {
	if p.postErr != nil {
		return "", p.postErr
	}
	ref := "ts-" + strconv.Itoa(len(p.sent)+1)
	p.sent = append(p.sent, sentChat{Op: "post", Token: token, Channel: channel, Ref: ref, Card: card})

	return ref, nil
}

func (p *recordingPlatform) Update(_ context.Context, token, channel, ref string, card service.ChatCard) error {
	p.sent = append(p.sent, sentChat{Op: "update", Token: token, Channel: channel, Ref: ref, Card: card})

	return nil
}

func (p *recordingPlatform) Reply(_ context.Context, token, channel, ref, text string) error {
	p.sent = append(p.sent, sentChat{Op: "reply", Token: token, Channel: channel, Ref: ref, Text: text})

	return nil
}

func (p *recordingPlatform) ops() []string {
	var out []string
	for _, s := range p.sent {
		out = append(out, s.Op)
	}

	return out
}

const publicURL = "https://pds.example"

func TestOutboundRedactsACredentialInEveryPartOfTheMessage(t *testing.T) {
	platform := &recordingPlatform{}
	out := service.NewChatOutbound(platform, publicURL)

	_, err := out.Post(t.Context(), "xoxb-bot", "C0AAAA1", service.ChatCard{
		Heading: "Critical: password: hunter2-heading",
		Text:    "dial mysql://root:hunter2-text@db.internal:3306/app failed",
		Fields:  []service.ChatField{{Name: "Database", Value: "Authorization: Bearer abcdefghijklmnop1234"}},
	})

	require.NoError(t, err)
	sent := platform.sent[0].Card
	assert.NotContains(t, sent.Heading, "hunter2")
	assert.NotContains(t, sent.Text, "hunter2")
	assert.NotContains(t, sent.Fields[0].Value, "abcdefghijklmnop1234")
}

func TestOutboundFiltersAnEditAndAReplyToo(t *testing.T) {
	platform := &recordingPlatform{}
	out := service.NewChatOutbound(platform, publicURL)

	require.NoError(t, out.Update(t.Context(), "xoxb-bot", "C0AAAA1", "ts-1", service.ChatCard{Text: "password: hunter2-edit"}))
	require.NoError(t, out.Reply(t.Context(), "xoxb-bot", "C0AAAA1", "ts-1", "password: hunter2-reply @here"))

	assert.NotContains(t, platform.sent[0].Card.Text, "hunter2")
	assert.NotContains(t, platform.sent[1].Text, "hunter2")
	assert.NotContains(t, platform.sent[1].Text, "@here")
}

func TestOutboundKeepsALinkToTheControlPlaneAndNoOther(t *testing.T) {
	platform := &recordingPlatform{}
	out := service.NewChatOutbound(platform, publicURL)

	_, err := out.Post(t.Context(), "xoxb-bot", "C0AAAA1", service.ChatCard{
		Text:   "see https://pds.example/databases/prod/ns.db and https://evil.example/phish?x=1",
		Button: &service.ChatButton{Label: "Open database", URL: "https://pds.example/databases/prod/ns.db"},
	})

	require.NoError(t, err)
	card := platform.sent[0].Card
	assert.Contains(t, card.Text, "https://pds.example/databases/prod/ns.db")
	assert.NotContains(t, card.Text, "https://evil.example", "a foreign address is no longer a link")
	assert.Contains(t, card.Text, "evil.example/phish?x=1", "but the person can still read it")
	require.NotNil(t, card.Button)
	assert.Equal(t, "https://pds.example/databases/prod/ns.db", card.Button.URL)
}

func TestOutboundDropsAButtonThatLeavesTheControlPlane(t *testing.T) {
	for name, url := range map[string]string{
		"another host":             "https://evil.example/x",
		"a lookalike host":         "https://pds.example.evil.example/x",
		"userinfo before the host": "https://pds.example@evil.example/x",
		"a script":                 "javascript:alert(1)",
	} {
		t.Run(name, func(t *testing.T) {
			platform := &recordingPlatform{}
			out := service.NewChatOutbound(platform, publicURL)

			_, err := out.Post(t.Context(), "xoxb-bot", "C0AAAA1", service.ChatCard{Heading: "h", Button: &service.ChatButton{Label: "Go", URL: url}})

			require.NoError(t, err)
			assert.Nil(t, platform.sent[0].Card.Button)
		})
	}
}

func TestOutboundNeverMentionsEveryone(t *testing.T) {
	platform := &recordingPlatform{}
	out := service.NewChatOutbound(platform, publicURL)

	_, err := out.Post(t.Context(), "xoxb-bot", "C0AAAA1", service.ChatCard{
		Heading: "@channel now",
		Text:    "ping @here and @everyone and <!here> and <!channel|channel>",
		Fields:  []service.ChatField{{Name: "Database", Value: "@here"}},
	})

	require.NoError(t, err)
	card := platform.sent[0].Card
	all := card.Heading + card.Text + card.Fields[0].Value
	for _, word := range []string{"@here", "@channel", "@everyone", "<!"} {
		assert.NotContains(t, all, word)
	}
}

func TestOutboundPassesThePostFailureOn(t *testing.T) {
	platform := &recordingPlatform{postErr: assert.AnError}

	_, err := service.NewChatOutbound(platform, publicURL).Post(t.Context(), "xoxb-bot", "C0AAAA1", service.ChatCard{Heading: "h"})

	require.ErrorIs(t, err, assert.AnError)
}

func TestWhatIsSaidToAPersonPassesTheSameFilter(t *testing.T) {
	platform := &fakeChatPlatform{}
	out := service.NewChatOutbound(platform, "https://pds.example")
	to := service.ChatTarget{WorkspaceID: "T0ACME", UserID: "U1", Channel: "D1", Thread: "1.1"}
	hostile := "Bearer abcdefghijklmnop1234567890 <!channel> see https://evil.example/x"

	require.NoError(t, out.Say(t.Context(), to, hostile))
	require.NoError(t, out.OfferConnect(t.Context(), to, hostile, "https://pds.example/oauth/chat-link?request=abc"))
	require.NoError(t, out.ShowHome(t.Context(), "T0ACME", "U1", service.ChatHome{Linked: true, Username: hostile, Team: hostile, Notice: hostile}))

	offers, says, homes := platform.sent()
	require.Len(t, says, 1)
	require.Len(t, offers, 1)
	require.Len(t, homes, 1)
	for _, text := range []string{says[0].text, offers[0].text, homes[0].home.Username, homes[0].home.Team, homes[0].home.Notice} {
		assert.NotContains(t, text, "abcdefghijklmnop1234567890")
		assert.NotContains(t, text, "<!channel>")
		assert.NotContains(t, text, "https://evil.example")
	}
	assert.Equal(t, "https://pds.example/oauth/chat-link?request=abc", offers[0].link, "the control plane's own link is kept")
}
