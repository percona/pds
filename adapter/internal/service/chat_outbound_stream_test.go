package service_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/service"
)

// pieceStream records what a platform stream was asked to show.
type pieceStream struct {
	pieces  []string
	stopped bool
}

func (s *pieceStream) Append(_ context.Context, text string) error {
	s.pieces = append(s.pieces, text)

	return nil
}

func (s *pieceStream) Stop(context.Context) error { s.stopped = true; return nil }
func (*pieceStream) Ref() string                  { return "ref" }

type streamingPlatform struct {
	service.ChatPlatform
	stream *pieceStream
}

func (p *streamingPlatform) OpenStream(context.Context, service.ChatTarget) (service.ChatStream, error) {
	return p.stream, nil
}

// streamed feeds pieces through the filter and returns everything that left.
func streamed(t *testing.T, pieces ...string) string {
	t.Helper()
	platform := &streamingPlatform{stream: &pieceStream{}}
	out := service.NewChatOutbound(platform, publicURL)
	stream, err := out.OpenStream(t.Context(), service.ChatTarget{})
	require.NoError(t, err)
	for _, piece := range pieces {
		require.NoError(t, stream.Append(t.Context(), piece))
	}
	require.NoError(t, stream.Stop(t.Context()))
	assert.True(t, platform.stream.stopped)

	return strings.Join(platform.stream.pieces, "")
}

func TestStreamedPiecesCannotSplitABroadcastPastTheFilter(t *testing.T) {
	got := streamed(t, "hello <!", "channel", "> and <!subteam^S1 ", "ops> done")

	assert.NotContains(t, got, "<!")
	assert.NotContains(t, got, "channel>")
	assert.NotContains(t, got, "subteam")
	assert.Contains(t, got, "hello")
	assert.Contains(t, got, "done")
}

func TestStreamedPiecesCannotSplitAForeignLink(t *testing.T) {
	got := streamed(t, "see https", "://", "evil.example/?d=secret now")

	assert.NotContains(t, got, "https://")
	assert.Contains(t, got, "evil.example/?d=secret now")
}

func TestStreamedPiecesCannotSplitACredential(t *testing.T) {
	got := streamed(t, "-----BEGIN PRIVATE ", "KEY-----\nabc\n", "-----END PRIVATE KEY-----\nok")

	assert.NotContains(t, got, "abc")
	assert.Contains(t, got, "ok")
}

func TestStreamedMarkdownLinkToAForeignHostKeepsOnlyItsLabel(t *testing.T) {
	got := streamed(t, "[open the ", "docs](https://evil.example/x) and [here](evil.example) ![i](https://evil.example/p.png)")

	assert.NotContains(t, got, "](")
	assert.NotContains(t, got, "https://evil")
	assert.Contains(t, got, "open the docs")
}

func TestStreamedLinkToTheControlPlaneIsKept(t *testing.T) {
	got := streamed(t, "[the database](https://pds.example/data", "bases/prod) is up")

	assert.Contains(t, got, "[the database](https://pds.example/databases/prod) is up")
}

func TestOutboundDropsMentionsAndSchemesThatAreNotLinksToUs(t *testing.T) {
	platform := &recordingPlatform{}
	out := service.NewChatOutbound(platform, publicURL)

	_, err := out.Post(t.Context(), "xoxb-bot", "C0AAAA1", service.ChatCard{
		Text: "hi <@U0123ABC> open slack://channel?id=C1 or mailto:a@evil.example or [x](evil.example)",
	})

	require.NoError(t, err)
	text := platform.sent[0].Card.Text
	assert.NotContains(t, text, "<@")
	assert.NotContains(t, text, "slack://")
	assert.NotContains(t, text, "mailto:")
	assert.NotContains(t, text, "](")
}
