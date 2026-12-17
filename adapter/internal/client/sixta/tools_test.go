package sixta_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/client/sixta"
	"github.com/percona/pds/adapter/internal/client/sixta/sixtatest"
)

// connected is a fake Connect with one active organization and a client for it.
type connected struct {
	fake   *sixtatest.Server
	client *sixta.Client
	org    sixta.Organization
}

func newConnected(t *testing.T) connected {
	t.Helper()

	fake := sixtatest.NewServer(t)
	client := fake.Client(t)
	org, err := client.CreateOrganization(t.Context(), sixta.CreateOrganizationInput{Name: "Acme", ExternalID: "org-1"})
	require.NoError(t, err)

	return connected{fake: fake, client: client, org: org}
}

func (c connected) call(t *testing.T, call sixta.ToolCall) (*sixta.Result, error) {
	t.Helper()

	return c.client.CallTool(t.Context(), c.org.Token, call)
}

func TestCallToolDecodesTheStructuredResult(t *testing.T) {
	c := newConnected(t)

	got, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

	require.NoError(t, err)
	want := sixtatest.HealthCheck()
	assert.Equal(t, want.Report, got.Report)
	assert.Equal(t, "postgresql", got.Engine)
	assert.Equal(t, "warning", got.Severity)
	assert.Equal(t, 2, got.FindingCount)
	assert.True(t, got.ReadAt.Equal(want.ReadAt))
	require.Len(t, got.Findings, 2)
	assert.Equal(t, want.Findings[0], got.Findings[0])
	assert.Equal(t, "missing_index", got.Findings[1].ID)
	assert.Equal(t, "public.orders", got.Findings[1].Object)
	assert.Contains(t, got.Findings[1].SQL, "CREATE INDEX")
	require.NotNil(t, got.Allowance)
	assert.Equal(t, 12, got.Allowance.Used)
	assert.Equal(t, 30, got.Allowance.Limit)
	assert.Equal(t, sixta.SynthesisOK, got.Allowance.Synthesis)
	assert.NotEmpty(t, got.Allowance.TalkToSixtaURL)
	assert.False(t, got.Allowance.ResetsAt.IsZero())
}

func TestCallToolSendsAJSONRPCToolsCallWithTheOrganizationToken(t *testing.T) {
	c := newConnected(t)

	_, err := c.call(t, sixta.ToolCall{
		Name:      "sixta_health_check",
		Arguments: map[string]any{"engine": "postgresql", "settings": map[string]any{"max_connections": "100"}},
		Meta:      map[string]string{"event": "create", "database": "orders"},
	})

	require.NoError(t, err)
	calls := c.fake.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, c.org.Token, calls[0].Token)
	assert.Equal(t, "sixta_health_check", calls[0].Tool)
	assert.Equal(t, "postgresql", calls[0].Arguments["engine"])
	assert.Equal(t, map[string]string{"event": "create", "database": "orders"}, calls[0].Meta)
	assert.Equal(t, "application/json", calls[0].ContentType)
	assert.Equal(t, "POST /mcp", calls[0].Route)
	assert.Equal(t, "tools/call", calls[0].Method)
}

func TestCallToolWithoutArgumentsOrMetaSendsNeither(t *testing.T) {
	c := newConnected(t)

	_, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

	require.NoError(t, err)
	calls := c.fake.Calls()
	require.Len(t, calls, 1)
	assert.Empty(t, calls[0].Arguments)
	assert.Empty(t, calls[0].Meta)
}

func TestCallToolRefusesABlankNameOrToken(t *testing.T) {
	c := newConnected(t)

	_, noName := c.call(t, sixta.ToolCall{})
	_, noToken := c.client.CallTool(t.Context(), " ", sixta.ToolCall{Name: "sixta_health_check"})

	assert.Error(t, noName)
	assert.Error(t, noToken)
	assert.Empty(t, c.fake.Calls())
}

func TestCallToolMapsEveryFailureToATypedOutcome(t *testing.T) {
	retry := sixta.ErrRateLimited

	tests := []struct {
		name  string
		reply sixtatest.Reply
		want  error
	}{
		{"payload too large status", sixtatest.Reply{Status: http.StatusRequestEntityTooLarge}, sixta.ErrTooLarge},
		{"payload too large tool error", sixtatest.Reply{ToolErrorCode: "payload_too_large"}, sixta.ErrTooLarge},
		{"invalid input tool error", sixtatest.Reply{ToolErrorCode: "invalid_input"}, sixta.ErrInvalidInput},
		{"invalid input status", sixtatest.Reply{Status: http.StatusUnprocessableEntity}, sixta.ErrInvalidInput},
		{"rate limited", sixtatest.Reply{Status: http.StatusTooManyRequests}, retry},
		{"server error", sixtatest.Reply{Status: http.StatusInternalServerError}, sixta.ErrUnavailable},
		{"bad gateway", sixtatest.Reply{Status: http.StatusBadGateway}, sixta.ErrUnavailable},
		{"unavailable", sixtatest.Reply{Status: http.StatusServiceUnavailable}, sixta.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newConnected(t)
			c.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply { return tt.reply })

			got, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

			require.ErrorIs(t, err, tt.want)
			assert.Nil(t, got)
			assert.NotContains(t, err.Error(), c.org.Token)
		})
	}
}

func TestCallToolMarksOnlyARefusalByTheToolAsAToolError(t *testing.T) {
	tests := []struct {
		name  string
		reply sixtatest.Reply
		want  bool
	}{
		{"tool error", sixtatest.Reply{ToolErrorCode: "unrecognized_input", Message: "no rows"}, true},
		{"refused token", sixtatest.Reply{Status: http.StatusUnauthorized}, false},
		{"rate limited", sixtatest.Reply{Status: http.StatusTooManyRequests}, false},
		{"server error", sixtatest.Reply{Status: http.StatusInternalServerError}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newConnected(t)
			c.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply { return tt.reply })

			_, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

			require.Error(t, err)
			assert.Equal(t, tt.want, sixta.IsToolError(err))
		})
	}
}

func TestCallToolKeepsTheCodeOfAToolError(t *testing.T) {
	c := newConnected(t)
	c.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply {
		return sixtatest.Reply{ToolErrorCode: "unrecognized_input", Message: "no rows"}
	})

	_, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

	var got *sixta.Error
	require.ErrorAs(t, err, &got)
	assert.Equal(t, "unrecognized_input", got.Code)
}

func TestCallToolReportsARefusedTokenAsInvalid(t *testing.T) {
	c := newConnected(t)

	_, err := c.client.CallTool(t.Context(), "not-a-token", sixta.ToolCall{Name: "sixta_health_check"})

	require.ErrorIs(t, err, sixta.ErrInvalidToken)
	assert.NotContains(t, err.Error(), "not-a-token")
	assert.NotErrorIs(t, err, sixta.ErrUnavailable)
}

func TestCallToolReportsARevokedTokenAsInvalid(t *testing.T) {
	c := newConnected(t)
	require.NoError(t, c.client.RevokeOrganization(t.Context(), c.org.ID))

	_, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

	assert.ErrorIs(t, err, sixta.ErrInvalidToken)
}

func TestCallToolReportsAPausedOrganizationUntilItIsResumed(t *testing.T) {
	c := newConnected(t)
	require.NoError(t, c.client.PauseOrganization(t.Context(), c.org.ID))

	_, paused := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})
	require.NoError(t, c.client.ResumeOrganization(t.Context(), c.org.ID))
	_, resumed := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

	assert.ErrorIs(t, paused, sixta.ErrPaused)
	assert.NoError(t, resumed)
}

func TestCallToolCarriesRetryAfterOnARateLimit(t *testing.T) {
	tests := []struct {
		name   string
		header string
		want   time.Duration
	}{
		{"seconds", "17", 17 * time.Second},
		{"missing", "", 0},
		{"garbage", "soon", 0},
		{"negative", "-5", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newConnected(t)
			c.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply {
				return sixtatest.Reply{Status: http.StatusTooManyRequests, RetryAfter: tt.header}
			})

			_, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

			var apiErr *sixta.Error
			require.ErrorAs(t, err, &apiErr)
			assert.ErrorIs(t, err, sixta.ErrRateLimited)
			assert.Equal(t, tt.want, apiErr.RetryAfter)
			assert.Equal(t, http.StatusTooManyRequests, apiErr.Status)
		})
	}
}

func TestCallToolReadsRetryAfterGivenAsADate(t *testing.T) {
	c := newConnected(t)
	at := time.Now().Add(90 * time.Second).UTC().Format(http.TimeFormat)
	c.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply {
		return sixtatest.Reply{Status: http.StatusTooManyRequests, RetryAfter: at}
	})

	_, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

	var apiErr *sixta.Error
	require.ErrorAs(t, err, &apiErr)
	assert.InDelta(t, 90, apiErr.RetryAfter.Seconds(), 5)
}

func TestCallToolTreatsAnUnreachableConnectAsUnavailable(t *testing.T) {
	fake := sixtatest.NewServer(t)
	client := fake.Client(t)
	fake.Close()

	_, err := client.CallTool(t.Context(), "org-token", sixta.ToolCall{Name: "sixta_health_check"})

	require.ErrorIs(t, err, sixta.ErrUnavailable)
	assert.NotContains(t, err.Error(), "org-token")
}

func TestCallToolTimesOutAsUnavailable(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		<-release
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(release) })
	client, err := sixta.New(sixta.Options{BaseURL: slow.URL, Timeout: 50 * time.Millisecond})
	require.NoError(t, err)

	_, callErr := client.CallTool(t.Context(), "org-token", sixta.ToolCall{Name: "sixta_health_check"})

	assert.ErrorIs(t, callErr, sixta.ErrUnavailable)
}

func TestCallToolPassesACancelledContextThrough(t *testing.T) {
	c := newConnected(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := c.client.CallTool(ctx, c.org.Token, sixta.ToolCall{Name: "sixta_health_check"})

	require.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, sixta.ErrUnavailable)
}

func TestCallToolFailsOnAResultWithoutStructuredContent(t *testing.T) {
	c := newConnected(t)
	c.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply {
		return sixtatest.Reply{Body: `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"ok"}]}}`}
	})

	_, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

	assert.ErrorIs(t, err, sixta.ErrBadResponse)
}

func TestCallToolFailsOnABodyThatIsNotJSON(t *testing.T) {
	c := newConnected(t)
	c.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply {
		return sixtatest.Reply{Body: "<html>welcome</html>"}
	})

	_, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

	assert.ErrorIs(t, err, sixta.ErrBadResponse)
}

func TestCallToolMapsAJSONRPCErrorObject(t *testing.T) {
	tests := []struct {
		name string
		body string
		want error
	}{
		{"invalid params", `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"bad arguments"}}`, sixta.ErrInvalidInput},
		{"internal error", `{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"boom"}}`, sixta.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newConnected(t)
			c.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply { return sixtatest.Reply{Body: tt.body} })

			_, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

			assert.ErrorIs(t, err, tt.want)
		})
	}
}

func TestSizeChecksRefuseBeforeAnythingIsSent(t *testing.T) {
	big := func(n int) string { return strings.Repeat("a", n) }

	tests := []struct {
		name string
		args map[string]any
		want error
	}{
		{"one field over 192 KB", map[string]any{"statements": big(sixta.MaxFieldBytes + 1)}, sixta.ErrTooLarge},
		{"body over 256 KB across fields", map[string]any{"a": big(150 << 10), "b": big(150 << 10)}, sixta.ErrTooLarge},
		{"symptom over 2,000 characters", map[string]any{"symptom": big(sixta.MaxSymptomChars + 1)}, sixta.ErrInvalidInput},
		{"structured field over 192 KB", map[string]any{"tables": []string{big(sixta.MaxFieldBytes)}}, sixta.ErrTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newConnected(t)

			_, err := c.call(t, sixta.ToolCall{Name: "sixta_diagnose", Arguments: tt.args})

			require.ErrorIs(t, err, tt.want)
			assert.Empty(t, c.fake.Calls(), "nothing is sent")
			assert.NotContains(t, err.Error(), c.org.Token)
			assert.Less(t, len(err.Error()), 300, "the error names the field and never carries its value")
		})
	}
}

func TestSizeChecksAcceptTheLimits(t *testing.T) {
	c := newConnected(t)

	_, err := c.call(t, sixta.ToolCall{Name: "sixta_diagnose", Arguments: map[string]any{
		"symptom": strings.Repeat("é", sixta.MaxSymptomChars),
		"field":   strings.Repeat("a", sixta.MaxFieldBytes-2),
	}})

	require.NoError(t, err)
	assert.Len(t, c.fake.Calls(), 1)
}

func TestErrorsNeverCarryTheTokenEvenWhenTheServerEchoesIt(t *testing.T) {
	c := newConnected(t)
	c.fake.OnTool("sixta_health_check", func(call sixtatest.Call) sixtatest.Reply {
		return sixtatest.Reply{Status: http.StatusBadRequest, Message: "bad token " + call.Token + " for request"}
	})

	_, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

	require.ErrorIs(t, err, sixta.ErrInvalidInput)
	assert.NotContains(t, err.Error(), c.org.Token)
	assert.Contains(t, err.Error(), "bad token")
}

func TestErrorMessagesAreCappedAndOneLine(t *testing.T) {
	c := newConnected(t)
	c.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply {
		return sixtatest.Reply{Status: http.StatusInternalServerError, Message: "line one\nline two " + strings.Repeat("x", 100_000)}
	})

	_, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

	require.ErrorIs(t, err, sixta.ErrUnavailable)
	assert.Less(t, len(err.Error()), 600)
	assert.NotContains(t, err.Error(), "\n")
}

func TestErrorIsATypedErrorWithTheStatus(t *testing.T) {
	c := newConnected(t)
	require.NoError(t, c.client.PauseOrganization(t.Context(), c.org.ID))

	_, err := c.call(t, sixta.ToolCall{Name: "sixta_health_check"})

	var apiErr *sixta.Error
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, http.StatusConflict, apiErr.Status)
	assert.Contains(t, apiErr.Error(), "sixta_health_check")
}
