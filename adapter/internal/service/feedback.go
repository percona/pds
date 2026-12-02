package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/log"
	"github.com/percona/pds/adapter/internal/store"
)

const (
	// MaxFeedbackMessage is the longest message, in characters, one email
	// carries. It is about a page of text.
	MaxFeedbackMessage = 5000
	// FeedbackPerHour is how many messages one person may send in any hour.
	FeedbackPerHour = 5

	feedbackWindow     = time.Hour
	feedbackMaxSenders = 10000
	maxFeedbackPage    = 200
	noFeedbackEmail    = "none on this account, so a reply cannot reach them"
)

// feedbackPage is a console path: what the browser's router names. Anything
// else, such as a full URL, is not something the console sent.
var feedbackPage = regexp.MustCompile(`^/[A-Za-z0-9/_.~%-]*$`)

var (
	// ErrFeedbackUnavailable means this control plane has no email configured.
	ErrFeedbackUnavailable = errors.New("feedback email is not configured")
	// ErrFeedbackSignedOut means the request carries no User to send for.
	ErrFeedbackSignedOut = errors.New("feedback needs a signed in person")
	// ErrFeedbackEmpty means the message is blank.
	ErrFeedbackEmpty = errors.New("feedback has no message")
	// ErrFeedbackTooLong means the message is over MaxFeedbackMessage.
	ErrFeedbackTooLong = errors.New("feedback message is too long")
	// ErrFeedbackRateLimited means the person sent FeedbackPerHour already.
	ErrFeedbackRateLimited = errors.New("too much feedback from one person")
	// ErrFeedbackNotSent means the mailer refused or failed.
	ErrFeedbackNotSent = errors.New("feedback email was not sent")
)

// FeedbackMembers reads the Users of an Organization. *store.LazyIdentity is one.
type FeedbackMembers interface {
	Members(ctx context.Context, organizationID uint) ([]store.Member, error)
}

// FeedbackDraft is what the console sends: the message and the page it was
// written on.
type FeedbackDraft struct {
	Message string
	Page    string
}

// FeedbackOption configures Feedback.
type FeedbackOption func(*Feedback)

// WithFeedbackMailer emails feedback from an address. Without it nothing is
// sent and the console offers the address to write to instead.
func WithFeedbackMailer(mailer Mailer, from string) FeedbackOption {
	return func(f *Feedback) { f.mailer, f.from = mailer, from }
}

// WithFeedbackClock sets the clock the per person limit reads.
func WithFeedbackClock(now func() time.Time) FeedbackOption {
	return func(f *Feedback) { f.now = now }
}

// Feedback emails what a signed in person writes to the PDS team. The person
// is read from the request's scope, never from the body, and their email
// becomes Reply-To so the team can answer them directly.
type Feedback struct {
	to      string
	from    string
	mailer  Mailer
	members FeedbackMembers
	now     func() time.Time
	senders *rateLimiter
}

// NewFeedback returns feedback addressed to to.
func NewFeedback(to string, members FeedbackMembers, opts ...FeedbackOption) *Feedback {
	f := &Feedback{to: to, members: members, now: time.Now}
	for _, opt := range opts {
		opt(f)
	}
	f.senders = newRateLimiter(FeedbackPerHour, feedbackWindow, feedbackMaxSenders, func() time.Time { return f.now() })

	return f
}

// Address is where feedback goes, which the console offers when it cannot send.
func (f *Feedback) Address() string { return f.to }

// Available reports whether feedback is emailed from the console.
func (f *Feedback) Available() bool { return f.mailer != nil }

// Send emails one message for the signed in person.
func (f *Feedback) Send(ctx context.Context, draft FeedbackDraft) error {
	if f.mailer == nil {
		return ErrFeedbackUnavailable
	}
	// The operator token carries an Organization but no User, so it has no
	// one to send for or to limit.
	scope, ok := auth.ScopeFromContext(ctx)
	if !ok || scope.UserID == 0 {
		return ErrFeedbackSignedOut
	}

	message := strings.TrimSpace(draft.Message)
	switch {
	case message == "":
		return ErrFeedbackEmpty
	case utf8.RuneCountInString(message) > MaxFeedbackMessage:
		return ErrFeedbackTooLong
	}

	if !f.senders.allow(strconv.FormatUint(uint64(scope.UserID), 10)) {
		return ErrFeedbackRateLimited
	}

	email := Email{
		From:    f.from,
		To:      []string{f.to},
		Subject: "Feedback from " + oneLine(scope.UserName) + " at " + oneLine(scope.OrganizationName),
	}
	replyTo := f.replyTo(ctx, scope)
	if replyTo != "" {
		email.ReplyTo = []string{replyTo}
	}
	email.Text = feedbackText(scope, replyTo, page(draft.Page), redactCredentials(message))

	if err := f.mailer.Send(ctx, email); err != nil {
		return fmt.Errorf("%w: %v", ErrFeedbackNotSent, err)
	}

	return nil
}

// replyTo is the person's email when their account has a usable one. A lookup
// that fails costs the reply address, not the message.
func (f *Feedback) replyTo(ctx context.Context, scope auth.Scope) string {
	if f.members == nil {
		return ""
	}
	members, err := f.members.Members(ctx, scope.OrganizationID)
	if err != nil {
		log.FromContext(ctx).Warn("feedback is sent without a reply address", slog.Any("err", err))

		return ""
	}
	for _, member := range members {
		if member.UserID != scope.UserID {
			continue
		}
		address, err := mail.ParseAddress(member.Email)
		if err != nil {
			return ""
		}

		return address.Address
	}

	return ""
}

func feedbackText(scope auth.Scope, replyTo, page, message string) string {
	if replyTo == "" {
		replyTo = noFeedbackEmail
	}

	var b strings.Builder
	b.WriteString("Feedback from the Percona Database Service console.\n\n")
	b.WriteString("Name: " + oneLine(scope.UserName) + "\n")
	b.WriteString("Email: " + replyTo + "\n")
	b.WriteString("Organization: " + oneLine(scope.OrganizationName) + "\n")
	b.WriteString("Team: " + oneLine(scope.Team.Name) + "\n")
	b.WriteString("Page: " + page + "\n\n")
	b.WriteString(message + "\n")

	return b.String()
}

// page keeps a console path the browser reported, and nothing else.
func page(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) > maxFeedbackPage || !feedbackPage.MatchString(raw) {
		return "unknown"
	}

	return redactCredentials(raw)
}

// oneLine drops control characters, so a name cannot add a line to a header.
func oneLine(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}

		return r
	}, text))
}
