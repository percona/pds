package sixta

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// MCPPath is Connect's MCP endpoint.
const MCPPath = "/mcp"

// Limits Connect enforces. They are checked before sending so a read that
// cannot succeed costs no request and no rate bucket.
const (
	// MaxBodyBytes is the whole request body.
	MaxBodyBytes = 256 << 10
	// MaxFieldBytes is one argument field, measured as its JSON encoding.
	MaxFieldBytes = 192 << 10
	// MaxSymptomChars is the "symptom" argument, in characters.
	MaxSymptomChars = 2000
)

const symptomArgument = "symptom"

// ToolCall is one MCP tools/call.
type ToolCall struct {
	// Name is the Connect tool.
	Name string
	// Arguments are the tool's inputs. Any JSON-encodable values.
	Arguments map[string]any
	// Meta travels as `_meta.pds` on the call. It is sent to Sixta, so it
	// holds identifiers and event names, never credentials.
	Meta map[string]string
}

// Result is a tool's structured result.
type Result struct {
	// Report is the full text report.
	Report string `json:"report"`
	// Engine is the database engine the read was made for.
	Engine string `json:"engine"`
	// Severity is the worst severity among the findings.
	Severity string `json:"overall_severity"`
	// FindingCount is the number of findings.
	FindingCount int `json:"finding_count"`
	// ReadAt is when Sixta made the read.
	ReadAt   time.Time `json:"read_at"`
	Findings []Finding `json:"findings"`
	// Allowance is the organization's monthly allowance of full reads. Nil when
	// Sixta does not send it.
	Allowance *Allowance `json:"allowance"`
}

// Finding is one thing Sixta noticed.
type Finding struct {
	// ID is stable across reads, so a finding's first-seen date can be kept.
	ID             string `json:"id"`
	Title          string `json:"title"`
	Severity       string `json:"severity"`
	Detail         string `json:"detail"`
	Recommendation string `json:"recommendation"`
	// Object is the table, index or setting the finding is about.
	Object string `json:"object"`
	// SQL is an index statement to copy. Empty for a setting.
	SQL string `json:"sql"`
}

// Allowance is the organization's monthly allowance of full reads.
type Allowance struct {
	Used  int `json:"used"`
	Limit int `json:"limit"`
	// ResetsAt is when full reads resume once the allowance is spent.
	ResetsAt time.Time `json:"resets_at"`
	// TalkToSixtaURL is Sixta's own link for more reads.
	TalkToSixtaURL string `json:"talk_to_sixta_url"`
	// Synthesis says what this call did about the written diagnosis. Only
	// SynthesisExhausted means the month's allowance is spent: the call that uses
	// the last of it is a full read with Used equal to Limit, so the counts alone
	// cannot tell.
	Synthesis string `json:"synthesis"`
}

// Values of Allowance.Synthesis.
const (
	// SynthesisOK means the written diagnosis is in this result.
	SynthesisOK = "ok"
	// SynthesisExhausted means the month's allowance is spent, so the result has
	// no written diagnosis until it resets.
	SynthesisExhausted = "exhausted"
	// SynthesisUnavailable means Sixta could not write one this time. It does
	// not count against the allowance.
	SynthesisUnavailable = "unavailable"
)

// toolErrorPayloadTooLarge is the code of a tool error for an oversized
// payload, as opposed to a malformed one.
const toolErrorPayloadTooLarge = "payload_too_large"

// CallTool runs one tool on Connect as the organization the token belongs to.
// The token is sent as the bearer and appears nowhere else.
func (c *Client) CallTool(ctx context.Context, token string, call ToolCall) (*Result, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("sixta: token must not be blank")
	}
	if strings.TrimSpace(call.Name) == "" {
		return nil, errors.New("sixta: tool name must not be blank")
	}

	op := "tools/call " + call.Name

	body, err := encodeToolCall(op, call)
	if err != nil {
		return nil, err
	}

	raw, err := c.do(ctx, request{op: op, method: http.MethodPost, path: MCPPath, bearer: token, body: body, tools: true})
	if err != nil {
		return nil, err
	}

	return decodeToolResult(op, token, raw)
}

type rpcRequest struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      int       `json:"id"`
	Method  string    `json:"method"`
	Params  rpcParams `json:"params"`
}

type rpcParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
	Meta      *rpcMeta       `json:"_meta,omitempty"`
}

type rpcMeta struct {
	PDS map[string]string `json:"pds"`
}

// encodeToolCall builds the JSON-RPC body after the size checks.
func encodeToolCall(op string, call ToolCall) ([]byte, error) {
	if symptom, ok := call.Arguments[symptomArgument].(string); ok {
		if n := utf8.RuneCountInString(symptom); n > MaxSymptomChars {
			return nil, fmt.Errorf("sixta: %s: %w: %s is %d characters, the limit is %d",
				op, ErrInvalidInput, symptomArgument, n, MaxSymptomChars)
		}
	}

	names := make([]string, 0, len(call.Arguments))
	for name := range call.Arguments {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		field, err := marshal(call.Arguments[name])
		if err != nil {
			return nil, fmt.Errorf("sixta: %s: encode argument %q: %w", op, name, err)
		}
		if len(field) > MaxFieldBytes {
			return nil, fmt.Errorf("sixta: %s: %w: argument %q is %d bytes, the limit is %d",
				op, ErrTooLarge, name, len(field), MaxFieldBytes)
		}
	}

	req := rpcRequest{JSONRPC: "2.0", ID: 1, Method: "tools/call", Params: rpcParams{Name: call.Name, Arguments: call.Arguments}}
	if len(call.Meta) > 0 {
		req.Params.Meta = &rpcMeta{PDS: call.Meta}
	}

	body, err := marshal(req)
	if err != nil {
		return nil, fmt.Errorf("sixta: %s: encode request: %w", op, err)
	}
	if len(body) > MaxBodyBytes {
		return nil, fmt.Errorf("sixta: %s: %w: body is %d bytes, the limit is %d", op, ErrTooLarge, len(body), MaxBodyBytes)
	}

	return body, nil
}

// marshal encodes without HTML escaping, so the size is the bytes Sixta
// receives and a SQL statement's < and > are not inflated.
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer

	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}

	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

type rpcResponse struct {
	Result *struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent"`
	} `json:"result"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// JSON-RPC codes that mean the caller sent something wrong. Any other protocol
// error is Connect's fault.
const (
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
)

// decodeToolResult turns a 200 answer into a Result, or into the typed outcome
// for a tool error and a JSON-RPC error that came back inside it.
func decodeToolResult(op, token string, raw []byte) (*Result, error) {
	var resp rpcResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("sixta: %s: %w: body is not JSON", op, ErrBadResponse)
	}

	switch {
	case resp.Error != nil:
		kind := ErrUnavailable
		switch resp.Error.Code {
		case rpcInvalidRequest, rpcMethodNotFound, rpcInvalidParams:
			kind = ErrInvalidInput
		}

		return nil, &Error{Op: op, Status: http.StatusOK, Message: cleanMessage(resp.Error.Message, token), kind: kind}
	case resp.Result == nil:
		return nil, fmt.Errorf("sixta: %s: %w: no result", op, ErrBadResponse)
	case resp.Result.IsError:
		var detail struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(resp.Result.StructuredContent, &detail)

		message := detail.Message
		if message == "" && len(resp.Result.Content) > 0 {
			message = resp.Result.Content[0].Text
		}

		kind := ErrInvalidInput
		if detail.Code == toolErrorPayloadTooLarge {
			kind = ErrTooLarge
		}

		return nil, &Error{
			Op: op, Status: http.StatusOK, Message: cleanMessage(message, token),
			ToolError: true, Code: cleanMessage(detail.Code, token), kind: kind,
		}
	case len(resp.Result.StructuredContent) == 0 || string(resp.Result.StructuredContent) == "null":
		return nil, fmt.Errorf("sixta: %s: %w: no structured content", op, ErrBadResponse)
	}

	var result Result
	if err := json.Unmarshal(resp.Result.StructuredContent, &result); err != nil {
		return nil, fmt.Errorf("sixta: %s: %w: structured content does not match", op, ErrBadResponse)
	}
	result.sanitise()

	return &result, nil
}
