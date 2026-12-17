// Package sixtatest is a fake Sixta Connect for tests. It speaks the partner API
// and MCP tools/call the way the sixta client expects, over a real HTTP server,
// so a test exercises the client's whole path with no live call.
//
// The fake behaves like Connect on the cases the epic names: an unknown or
// revoked token is 401, a paused organization is 409 org_paused, and everything
// else is up to the handler a test registers with OnTool. With no handler a
// tool answers HealthCheck.
//
//	fake := sixtatest.NewServer(t)
//	client := fake.Client(t)
//	org, _ := client.CreateOrganization(ctx, sixta.CreateOrganizationInput{Name: "Acme"})
//	fake.OnTool("any_tool", func(sixtatest.Call) sixtatest.Reply {
//		return sixtatest.Reply{Status: http.StatusTooManyRequests, RetryAfter: "30"}
//	})
//
// Every token the fake mints is a placeholder. Tests assert it never appears in
// an error or a log line.
package sixtatest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/percona/pds/adapter/internal/client/sixta"
)

// PartnerCredential is the credential the fake's partner API accepts.
const PartnerCredential = "fake-partner-credential"

// Organization states OrganizationStatus reports.
const (
	StatusActive  = "active"
	StatusPaused  = "paused"
	StatusRevoked = "revoked"
)

// Call is one tools/call the fake received.
type Call struct {
	// Route is the HTTP route, "POST /mcp".
	Route       string
	ContentType string
	// Method is the JSON-RPC method, "tools/call".
	Method string
	Tool   string
	// Token is the bearer, the Organization token.
	Token     string
	Arguments map[string]any
	// Meta is `_meta.pds`.
	Meta map[string]string
	// BodyBytes is the size of the request body.
	BodyBytes int
}

// PartnerRequest is one partner API request the fake received.
type PartnerRequest struct {
	// Route is the route pattern, such as "POST /partner/v1/organizations".
	Route         string
	Authorization string
	Body          string
}

// Reply is what a tool handler answers. The zero value is a 200 with an empty
// HealthCheck.
type Reply struct {
	// Result is a successful structured result. Nil means HealthCheck.
	Result *sixta.Result
	// Status, when 400 or more, answers the HTTP status with Message as a JSON
	// error body.
	Status  int
	Message string
	// RetryAfter is the Retry-After header, verbatim.
	RetryAfter string
	// ToolErrorCode answers a 200 whose result is a tool error with this code.
	ToolErrorCode string
	// Body, when set, is written as is, with Status or 200.
	Body string
}

type organization struct {
	token  string
	status string
}

// Server is a running fake Connect.
type Server struct {
	// URL is the base address, for sixta.Options.BaseURL.
	URL string

	srv *httptest.Server

	mu          sync.Mutex
	orgs        map[string]*organization
	handlers    map[string]func(Call) Reply
	calls       []Call
	partner     []PartnerRequest
	partnerFail *Reply
	next        int
}

// NewServer starts a fake Connect and stops it when the test ends.
func NewServer(t testing.TB) *Server {
	t.Helper()

	s := &Server{orgs: map[string]*organization{}, handlers: map[string]func(Call) Reply{}}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /partner/v1/organizations", s.createOrganization)
	for _, action := range []string{"pause", "resume", "revoke"} {
		mux.HandleFunc("POST /partner/v1/organizations/{id}/"+action, s.organizationAction(action))
	}
	mux.HandleFunc("POST /mcp", s.toolsCall)

	s.srv = httptest.NewServer(mux)
	s.URL = s.srv.URL
	t.Cleanup(s.srv.Close)

	return s
}

// Client returns a client for this fake with the partner credential.
func (s *Server) Client(t testing.TB) *sixta.Client {
	t.Helper()

	client, err := sixta.New(sixta.Options{BaseURL: s.URL, PartnerCredential: PartnerCredential})
	if err != nil {
		t.Fatalf("sixtatest: build client: %v", err)
	}

	return client
}

// Close stops the server, so calls to it fail as an unreachable Connect.
func (s *Server) Close() { s.srv.Close() }

// OnTool sets the handler for a tool. It runs only for a call the fake would
// otherwise accept: a valid token on an active organization.
func (s *Server) OnTool(name string, handler func(Call) Reply) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.handlers[name] = handler
}

// FailPartner makes every partner request answer the status, with message as
// the error body, whatever its credential.
func (s *Server) FailPartner(status int, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.partnerFail = &Reply{Status: status, Message: message}
}

// Calls returns the tools/call requests received, oldest first.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]Call(nil), s.calls...)
}

// PartnerRequests returns the partner API requests received, oldest first.
func (s *Server) PartnerRequests() []PartnerRequest {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]PartnerRequest(nil), s.partner...)
}

// OrganizationStatus reports an organization's state, or "" when the fake has
// no such organization.
func (s *Server) OrganizationStatus(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if org, ok := s.orgs[id]; ok {
		return org.status
	}

	return ""
}

// HealthCheck is a PostgreSQL health check result with a setting finding, an
// index finding with SQL, and an allowance of 12 reads used of 30.
func HealthCheck() sixta.Result {
	return sixta.Result{
		Report:       "Two things stand out on this PostgreSQL database.",
		Engine:       "postgresql",
		Severity:     "warning",
		FindingCount: 2,
		ReadAt:       time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC),
		Findings: []sixta.Finding{
			{
				ID:             "shared_buffers_low",
				Title:          "shared_buffers is small for this instance",
				Severity:       "warning",
				Detail:         "shared_buffers is 128MB on an instance with 8GB of memory.",
				Recommendation: "Raise shared_buffers to about a quarter of the memory.",
				Object:         "shared_buffers",
			},
			{
				ID:             "missing_index",
				Title:          "Orders are read by customer with no index",
				Severity:       "info",
				Detail:         "A sequential scan on orders runs 400 times an hour.",
				Recommendation: "Add an index on the customer column.",
				Object:         "public.orders",
				SQL:            "CREATE INDEX CONCURRENTLY orders_customer_id_idx ON public.orders (customer_id);",
			},
		},
		Allowance: &sixta.Allowance{
			Used:           12,
			Limit:          30,
			ResetsAt:       time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
			TalkToSixtaURL: "https://sixta.example/talk-to-sixta",
			Synthesis:      sixta.SynthesisOK,
		},
	}
}

func bearer(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	body := map[string]string{"message": message}
	if code != "" {
		body["error"] = code
	}

	writeJSON(w, status, body)
}

// partnerRequest records the request and answers it when the partner API
// would refuse it. It returns false when the request is already answered.
func (s *Server) partnerRequest(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw, _ := io.ReadAll(r.Body)

	s.mu.Lock()
	s.partner = append(s.partner, PartnerRequest{Route: r.Pattern, Authorization: r.Header.Get("Authorization"), Body: string(raw)})
	fail := s.partnerFail
	s.mu.Unlock()

	if fail != nil {
		writeError(w, fail.Status, "", fail.Message)

		return "", false
	}
	if bearer(r) != PartnerCredential {
		writeError(w, http.StatusUnauthorized, "", "partner credential refused")

		return "", false
	}

	return string(raw), true
}

func (s *Server) createOrganization(w http.ResponseWriter, r *http.Request) {
	raw, ok := s.partnerRequest(w, r)
	if !ok {
		return
	}

	var in struct {
		Name string `json:"name"`
	}
	if json.Unmarshal([]byte(raw), &in) != nil || in.Name == "" {
		writeError(w, http.StatusBadRequest, "", "name is required")

		return
	}

	s.mu.Lock()
	s.next++
	id := fmt.Sprintf("org_%d", s.next)
	token := fmt.Sprintf("fake-org-token-%d", s.next)
	s.orgs[id] = &organization{token: token, status: StatusActive}
	s.mu.Unlock()

	writeJSON(w, http.StatusCreated, map[string]string{"id": id, "token": token})
}

func (s *Server) organizationAction(action string) http.HandlerFunc {
	states := map[string]string{"pause": StatusPaused, "resume": StatusActive, "revoke": StatusRevoked}

	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.partnerRequest(w, r); !ok {
			return
		}

		s.mu.Lock()
		org, found := s.orgs[r.PathValue("id")]
		if found {
			org.status = states[action]
		}
		s.mu.Unlock()

		if !found {
			writeError(w, http.StatusNotFound, "", "no such organization")

			return
		}

		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) toolsCall(w http.ResponseWriter, r *http.Request) {
	token := bearer(r)

	s.mu.Lock()
	var status string
	for _, org := range s.orgs {
		if org.token == token {
			status = org.status
		}
	}
	s.mu.Unlock()

	switch status {
	case StatusPaused:
		writeError(w, http.StatusConflict, "org_paused", "organization is paused")

		return
	case StatusActive:
	default:
		writeError(w, http.StatusUnauthorized, "", "invalid token")

		return
	}

	raw, _ := io.ReadAll(r.Body)

	var req struct {
		Method string `json:"method"`
		Params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
			Meta      struct {
				PDS map[string]string `json:"pds"`
			} `json:"_meta"`
		} `json:"params"`
	}
	if json.Unmarshal(raw, &req) != nil {
		writeError(w, http.StatusBadRequest, "", "body is not JSON-RPC")

		return
	}

	call := Call{
		Route:       r.Pattern,
		ContentType: r.Header.Get("Content-Type"),
		Method:      req.Method,
		Tool:        req.Params.Name,
		Token:       token,
		Arguments:   req.Params.Arguments,
		Meta:        req.Params.Meta.PDS,
		BodyBytes:   len(raw),
	}

	s.mu.Lock()
	s.calls = append(s.calls, call)
	handler := s.handlers[call.Tool]
	s.mu.Unlock()

	var reply Reply
	if handler != nil {
		reply = handler(call)
	}

	writeReply(w, reply)
}

func writeReply(w http.ResponseWriter, reply Reply) {
	switch {
	case reply.Body != "":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(max(reply.Status, http.StatusOK))
		_, _ = io.WriteString(w, reply.Body)
	case reply.Status >= http.StatusBadRequest:
		if reply.RetryAfter != "" {
			w.Header().Set("Retry-After", reply.RetryAfter)
		}
		writeError(w, reply.Status, "", reply.Message)
	case reply.ToolErrorCode != "":
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result": map[string]any{
				"isError":           true,
				"content":           []map[string]string{{"type": "text", "text": reply.Message}},
				"structuredContent": map[string]string{"code": reply.ToolErrorCode, "message": reply.Message},
			},
		})
	default:
		result := HealthCheck()
		if reply.Result != nil {
			result = *reply.Result
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result": map[string]any{
				"content":           []map[string]string{{"type": "text", "text": result.Report}},
				"structuredContent": result,
			},
		})
	}
}
