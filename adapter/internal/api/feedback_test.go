package api_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/api"
	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/log"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

const feedbackPath = "/api/feedback"

type fakeMailer struct {
	mu   sync.Mutex
	sent []service.Email
	err  error
}

func (m *fakeMailer) Send(_ context.Context, email service.Email) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, email)

	return nil
}

func (m *fakeMailer) emails() []service.Email {
	m.mu.Lock()
	defer m.mu.Unlock()

	return append([]service.Email(nil), m.sent...)
}

// fakeMembers answers who belongs to an Organization, or fails when err is set.
type fakeMembers struct {
	members []store.Member
	err     error
}

func (f fakeMembers) Members(context.Context, uint) ([]store.Member, error) {
	return f.members, f.err
}

// feedbackSession signs every request in as Ada of acme, as the operator
// token, which is an admin of acme and no User, or not at all.
type feedbackSession struct {
	signedOut bool
	operator  bool
	scope     *auth.Scope
}

func (s feedbackSession) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.signedOut {
			next.ServeHTTP(w, r)

			return
		}
		scope := auth.Scope{
			UserID: 7, UserName: "Ada Lovelace", OrganizationID: 1, OrganizationName: "acme",
			Role: auth.RoleUser, Team: auth.Team{ID: 3, Name: "payments"},
		}
		if s.operator {
			scope = auth.Scope{OrganizationID: 1, Role: auth.RoleAdmin, Team: auth.Team{ID: 3, Name: "payments"}}
		}
		if s.scope != nil {
			scope = *s.scope
		}
		ctx := auth.WithIdentity(r.Context(), auth.Identity{Subject: "ada", Scope: scope})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

var adaMembers = fakeMembers{members: []store.Member{
	{UserID: 2, Name: "Grace", Email: "grace@example.com"},
	{UserID: 7, Name: "Ada Lovelace", Email: "ada@example.com"},
}}

func newFeedbackServer(t *testing.T, session feedbackSession, feedback *service.Feedback) *api.Server {
	t.Helper()

	return api.NewServer(api.Deps{
		Config:   testConfig(),
		Logger:   log.New(io.Discard, log.FormatJSON, slog.LevelDebug),
		Auth:     session,
		Feedback: feedback,
	})
}

func newFeedback(mailer service.Mailer, members service.FeedbackMembers, extra ...service.FeedbackOption) *service.Feedback {
	opts := append([]service.FeedbackOption{}, extra...)
	if mailer != nil {
		opts = append(opts, service.WithFeedbackMailer(mailer, "noreply@percona.com"))
	}

	return service.NewFeedback("pds@percona.com", members, opts...)
}

func TestFeedbackSaysWhetherItIsEmailedAndWhereItGoes(t *testing.T) {
	tests := []struct {
		name   string
		mailer service.Mailer
		want   map[string]any
	}{
		{
			name:   "email configured",
			mailer: &fakeMailer{},
			want:   map[string]any{"available": true, "address": "pds@percona.com"},
		},
		{
			name: "no email",
			want: map[string]any{"available": false, "address": "pds@percona.com"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newFeedbackServer(t, feedbackSession{}, newFeedback(tt.mailer, adaMembers))

			rec := do(t, srv, http.MethodGet, feedbackPath, nil)

			require.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, tt.want, decodeBody(t, rec))
		})
	}
}

func TestFeedbackIsEmailedToTheTeamWithTheSenderAsReplyTo(t *testing.T) {
	mailer := &fakeMailer{}
	srv := newFeedbackServer(t, feedbackSession{}, newFeedback(mailer, adaMembers))

	rec := do(t, srv, http.MethodPost, feedbackPath,
		strings.NewReader(`{"message":"  The create form is great.  ","page":"/databases"}`))

	require.Equal(t, http.StatusNoContent, rec.Code)
	sent := mailer.emails()
	require.Len(t, sent, 1)
	email := sent[0]
	assert.Equal(t, "noreply@percona.com", email.From)
	assert.Equal(t, []string{"pds@percona.com"}, email.To)
	assert.Equal(t, []string{"ada@example.com"}, email.ReplyTo)
	assert.Equal(t, "Feedback from Ada Lovelace at acme", email.Subject)
	for _, line := range []string{
		"Name: Ada Lovelace",
		"Email: ada@example.com",
		"Organization: acme",
		"Team: payments",
		"Page: /databases",
		"The create form is great.",
	} {
		assert.Contains(t, email.Text, line)
	}
}

func TestFeedbackWithoutAnEmailOnTheAccountHasNoReplyTo(t *testing.T) {
	tests := []struct {
		name    string
		members fakeMembers
	}{
		{name: "password login", members: fakeMembers{members: []store.Member{{UserID: 7, Name: "ada"}}}},
		{name: "members unreadable", members: fakeMembers{err: errors.New("database is down")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mailer := &fakeMailer{}
			srv := newFeedbackServer(t, feedbackSession{}, newFeedback(mailer, tt.members))

			rec := do(t, srv, http.MethodPost, feedbackPath, strings.NewReader(`{"message":"Hello"}`))

			require.Equal(t, http.StatusNoContent, rec.Code)
			sent := mailer.emails()
			require.Len(t, sent, 1)
			assert.Empty(t, sent[0].ReplyTo)
			assert.Contains(t, sent[0].Text, "Email: none on this account, so a reply cannot reach them")
		})
	}
}

func TestFeedbackRedactsCredentialsFromTheMessage(t *testing.T) {
	mailer := &fakeMailer{}
	srv := newFeedbackServer(t, feedbackSession{}, newFeedback(mailer, adaMembers))

	rec := do(t, srv, http.MethodPost, feedbackPath, strings.NewReader(
		`{"message":"It fails on mysql://root:hunter2@db.example:3306/app"}`))

	require.Equal(t, http.StatusNoContent, rec.Code)
	sent := mailer.emails()
	require.Len(t, sent, 1)
	assert.NotContains(t, sent[0].Text, "hunter2")
}

func TestFeedbackKeepsOnlyAConsolePathAsThePage(t *testing.T) {
	mailer := &fakeMailer{}
	srv := newFeedbackServer(t, feedbackSession{}, newFeedback(mailer, adaMembers))

	rec := do(t, srv, http.MethodPost, feedbackPath,
		strings.NewReader(`{"message":"Hello","page":"https://evil.example/\nBcc: x@example.com"}`))

	require.Equal(t, http.StatusNoContent, rec.Code)
	sent := mailer.emails()
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0].Text, "Page: unknown")
	assert.NotContains(t, sent[0].Text, "evil.example")
}

func TestFeedbackIsRefused(t *testing.T) {
	tests := []struct {
		name     string
		session  feedbackSession
		mailer   service.Mailer
		body     string
		status   int
		code     string
		mentions string
	}{
		{
			name: "signed out", session: feedbackSession{signedOut: true}, mailer: &fakeMailer{},
			body: `{"message":"Hello"}`, status: http.StatusUnauthorized, code: api.CodeValidation,
			mentions: "Sign in",
		},
		{
			name: "operator token", session: feedbackSession{operator: true}, mailer: &fakeMailer{},
			body: `{"message":"Hello"}`, status: http.StatusUnauthorized, code: api.CodeValidation,
			mentions: "Sign in",
		},
		{
			name: "blank message", mailer: &fakeMailer{},
			body: `{"message":"   "}`, status: http.StatusBadRequest, code: api.CodeValidation,
			mentions: "Write a message",
		},
		{
			name: "message too long", mailer: &fakeMailer{},
			body:   `{"message":"` + strings.Repeat("a", service.MaxFeedbackMessage+1) + `"}`,
			status: http.StatusBadRequest, code: api.CodeValidation, mentions: "5000 characters",
		},
		{
			name: "no email configured", body: `{"message":"Hello"}`,
			status: http.StatusNotImplemented, code: api.CodeNotImplemented, mentions: "pds@percona.com",
		},
		{
			name: "email fails", mailer: &fakeMailer{err: errors.New("ses: AccessDenied")},
			body: `{"message":"Hello"}`, status: http.StatusBadGateway, code: api.CodeDownstream,
			mentions: "Try again in a moment",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newFeedbackServer(t, tt.session, newFeedback(tt.mailer, adaMembers))

			rec := do(t, srv, http.MethodPost, feedbackPath, strings.NewReader(tt.body))

			require.Equal(t, tt.status, rec.Code)
			body := decodeBody(t, rec)
			assert.Equal(t, tt.code, body["code"])
			assert.Contains(t, body["message"], tt.mentions)
		})
	}
}

func TestFeedbackIsLimitedPerPerson(t *testing.T) {
	mailer := &fakeMailer{}
	srv := newFeedbackServer(t, feedbackSession{}, newFeedback(mailer, adaMembers))

	for range service.FeedbackPerHour {
		rec := do(t, srv, http.MethodPost, feedbackPath, strings.NewReader(`{"message":"Hello"}`))
		require.Equal(t, http.StatusNoContent, rec.Code)
	}

	rec := do(t, srv, http.MethodPost, feedbackPath, strings.NewReader(`{"message":"Hello"}`))

	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Contains(t, decodeBody(t, rec)["message"], "Try again in an hour")
	assert.Len(t, mailer.emails(), service.FeedbackPerHour)
}

func TestFeedbackLetsAPersonBackInAfterAnHour(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	mailer := &fakeMailer{}
	feedback := newFeedback(mailer, adaMembers, service.WithFeedbackClock(func() time.Time { return now }))
	srv := newFeedbackServer(t, feedbackSession{}, feedback)
	for range service.FeedbackPerHour {
		require.Equal(t, http.StatusNoContent,
			do(t, srv, http.MethodPost, feedbackPath, strings.NewReader(`{"message":"Hello"}`)).Code)
	}
	require.Equal(t, http.StatusTooManyRequests,
		do(t, srv, http.MethodPost, feedbackPath, strings.NewReader(`{"message":"Hello"}`)).Code)

	now = now.Add(time.Hour + time.Second)
	rec := do(t, srv, http.MethodPost, feedbackPath, strings.NewReader(`{"message":"Hello"}`))

	assert.Equal(t, http.StatusNoContent, rec.Code)
}

func TestFeedbackKeepsNamesOnOneLine(t *testing.T) {
	mailer := &fakeMailer{}
	session := feedbackSession{scope: &auth.Scope{
		UserID: 7, UserName: "Ada\r\nBcc: x@example.com", OrganizationID: 1, OrganizationName: "acme\n",
		Team: auth.Team{ID: 3, Name: "payments"},
	}}
	srv := newFeedbackServer(t, session, newFeedback(mailer, adaMembers))

	rec := do(t, srv, http.MethodPost, feedbackPath, strings.NewReader(`{"message":"Hello"}`))

	require.Equal(t, http.StatusNoContent, rec.Code)
	sent := mailer.emails()
	require.Len(t, sent, 1)
	assert.Equal(t, "Feedback from AdaBcc: x@example.com at acme", sent[0].Subject)
	assert.NotContains(t, sent[0].Subject, "\n")
	assert.Contains(t, sent[0].Text, "Name: AdaBcc: x@example.com\n")
}
