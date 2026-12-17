package sixta

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Sentinels the service layer switches on. Match them with errors.Is.
var (
	// ErrInvalidToken means Connect refused the Organization token (401). The
	// token was revoked or never valid, so the Organization is disabled.
	ErrInvalidToken = errors.New("sixta: organization token refused")
	// ErrPaused means Sixta has paused the organization (409 org_paused). The
	// read is skipped until the next event.
	ErrPaused = errors.New("sixta: organization paused")
	// ErrRateLimited means the token's rate bucket is empty (429). The read is
	// skipped until the next event. Error.RetryAfter carries Sixta's hint.
	ErrRateLimited = errors.New("sixta: rate limited")
	// ErrTooLarge means a body or an argument field is over Sixta's limit,
	// either caught before sending or answered by Connect.
	ErrTooLarge = errors.New("sixta: payload too large")
	// ErrInvalidInput means Connect rejected the arguments, or a field broke a
	// limit that is not a size.
	ErrInvalidInput = errors.New("sixta: invalid input")
	// ErrUnavailable means Connect did not answer or answered with a server
	// error (5xx). The read is skipped until the next event.
	ErrUnavailable = errors.New("sixta: unavailable")
	// ErrBadResponse means Connect answered 200 with a body this client cannot
	// use: not JSON, or a tool result with no structured content.
	ErrBadResponse = errors.New("sixta: unexpected response")
	// ErrNoPartnerCredential means a partner call was made on a client built
	// without a partner credential, as on a self-hosted control plane.
	ErrNoPartnerCredential = errors.New("sixta: no partner credential")
	// ErrPartnerRefused means the partner API refused the partner credential.
	ErrPartnerRefused = errors.New("sixta: partner credential refused")
	// ErrNotFound means the partner API does not know the organization.
	ErrNotFound = errors.New("sixta: organization not found")
)

// maxMessageRunes caps the Sixta text kept in an error. It is for logs, and
// Sixta's text never reaches a customer.
const maxMessageRunes = 256

// Error is a failed call that Sixta answered. It matches one sentinel above
// through errors.Is when the answer is one of the outcomes the epic names, and
// matches none otherwise. The token and the partner credential never appear in
// it: Message is redacted before it is stored.
type Error struct {
	// Op names the call, such as "tools/call sixta_health_check".
	Op string
	// Status is the HTTP status. A tool error that came back inside a 200 has
	// Status 200.
	Status int
	// Message is Sixta's own text, redacted, collapsed to one line and capped.
	Message string
	// RetryAfter is the 429 hint. Zero when absent or unreadable.
	RetryAfter time.Duration
	// ToolError is true for a call the tool itself refused: a 200 whose result
	// has isError. It is about that one call, not the organization.
	ToolError bool
	// Code is a tool error's own code, such as invalid_input. Empty otherwise.
	Code string

	kind error
}

// IsToolError reports whether err is a call the tool itself refused, as opposed
// to a refused token, a paused organization, a rate limit or an outage.
func IsToolError(err error) bool {
	var e *Error

	return errors.As(err, &e) && e.ToolError
}

// Error implements error.
func (e *Error) Error() string {
	summary := "tool error"
	if e.Status != http.StatusOK {
		summary = fmt.Sprintf("%d %s", e.Status, http.StatusText(e.Status))
	}

	msg := "sixta: " + e.Op + ": " + summary
	if e.Message != "" {
		msg += ": " + e.Message
	}

	return msg
}

// Unwrap returns the sentinel for the outcome, so errors.Is works without the
// status code.
func (e *Error) Unwrap() error { return e.kind }

// classify maps an HTTP status onto an outcome. tools is true for Connect and
// false for the partner API, where 401 means the partner credential and 409 is
// not a pause.
func classify(status int, tools bool) error {
	switch {
	case status == http.StatusUnauthorized && tools:
		return ErrInvalidToken
	case (status == http.StatusUnauthorized || status == http.StatusForbidden) && !tools:
		return ErrPartnerRefused
	case status == http.StatusConflict && tools:
		return ErrPaused
	case status == http.StatusNotFound && !tools:
		return ErrNotFound
	case status == http.StatusRequestEntityTooLarge:
		return ErrTooLarge
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		return ErrInvalidInput
	case status == http.StatusTooManyRequests:
		return ErrRateLimited
	case status >= 500:
		return ErrUnavailable
	default:
		return nil
	}
}

// cleanMessage makes Sixta's text safe to keep: every secret is replaced before
// anything is cut, so a cut cannot leave half a token behind.
func cleanMessage(text string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}

	text = strings.Join(strings.Fields(text), " ")

	runes := []rune(text)
	if len(runes) > maxMessageRunes {
		return string(runes[:maxMessageRunes]) + "..."
	}

	return text
}

// parseRetryAfter reads the header as seconds or as an HTTP date. Anything
// else, and any time already past, is zero.
func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}

	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds < 0 {
			return 0
		}

		// A day is far past any useful hint, and keeps the product in range.
		return time.Duration(min(seconds, 86400)) * time.Second
	}

	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at.Sub(now)
	}

	return 0
}
