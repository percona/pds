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
	// Person says who a chat account is, as the platform knows them.
	Person(ctx context.Context, workspaceID, userID string) (ChatPerson, error)
	// OfferConnect shows a person text with a Connect button for link, or, where
	// the platform cannot show one, a message only they see that carries it.
	OfferConnect(ctx context.Context, to ChatTarget, text, link string) error
	// Say posts one message where the person asked.
	Say(ctx context.Context, to ChatTarget, text string) error
	// ShowHome replaces the person's home view of the app.
	ShowHome(ctx context.Context, workspaceID, userID string, home ChatHome) error
	// Post puts a message in a channel and returns the reference to edit and
	// reply to it by. Previews are off and the text is never read for mentions
	// or links.
	Post(ctx context.Context, token, channel string, message ChatCard) (string, error)
	// Update replaces a message Post returned the reference of.
	Update(ctx context.Context, token, channel, ref string, message ChatCard) error
	// Show posts facts in the thread the person asked in.
	Show(ctx context.Context, to ChatTarget, facts ChatFacts) error
	// Reply adds a line of text in the thread of a message.
	Reply(ctx context.Context, token, channel, ref, text string) error
	// PostCard puts a message in the conversation a person started and returns
	// the reference to edit it by.
	PostCard(ctx context.Context, to ChatTarget, message ChatCard) (string, error)
	// UpdateCard replaces a message PostCard returned the reference of, in the
	// conversation it was posted to.
	UpdateCard(ctx context.Context, to ChatTarget, ref string, message ChatCard) error
	// Whisper posts a line only the person sees, in their conversation.
	Whisper(ctx context.Context, to ChatTarget, text string) error
	// SetStatus shows a status line in the conversation while the answer is
	// being worked out. The platform clears it when the answer arrives. A
	// platform without the experience wraps ErrChatNoAgentExperience.
	SetStatus(ctx context.Context, to ChatTarget, status string) error
	// OpenStream starts one message in the conversation that text is added to
	// as it is written. A platform without the experience wraps
	// ErrChatNoAgentExperience.
	OpenStream(ctx context.Context, to ChatTarget) (ChatStream, error)
	// ResumeStream returns the message a ChatStream's Ref named, which a process
	// that restarted can still add to and end.
	ResumeStream(ctx context.Context, ref string) (ChatStream, error)
}

// ChatStream is one message whose text arrives in pieces.
type ChatStream interface {
	// Append adds text to the end of the message. The platform shows it as
	// plain text: nothing in it becomes a mention, a link or formatting.
	Append(ctx context.Context, text string) error
	// Stop ends the message.
	Stop(ctx context.Context) error
	// Ref names the message so ResumeStream can find it again.
	Ref() string
}

// ErrChatNoAgentExperience means the workspace's plan does not let the app
// answer in conversations.
var ErrChatNoAgentExperience = errors.New("the chat workspace has no agent experience")

// ChatTarget is where a message goes: to one person, in the conversation they
// started.
type ChatTarget struct {
	WorkspaceID string
	UserID      string
	Channel     string
	// Thread is the conversation the message belongs to, empty for none.
	Thread string
}

// ChatPerson is a chat account as the platform describes it.
type ChatPerson struct {
	DisplayName string
	// Email is empty when the platform does not tell it.
	Email string
	// Member is true for a full member of the workspace, and false for a guest,
	// an external user from another workspace, a bot or a deleted account.
	Member bool
}

// ChatHome is what the app's home view shows a person.
type ChatHome struct {
	Linked   bool
	Username string
	Team     string
	// ConnectURL opens the consent page, set for a person who is not linked and
	// may link.
	ConnectURL string
	// Notice is a sentence about why the person cannot link or must link again.
	Notice string
}

// ChatCard is a message in the words every platform shares: a heading, a
// line of text, labelled fields and one link button.
type ChatCard struct {
	Heading string
	Text    string
	Fields  []ChatField
	// Button is nil when the message has no next step.
	Button *ChatButton
	// Actions are buttons the platform sends back when they are pressed.
	Actions []ChatCardAction
}

// The ids of the approval buttons, which come back with a press.
const (
	slackActionApprove = "pds_approve"
	slackActionDecline = "pds_decline"
)

// ChatCardAction is a button whose press comes back to the control plane. ID says
// which button it is and Value carries what it is about.
type ChatCardAction struct {
	ID    string
	Label string
	Value string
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

// ChatEventDecision means a person pressed Approve or Reject on a card.
const ChatEventDecision ChatEventKind = "decision"

// What a person does in the app: write to it, open its home view, press
// Disconnect there, or leave the workspace.
const (
	ChatEventMessage    ChatEventKind = "message"
	ChatEventHomeOpened ChatEventKind = "home_opened"
	ChatEventDisconnect ChatEventKind = "disconnect"
	ChatEventUserLeft   ChatEventKind = "user_left"
	// ChatEventStopped is the person pressing the platform's stop button on a
	// reply that is being written.
	ChatEventStopped ChatEventKind = "stopped"
)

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
	// UserID is the chat account the event is about, and Channel and Thread are
	// where it happened. Thread is the conversation a message belongs to.
	UserID  string
	Channel string
	Thread  string
	// Text is what a message says.
	Text string
	// ApprovalID and Approve say which card a decision is about and what it
	// answered.
	ApprovalID string
	Approve    bool
	// ThreadAt is when the thread a message was written in began, and zero for
	// a message that starts one.
	ThreadAt time.Time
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

// ChatFacts is a message of facts the control plane built, in the words every
// platform shares: text, groups of labelled fields, a context line and buttons.
// A value marks its inline code with backticks and holds no other markup; each
// platform shows it its own way.
type ChatFacts struct {
	Text    string
	Groups  []ChatFieldGroup
	Context string
	Buttons []ChatFactButton
}

// ChatFieldGroup is labelled fields shown together under an optional title. A
// platform that shows fewer fields at once splits a long group.
type ChatFieldGroup struct {
	Title  string
	Fields []ChatField
}

// ChatFactButton is a button that either opens a link into the control plane or
// answers an approval. A button with an ApprovalID is the decision, to approve
// when Approve is set and to decline otherwise.
type ChatFactButton struct {
	Label      string
	URL        string
	ApprovalID string
	Approve    bool
}

// maxChatGroupFields is how many fields one group holds.
const maxChatGroupFields = 10
