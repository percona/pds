package service

import "context"

// Email is one plain text message the control plane sends.
type Email struct {
	From string
	To   []string
	// ReplyTo is where an answer goes instead of From. Empty leaves it unset.
	ReplyTo []string
	Subject string
	Text    string
}

// Mailer sends one email.
type Mailer interface {
	Send(ctx context.Context, email Email) error
}
