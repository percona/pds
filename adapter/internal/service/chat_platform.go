package service

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// ChatPlatform is what the core of the chat integration needs from a chat
// platform: to take a request in, whether it really came from the platform and
// what it says, and to put a message out. The core owns everything else,
// including dropping repeated event ids, checking the sender against a
// connection, and filtering what leaves.
type ChatPlatform interface {
	// Authenticate says whether the request is the platform's and is fresh. It
	// runs on the raw body before anything is parsed. A failure wraps
	// ErrChatRefused.
	Authenticate(header http.Header, body []byte, now time.Time) error
	// Decode turns an authenticated body into a ChatDelivery. A body it cannot
	// read wraps ErrChatRefused.
	Decode(contentType string, body []byte) (ChatDelivery, error)
	// Post puts a message in a channel and returns the reference to edit and
	// reply to it by. Previews are off and the text is never read for mentions
	// or links.
	Post(ctx context.Context, token, channel string, message ChatCard) (string, error)
	// Update replaces a message Post returned the reference of.
	Update(ctx context.Context, token, channel, ref string, message ChatCard) error
	// Reply adds a line of text in the thread of a message.
	Reply(ctx context.Context, token, channel, ref, text string) error
}

// ChatCard is a message in the words every platform shares: a heading, a
// line of text, labelled fields and one link button.
type ChatCard struct {
	Heading string
	Text    string
	Fields  []ChatField
	// Button is nil when the message has no next step.
	Button *ChatButton
}

// ChatField is one labelled fact of a message.
type ChatField struct {
	Name  string
	Value string
}

// ChatButton is a button that opens a link.
type ChatButton struct {
	Label string
	URL   string
}

// ChatEventKind is what the core does about an event.
type ChatEventKind string

// ChatEventUninstalled means the platform withdrew the app from a workspace.
const ChatEventUninstalled ChatEventKind = "uninstalled"

// ChatDelivery is one authenticated request, normalized by the platform.
type ChatDelivery struct {
	// Challenge is set for the platform's check of the endpoint, and is the
	// answer to give back. Nothing else is set then.
	Challenge string
	// WorkspaceID and AppID name the workspace and the app the platform says
	// this is for.
	WorkspaceID string
	AppID       string
	// EventID is the platform's id for the event, empty when it sends none.
	EventID string
	// Event is empty for a delivery the core takes no action on.
	Event ChatEventKind
}

// ErrChatRefused means a request failed a check. It carries no detail a caller
// could use to find out which check, only a reason fit for a log line.
var ErrChatRefused = errors.New("the chat request was refused")

// chatRefusal is ErrChatRefused with the reason it is logged under.
type chatRefusal struct{ reason string }

func (r chatRefusal) Error() string { return "the chat request was refused: " + r.reason }

func (r chatRefusal) Is(target error) bool { return target == ErrChatRefused }

func refuseChat(reason string) error { return chatRefusal{reason: reason} }

// ChatRefusalReason returns the short log reason of a refusal, or "" for any
// other error.
func ChatRefusalReason(err error) string {
	var refusal chatRefusal
	if errors.As(err, &refusal) {
		return refusal.reason
	}

	return ""
}
