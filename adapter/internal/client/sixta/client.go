// Package sixta is a thin hand-written client for Sixta Connect, the hosted
// service that reads a database and returns findings.
//
// Two surfaces share one host:
//
//   - The partner API creates, pauses, resumes and revokes a Sixta organization
//     for a PDS Organization. It is authenticated with the partner credential,
//     which only the Percona-hosted control plane holds.
//   - Connect speaks MCP over HTTP at /mcp. CallTool sends one JSON-RPC
//     tools/call with an Organization token as the bearer and decodes the
//     structured result. Nothing else of MCP is used: no initialize, no session,
//     no streaming.
//
// The control plane is the only caller. Environments never see the token, and
// no LLM key or endpoint is configured here: Sixta runs its own model.
//
// Neither the Organization token nor the partner credential is logged or put in
// an error. The client does not log at all.
package sixta

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultBaseURL is Sixta Connect.
const DefaultBaseURL = "https://connect.sixta.ai"

// DefaultTimeout bounds one call. A read is background work and Sixta's model
// takes a while, so it is generous.
const DefaultTimeout = 60 * time.Second

// maxErrorBody caps how much of an error response is read.
const maxErrorBody = 8 << 10

// maxResponseBody caps a successful body. A report with its findings is tens
// of kilobytes, so this leaves room and still bounds memory.
const maxResponseBody = 4 << 20

// Options configures a Client.
type Options struct {
	// BaseURL is the Connect host. Empty means DefaultBaseURL. It must be
	// https, except on a loopback address so tests can use httptest.
	BaseURL string
	// PartnerCredential authenticates the partner API. Empty on a self-hosted
	// control plane, where the partner calls answer ErrNoPartnerCredential.
	PartnerCredential string
	// HTTP overrides the transport, for tests. Redirects are not followed
	// unless the override allows them.
	HTTP *http.Client
	// Timeout bounds one call. Zero means DefaultTimeout.
	Timeout time.Duration
}

// Client calls Sixta. It is safe for concurrent use.
type Client struct {
	baseURL *url.URL
	partner string
	http    *http.Client
}

// New validates the options and returns a client.
func New(opts Options) (*Client, error) {
	raw := strings.TrimSpace(opts.BaseURL)
	if raw == "" {
		raw = DefaultBaseURL
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("sixta: base URL is not a URL")
	}
	if parsed.Host == "" {
		return nil, errors.New("sixta: base URL has no host")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("sixta: base URL must not carry credentials, a query or a fragment")
	}
	if parsed.Scheme != "https" && (parsed.Scheme != "http" || !isLoopback(parsed.Hostname())) {
		return nil, errors.New("sixta: base URL needs https, so the token is never sent in the clear")
	}

	httpClient := opts.HTTP
	if httpClient == nil {
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = DefaultTimeout
		}
		httpClient = &http.Client{
			Timeout: timeout,
			// A redirect would carry the bearer token to wherever it points.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}

	parsed.Path = strings.TrimSuffix(parsed.Path, "/")

	return &Client{baseURL: parsed, partner: opts.PartnerCredential, http: httpClient}, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}

	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}

// request is one call to Sixta.
type request struct {
	// op names the call in errors.
	op     string
	method string
	path   string
	// bearer is the Organization token or the partner credential.
	bearer string
	body   []byte
	tools  bool
}

// do sends the request and returns the body of a 2xx answer. Any other answer
// is an *Error, and a call that never got an answer carries ErrUnavailable.
func (c *Client) do(ctx context.Context, r request) ([]byte, error) {
	var body io.Reader
	if r.body != nil {
		body = bytes.NewReader(r.body)
	}

	req, err := http.NewRequestWithContext(ctx, r.method, c.baseURL.String()+r.path, body)
	if err != nil {
		return nil, fmt.Errorf("sixta: %s: build request: %w", r.op, unwrapURLError(err))
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.bearer)
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, transportError(r.op, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBody))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, newError(resp, r)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return nil, transportError(r.op, err)
	}

	return raw, nil
}

// newError reads a capped error body for Sixta's message and maps the status.
func newError(resp *http.Response, r request) *Error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))

	apiErr := &Error{
		Op:      r.op,
		Status:  resp.StatusCode,
		Message: cleanMessage(errorText(raw), r.bearer),
		kind:    classify(resp.StatusCode, r.tools),
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		apiErr.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
	}

	return apiErr
}

// errorText pulls Sixta's sentence out of the shapes an error body takes:
// {"message": ...}, {"error": "..."} and the JSON-RPC {"error": {"message": ...}}.
// A body that is none of them yields nothing, so an HTML error page never lands
// in an error.
func errorText(raw []byte) string {
	var body struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	if body.Message != "" {
		return body.Message
	}

	var text string
	if json.Unmarshal(body.Error, &text) == nil {
		return text
	}

	var nested struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body.Error, &nested) == nil {
		return nested.Message
	}

	return ""
}

// transportError describes a call that never came back with a response. A
// cancellation is the caller hanging up and says nothing about Sixta; every
// other failure, deadlines included, means Connect did not answer.
func transportError(op string, err error) error {
	inner := unwrapURLError(err)
	if errors.Is(inner, context.Canceled) {
		return fmt.Errorf("sixta: %s: %w", op, inner)
	}

	return fmt.Errorf("sixta: %s: %w: %w", op, ErrUnavailable, inner)
}

// unwrapURLError strips the *url.Error wrapper so the request URL stays out of
// the message while errors.Is on the cause still works.
func unwrapURLError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return urlErr.Err
	}

	return err
}
