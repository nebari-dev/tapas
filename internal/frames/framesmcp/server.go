// Package framesmcp serves the gateway's Frames endpoint: a stateless MCP
// server that offers Frames' read tools, list_frames and get_frame, and
// forwards each call to Frames with the person's own Frames token. Frames'
// write tools are refused without calling Frames, and every failure is a tool
// result with a reasons text, never a transport error.
package framesmcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/frames"
	"github.com/nebari-dev/javo/internal/reasons"
)

// Config wires the handler.
type Config struct {
	URL     string        // Frames' address; calls go to URL + "/mcp"
	Timeout time.Duration // the call to Frames only (Q43)
	Tokens  frames.TokenSource
	HTTP    *http.Client // nil: http.DefaultTransport
	Version string
}

// maxAnswer is the most bytes of one Frames answer a call keeps; past it the
// read stops and the agent gets MsgFramesAnswerTooLarge.
const maxAnswer = 1 << 20

// purpose opens each tool's description: what Frames are and when to read
// them (Q47). It names no write tool.
const purpose = "Frames hold the organization's reference context: terminology, style, goals, rules and processes. " +
	"Check them before answering questions that depend on how the organization works. "

// tools are Frames' read tools, with Frames' input schemas at the pinned
// commit ae0718e (listFramesInput and getFrameInput in
// backend/internal/mcp/resources.go:137, :160-168); the frames-tagged
// integration test compares them with Frames' real handler (Q54).
var tools = []*sdk.Tool{
	{
		Name:        "list_frames",
		Description: purpose + "Lists the Frames the person can read (name, version, description).",
		InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false}`),
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
	},
	{
		Name:        "get_frame",
		Description: purpose + "Gets the Markdown of one Frame by name, optionally at a version, including what it inherits.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"name":{"type":"string","description":"the Frame name, e.g. nebari-platform"},` +
			`"version":{"type":"string","description":"optional version; defaults to the latest"},` +
			`"source":{"type":"boolean","description":"when true, return only this Frame's own content without inherited content. Use this before update_frame; use the default (false) when reading a Frame as context"}},` +
			`"required":["name"],"additionalProperties":false}`),
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
	},
}

// NewHandler returns the Frames endpoint. It is stateless (Q42): each POST is
// its own server session built from that request's context, so the token
// source sees the caps of the request that carries the call.
func NewHandler(c Config) http.Handler {
	server := sdk.NewServer(&sdk.Implementation{Name: "frames", Version: c.Version}, nil)
	for _, t := range tools {
		server.AddTool(t, c.forward)
	}
	server.AddReceivingMiddleware(refuseWrites)
	return sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server },
		&sdk.StreamableHTTPOptions{Stateless: true})
}

// refuseWrites answers a call to one of Frames' write tools with the approval
// text, before any tool handler runs, so Frames is never called (Q7).
func refuseWrites(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		if method == "tools/call" {
			if p, ok := req.GetParams().(*sdk.CallToolParamsRaw); ok && slices.Contains(frames.Refused, p.Name) {
				return errorResult(reasons.Msg(reasons.MsgFramesWritesNeedApproval)), nil
			}
		}
		return next(ctx, method, req)
	}
}

func errorResult(text string) *sdk.CallToolResult {
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}

// forward calls the same tool on Frames, with the same arguments and the
// person's Frames token, through a new client, and returns Frames' result
// unchanged. Every failure is an isError result.
func (c Config) forward(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
	tool := req.Params.Name
	token, err := c.Tokens.Token(ctx)
	if err != nil {
		var r *frames.Refusal
		if errors.As(err, &r) {
			return errorResult(r.Message), nil
		}
		// Never log the token-source error: it may carry the token itself.
		slog.Warn("frames.token_failed", "url", c.URL, "tool", tool)
		return errorResult(reasons.Msg(reasons.MsgFramesUnavailable)), nil
	}
	endpoint, err := url.JoinPath(c.URL, "mcp")
	if err != nil {
		slog.Warn("frames.call_failed", "url", c.URL, "tool", tool, "cause", err)
		return errorResult(reasons.Msg(reasons.MsgFramesUnavailable)), nil
	}
	target, err := url.Parse(endpoint)
	if err != nil {
		slog.Warn("frames.call_failed", "url", c.URL, "tool", tool, "cause", err)
		return errorResult(reasons.Msg(reasons.MsgFramesUnavailable)), nil
	}

	// The timeout bounds the Frames leg only, not the token source (Q43). The
	// leg keeps the agent's cancellation but none of its request's values: the
	// go-sdk client would otherwise send Frames the protocol version the agent
	// negotiated with this server (mcp/streamable.go:2462 at v1.8.0).
	leg, cancel := context.WithTimeout(context.Background(), c.Timeout)
	defer cancel()
	defer context.AfterFunc(ctx, cancel)()
	call := &frameCall{base: http.DefaultTransport, token: token, scheme: target.Scheme, host: target.Host}
	hc := &http.Client{}
	if c.HTTP != nil {
		*hc = *c.HTTP
		if c.HTTP.Transport != nil {
			call.base = c.HTTP.Transport
		}
	}
	hc.Transport = call

	session, err := sdk.NewClient(&sdk.Implementation{Name: "frames-forwarder", Version: c.Version}, nil).Connect(leg,
		&sdk.StreamableClientTransport{Endpoint: endpoint, HTTPClient: hc, MaxRetries: -1, DisableStandaloneSSE: true}, nil)
	if err != nil {
		c.logFailure(call, tool, err)
		return c.failed(call), nil
	}
	// Closed after the result is returned, off the request path, so a Frames
	// that stalls on Close does not hold the agent (Q49).
	defer func() { go session.Close() }()

	params := &sdk.CallToolParams{Name: req.Params.Name}
	if len(req.Params.Arguments) > 0 {
		params.Arguments = req.Params.Arguments
	}
	res, err := session.CallTool(leg, params)
	if err != nil {
		c.logFailure(call, tool, err)
		return c.failed(call), nil
	}
	return res, nil
}

// logFailure leaves one WARN for a failed Frames call. A 401 keeps its own
// message; the token and Frames' answer body are never logged.
func (c Config) logFailure(call *frameCall, tool string, err error) {
	if refused, _ := call.refusal(); refused {
		return // failed logs frames.token_refused with the cause.
	}
	if call.tooLarge.Load() {
		return // The operator's Frames answered, just too much.
	}
	slog.Warn("frames.call_failed", "url", c.URL, "tool", tool, "cause", err)
}

// failed turns a failed Frames call into the agent's tool error. A 401 is
// logged as frames.token_refused, with Frames' error_description and never a
// body or token (Q44, Q52).
func (c Config) failed(call *frameCall) *sdk.CallToolResult {
	if call.tooLarge.Load() {
		return errorResult(reasons.Msg(reasons.MsgFramesAnswerTooLarge))
	}
	if refused, desc := call.refusal(); refused {
		slog.Error("frames.token_refused",
			"url", c.URL,
			"cause", "Frames refused the person's Frames token: check the audience settings "+
				"(agentTokens.services[].audience and Frames' OIDC_MCP_AUDIENCE), "+
				"or whether Frames can verify tokens (its OIDC provider)",
			"error_description", desc)
	}
	return errorResult(reasons.Msg(reasons.MsgFramesUnavailable))
}

// frameCall is the transport of one call to Frames. It puts the bearer token
// on requests to Frames' own scheme and host only, so a redirect elsewhere
// never carries it, notes the error_description of a 401 Frames itself gave, and
// caps each answer at maxAnswer bytes.
type frameCall struct {
	base         http.RoundTripper
	token        string
	scheme, host string

	tooLarge atomic.Bool

	mu      sync.Mutex
	refused bool
	desc    string
}

func (f *frameCall) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	toFrames := r.URL.Scheme == f.scheme && r.URL.Host == f.host
	if toFrames {
		r.Header.Set("Authorization", "Bearer "+f.token)
	} else {
		r.Header.Del("Authorization")
	}
	resp, err := f.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	// Only a 401 to a request that carried the token is Frames refusing it;
	// a 401 from anywhere a redirect led is a plain failure.
	if toFrames && resp.StatusCode == http.StatusUnauthorized {
		f.mu.Lock()
		if !f.refused {
			f.refused = true
			f.desc = errorDescription(resp.Header.Values("WWW-Authenticate"))
		}
		f.mu.Unlock()
	}
	resp.Body = &capped{rc: resp.Body, left: maxAnswer, over: &f.tooLarge}
	return resp, nil
}

func (f *frameCall) refusal() (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refused, f.desc
}

var errTooLarge = errors.New("frames answer over the cap")

// capped reads at most left bytes; one more sets over and fails the read.
type capped struct {
	rc   io.ReadCloser
	left int64
	over *atomic.Bool
}

func (c *capped) Read(p []byte) (int, error) {
	if int64(len(p)) > c.left+1 {
		p = p[:c.left+1]
	}
	n, err := c.rc.Read(p)
	if int64(n) > c.left {
		c.over.Store(true)
		n, c.left = int(c.left), 0
		return n, errTooLarge
	}
	c.left -= int64(n)
	return n, err
}

func (c *capped) Close() error { return c.rc.Close() }

// errorDescription returns the error_description parameter of a Bearer
// challenge (RFC 6750 section 3), or "".
func errorDescription(challenges []string) string {
	const key = `error_description="`
	for _, ch := range challenges {
		i := strings.Index(ch, key)
		if i < 0 {
			continue
		}
		var b strings.Builder
		rest := ch[i+len(key):]
		for j := 0; j < len(rest); j++ {
			switch rest[j] {
			case '\\':
				if j+1 < len(rest) {
					j++
					b.WriteByte(rest[j])
				}
			case '"':
				return b.String()
			default:
				b.WriteByte(rest[j])
			}
		}
		return b.String()
	}
	return ""
}
