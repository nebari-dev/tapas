// Package client speaks MCP (Streamable HTTP) to a connector's server: it
// lists its tools and calls one. Each call opens its own session
// (initialize, the request, close) and carries the bearer it is given, so
// nothing is shared between people, calls or gateway replicas. Calls
// asks one tool many times on one session, for one person's one call.
package client

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/httpx"
	"github.com/nebari-dev/javo/internal/model"
)

// Target is where a connector's MCP server is.
type Target struct {
	URL string
	// Approved is a call its owner approved: the client confirms a server's
	// confirmation form (form elicitation) only then, and declines it
	// otherwise.
	Approved bool
	// Declined, when set, is made true once a form was declined: the
	// connector then did nothing, for want of the confirmation.
	Declined *atomic.Bool
	// Header is the header the bearer is sent in, as its whole value (a
	// shared connection's key, connectors.Via); "" sends it as
	// Authorization: Bearer. connectors.CheckKeyHeader refused every header
	// it may not be before it was stored.
	Header string
	// Asked, when set, is made what a server asked in a form that an
	// approved call did not answer (confirm).
	Asked *atomic.Pointer[string]
}

// Forwarder lists and calls a connector's tools with the bearer given.
type Forwarder interface {
	ListTools(ctx context.Context, t Target, bearer string) ([]*sdk.Tool, error)
	CallTool(ctx context.Context, t Target, bearer, name string, args json.RawMessage) (*sdk.CallToolResult, error)
}

// CallFunc calls the tool of an open session (Calls) with args.
type CallFunc func(ctx context.Context, args json.RawMessage) (*sdk.CallToolResult, error)

// SessionForwarder is a Forwarder that can ask one tool many times on one
// session, which costs the connector one request per call instead of a
// session's worth.
type SessionForwarder interface {
	Forwarder
	// CallTools opens a session, runs do with a function that calls the
	// tool name on it, and closes it. The function may be called from
	// several goroutines; each call has the timeout and the error classes
	// of CallTool. CallTools answers do's error, or its own when the
	// session could not be opened.
	CallTools(ctx context.Context, t Target, bearer, name string, do func(CallFunc) error) error
}

// Calls runs do with a function that calls the tool name of t: on one
// session when f can hold one, else with a session per call.
func Calls(ctx context.Context, f Forwarder, t Target, bearer, name string, do func(CallFunc) error) error {
	if sf, ok := f.(SessionForwarder); ok {
		return sf.CallTools(ctx, t, bearer, name, do)
	}
	return do(func(ctx context.Context, args json.RawMessage) (*sdk.CallToolResult, error) {
		return f.CallTool(ctx, t, bearer, name, args)
	})
}

// Limits of what a connector is waited for and given.
const (
	ConnectTimeout = 10 * time.Second
	ListTimeout    = 15 * time.Second
	CallTimeout    = 60 * time.Second
	// MaxBody is the most bytes of one HTTP answer read; MaxResult the
	// largest tool result (as JSON) passed on; MaxTools the most tools a
	// connector may list.
	MaxBody   = 4 << 20
	MaxResult = 1 << 20
	MaxTools  = 1000
	// MaxToolList is the most bytes (as JSON) of all the tools a connector
	// lists, over every page; a longer list is refused whole.
	MaxToolList = 1 << 20
	// A tool larger than MaxTool bytes (as JSON), or whose description or
	// title is longer than these, is left out of the list.
	MaxTool            = 64 << 10
	MaxToolDescription = 8 << 10
	MaxToolTitle       = 256
)

// Errors a call fails with, by class. Their text holds nothing the
// connector sent but, for the log, what a 4xx answer says (answerText).
var (
	ErrUnauthorized = errors.New("the connector refused the token")
	ErrTimeout      = errors.New("the connector did not answer in time")
	ErrTooLarge     = errors.New("the connector's answer is too large")
	ErrUpstream     = errors.New("the connector could not be reached or failed")
)

// RateLimitedError is the connector answering HTTP 429: it is an
// ErrUpstream that may be asked again after RetryAfter (zero when the
// connector did not say).
type RateLimitedError struct{ RetryAfter time.Duration }

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("%v: HTTP %d", ErrUpstream, http.StatusTooManyRequests)
}

func (e *RateLimitedError) Unwrap() error { return ErrUpstream }

// maxRetryAfter is the longest wait read from a Retry-After header.
const maxRetryAfter = time.Minute

// Client is the Forwarder over HTTP.
type Client struct {
	// HTTP sends the requests: the guarded client (httpx.Guard) in
	// production. Its transport is used; redirects are never followed.
	HTTP *http.Client
	// Timeouts; zero is the default above.
	ConnectTimeout, ListTimeout, CallTimeout time.Duration
}

var _ SessionForwarder = (*Client)(nil)

// ListTools lists every tool of the connector, leaving out the ones past
// their size caps. More than MaxTools tools, or MaxToolList bytes of them
// (counting the ones left out), is ErrTooLarge.
func (c *Client) ListTools(ctx context.Context, t Target, bearer string) ([]*sdk.Tool, error) {
	var tools []*sdk.Tool
	err := c.session(ctx, t, bearer, or(c.ListTimeout, ListTimeout), func(ctx context.Context, cs *sdk.ClientSession) error {
		seen, size := 0, 0
		for tl, err := range cs.Tools(ctx, nil) {
			if err != nil {
				return err
			}
			b, err := json.Marshal(tl)
			if err != nil {
				return err
			}
			if seen++; seen > MaxTools {
				return ErrTooLarge
			}
			if size += len(b); size > MaxToolList {
				return ErrTooLarge
			}
			if fits(tl, len(b)) {
				tools = append(tools, tl)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return tools, nil
}

// CallTool calls the tool name with args as they are and returns its
// result, whole or not at all.
func (c *Client) CallTool(ctx context.Context, t Target, bearer, name string, args json.RawMessage) (*sdk.CallToolResult, error) {
	var res *sdk.CallToolResult
	err := c.session(ctx, t, bearer, or(c.CallTimeout, CallTimeout), func(ctx context.Context, cs *sdk.ClientSession) error {
		if err := seeTool(ctx, cs, name); err != nil {
			return err
		}
		var err error
		res, err = callTool(ctx, cs, name, args)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// callTool is one call of name on cs.
func callTool(ctx context.Context, cs *sdk.ClientSession, name string, args json.RawMessage) (*sdk.CallToolResult, error) {
	p := &sdk.CallToolParams{Name: name}
	if len(args) > 0 {
		p.Arguments = args
	}
	r, err := cs.CallTool(ctx, p)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	if len(b) > MaxResult {
		return nil, ErrTooLarge
	}
	return r, nil
}

// CallTools is SessionForwarder's: the tool is listed once (seeTool), then
// each call is one request. What goes wrong at the HTTP layer is kept per
// call, so one call's failure is not another's.
func (c *Client) CallTools(ctx context.Context, t Target, bearer, name string, do func(CallFunc) error) error {
	cs, tr, err := c.open(ctx, t, bearer)
	if err != nil {
		return err
	}
	defer func() { go cs.Close() }()
	lctx, cancel := context.WithTimeout(ctx, or(c.ListTimeout, ListTimeout))
	err = seeTool(lctx, cs, name)
	cancel()
	if err != nil {
		return tr.class(lctx, &tr.httpState, err)
	}
	return do(func(ctx context.Context, args json.RawMessage) (*sdk.CallToolResult, error) {
		st := &httpState{}
		cctx, cancel := context.WithTimeout(context.WithValue(ctx, stateKey{}, st), or(c.CallTimeout, CallTimeout))
		defer cancel()
		res, err := callTool(cctx, cs, name, args)
		if err != nil {
			return nil, tr.class(cctx, st, err)
		}
		return res, nil
	})
}

// seeTool lists cs's tools until it has seen name, at most MaxTools. On MCP
// 2026-07-28 a server may require an argument its tool marks with
// x-mcp-header to be sent again as an Mcp-Param-* header (GitHub's does);
// the SDK adds those headers only for a tool this session has listed.
func seeTool(ctx context.Context, cs *sdk.ClientSession, name string) error {
	seen := 0
	for tl, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return err
		}
		if seen++; tl.Name == name || seen >= MaxTools {
			return nil
		}
	}
	return nil
}

// fits reports whether tl, size bytes as JSON, is within the per-tool caps.
func fits(tl *sdk.Tool, size int) bool {
	return size <= MaxTool && len(tl.Description) <= MaxToolDescription && len(tl.Title) <= MaxToolTitle &&
		(tl.Annotations == nil || len(tl.Annotations.Title) <= MaxToolTitle)
}

func or(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// session opens a session with bearer, runs do within timeout, and closes
// it. An error is reduced to its class.
func (c *Client) session(ctx context.Context, t Target, bearer string, timeout time.Duration, do func(context.Context, *sdk.ClientSession) error) error {
	cs, tr, err := c.open(ctx, t, bearer)
	if err != nil {
		return err
	}
	// Closing ends the session at the server (a DELETE, which the SDK
	// bounds at 5 s); the answer does not wait for it.
	defer func() { go cs.Close() }()
	octx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := do(octx, cs); err != nil {
		return tr.class(octx, &tr.httpState, err)
	}
	return nil
}

// open connects a session that carries bearer. An error is reduced to its
// class.
func (c *Client) open(ctx context.Context, t Target, bearer string) (*sdk.ClientSession, *callTransport, error) {
	tr := &callTransport{bearer: connectors.Secret(bearer), header: t.Header, next: http.DefaultTransport}
	if c.HTTP != nil && c.HTTP.Transport != nil {
		tr.next = c.HTTP.Transport
	}
	hc := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return httpx.ErrRedirect }}
	cl := sdk.NewClient(&sdk.Implementation{Name: model.ProductName, Version: "v1alpha1"}, &sdk.ClientOptions{
		ElicitationHandler: func(_ context.Context, req *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
			res := confirm(t.Approved, req.Params)
			if t.Declined != nil && res.Action != "accept" {
				t.Declined.Store(true)
			}
			if t.Approved && t.Asked != nil && res.Action != "accept" {
				asked := question(req.Params)
				t.Asked.Store(&asked)
			}
			return res, nil
		},
	})
	cctx, cancel := context.WithTimeout(ctx, or(c.ConnectTimeout, ConnectTimeout))
	defer cancel()
	cs, err := cl.Connect(cctx, &sdk.StreamableClientTransport{
		Endpoint: t.URL, HTTPClient: hc, MaxRetries: -1, DisableStandaloneSSE: true, MaxEventSize: MaxBody,
	}, nil)
	if err != nil {
		return nil, nil, tr.class(cctx, &tr.httpState, err)
	}
	return cs, tr, nil
}

// httpState is what went wrong at the HTTP layer: of a whole session, or
// of one call of a session that makes many (stateKey).
type httpState struct {
	unauthorized atomic.Bool
	tooLarge     atomic.Bool
	// failed is the status of the last answer that was not a success, and
	// reason what it says (answerText), for the log.
	failed atomic.Int32
	reason atomic.Pointer[string]
	// retryAfter is the wait a 429 answer asked for, in nanoseconds.
	retryAfter atomic.Int64
}

// stateKey is the context key of a call's own *httpState.
type stateKey struct{}

// callTransport adds the bearer to every request, caps every answer's body
// and remembers what went wrong at the HTTP layer: in the state of the
// request's context when it has one, else in its own.
type callTransport struct {
	bearer connectors.Secret
	// header is where bearer goes, as its whole value; "" is Authorization:
	// Bearer.
	header string
	next   http.RoundTripper
	httpState
}

func (t *callTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	st := &t.httpState
	if own, ok := r.Context().Value(stateKey{}).(*httpState); ok {
		st = own
	}
	r = r.Clone(r.Context())
	if t.header != "" {
		r.Header.Set(t.header, t.bearer.Reveal())
	} else {
		r.Header.Set("Authorization", "Bearer "+t.bearer.Reveal())
	}
	resp, err := t.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	// The SDK's server/discover probe (MCP 2026-07-28) starts a session
	// with initialize instead when it fails, so its answer is not the call's.
	if r.Header.Get("Mcp-Method") == "server/discover" {
		resp.Body = httpx.LimitBody(resp.Body, MaxBody)
		return resp, nil
	}
	if resp.StatusCode == http.StatusUnauthorized {
		st.unauthorized.Store(true)
	}
	if resp.StatusCode >= 400 {
		reason := ""
		if resp.StatusCode < 500 {
			reason, resp.Body = answerText(resp.Body, t.bearer.Reveal())
		}
		st.failed.Store(int32(resp.StatusCode))
		st.reason.Store(&reason)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		st.retryAfter.Store(int64(retryAfter(resp.Header.Get("Retry-After"))))
	}
	resp.Body = &watchedBody{ReadCloser: httpx.LimitBody(resp.Body, MaxBody), over: &st.tooLarge}
	return resp, nil
}

// maxErrorBody is the most bytes of a 4xx answer read for what it says,
// and maxErrorText the most characters of it kept.
const (
	maxErrorBody = 4 << 10
	maxErrorText = 200
)

// secret is what a token or bearer in an answer looks like.
var secret = regexp.MustCompile(`(?i)\bbearer\s+\S+|xox[a-z]-\S+`)

// answerText is what a 4xx answer says, for the log: its JSON-RPC
// error.message (at the top, as Slack's, or under "error"), its "error"
// text, else the start of its body; tokens and bearers masked, cred (the
// credential the request carried) wherever it is repeated, printable ASCII
// only, at most maxErrorText characters. body is given back whole.
func answerText(body io.ReadCloser, cred string) (string, io.ReadCloser) {
	head, _ := io.ReadAll(io.LimitReader(body, maxErrorBody))
	rest := struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), body), body}
	text := string(head)
	var v struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(head, &v) == nil {
		var rpc struct {
			Message string `json:"message"`
		}
		switch {
		case json.Unmarshal(v.Error, &text) == nil:
		case json.Unmarshal(v.Error, &rpc) == nil && rpc.Message != "":
			text = rpc.Message
		case v.Message != "":
			text = v.Message
		}
	}
	text = Mask(text, cred)
	text = strings.Map(func(r rune) rune {
		if r < '!' || r > '~' {
			return ' '
		}
		return r
	}, secret.ReplaceAllString(text, "[masked]"))
	text = strings.Join(strings.Fields(text), " ")
	return text[:min(len(text), maxErrorText)], rest
}

// Mask is text with cred replaced by [masked]: as it is, as JSON escapes
// it, and, when text is JSON, in every string it holds however they are
// escaped. A text without cred is returned as it is; so is any text when
// cred is "".
func Mask(text, cred string) string {
	if cred == "" {
		return text
	}
	const masked = "[masked]"
	escaped, _ := json.Marshal(cred) // a string: cannot fail
	forms := []string{cred, string(escaped[1 : len(escaped)-1]), strings.ReplaceAll(string(escaped[1:len(escaped)-1]), "/", `\/`)}
	for _, f := range forms {
		text = strings.ReplaceAll(text, f, masked)
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if dec.Decode(&v) != nil || dec.More() {
		return text
	}
	if v, changed := maskJSON(v, cred); changed {
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
	}
	return text
}

// maskJSON is v with cred masked in every string, keys included, and
// whether any was. A string is masked as a text of its own (Mask), so
// JSON inside a string is masked too.
func maskJSON(v any, cred string) (any, bool) {
	switch x := v.(type) {
	case string:
		m := Mask(x, cred)
		return m, m != x
	case []any:
		changed := false
		for i, e := range x {
			var c bool
			x[i], c = maskJSON(e, cred)
			changed = changed || c
		}
		return x, changed
	case map[string]any:
		out := make(map[string]any, len(x))
		changed := false
		for k, e := range x {
			mk, ck := maskJSON(k, cred)
			me, ce := maskJSON(e, cred)
			out[mk.(string)] = me
			changed = changed || ck || ce
		}
		return out, changed
	}
	return v, false
}

// retryAfter reads a Retry-After header, seconds or a date, as a wait of
// at most maxRetryAfter; zero when it says neither.
func retryAfter(h string) time.Duration {
	var d time.Duration
	if secs, err := strconv.Atoi(h); err == nil {
		d = time.Duration(secs) * time.Second
	} else if at, err := http.ParseTime(h); err == nil {
		d = time.Until(at)
	}
	return max(0, min(d, maxRetryAfter))
}

type watchedBody struct {
	io.ReadCloser
	over *atomic.Bool
}

func (w *watchedBody) Read(p []byte) (int, error) {
	n, err := w.ReadCloser.Read(p)
	if errors.Is(err, httpx.ErrBodyTooLarge) {
		w.over.Store(true)
	}
	return n, err
}

// class is err reduced to one of the errors above. The original is not
// kept: it may quote what the connector sent.
func (t *callTransport) class(ctx context.Context, st *httpState, err error) error {
	switch {
	case errors.Is(err, ErrTooLarge), st.tooLarge.Load(), errors.Is(err, httpx.ErrBodyTooLarge):
		return ErrTooLarge
	case st.unauthorized.Load():
		return ErrUnauthorized
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return ErrTimeout
	case errors.Is(err, httpx.ErrBlockedAddress), errors.Is(err, httpx.ErrNotHTTPS), errors.Is(err, httpx.ErrRedirect):
		return fmt.Errorf("%w: %w", ErrUpstream, unwrapGuard(err))
	}
	switch code := st.failed.Load(); {
	case code == http.StatusTooManyRequests:
		return &RateLimitedError{RetryAfter: time.Duration(st.retryAfter.Load())}
	case code != 0:
		if r := st.reason.Load(); r != nil && *r != "" {
			return fmt.Errorf("%w: HTTP %d: %s", ErrUpstream, code, *r)
		}
		return fmt.Errorf("%w: HTTP %d", ErrUpstream, code)
	}
	return ErrUpstream
}

// unwrapGuard is the guard's own error inside err.
func unwrapGuard(err error) error {
	for _, g := range []error{httpx.ErrBlockedAddress, httpx.ErrNotHTTPS, httpx.ErrRedirect} {
		if errors.Is(err, g) {
			return g
		}
	}
	return err
}

// confirm answers a server's confirmation form for an approved call:
// accepted when the form has one field at most and that field is a
// confirmation (confirmation), else declined, for nobody saw what would be
// filled in. For any other call, and for any other kind of question, it is
// declined. It logs the fields' names and types, never what the server or
// the call holds.
func confirm(approved bool, p *sdk.ElicitParams) *sdk.ElicitResult {
	props := formFields(p)
	content, ok := map[string]any{}, approved && (p.Mode == "" || p.Mode == "form") && len(props) <= 1
	for name, v := range props {
		f, _ := v.(map[string]any)
		yes := confirmation(f)
		content[name], ok = yes, ok && yes != nil
	}
	if !ok {
		slog.Info("declined a connector's confirmation", "approved", approved, "mode", p.Mode, "fields", fieldTypes(props))
		return &sdk.ElicitResult{Action: "decline"}
	}
	slog.Info("confirmed a connector's confirmation for an approved call", "fields", fieldTypes(props))
	return &sdk.ElicitResult{Action: "accept", Content: content}
}

// confirmation is what confirms the form field f: its only value, yes, or the
// first of its choices; nil when f is no confirmation, as a text is not, or
// has an answer set that is not that one. Of several choices nobody saw which is
// taken: Google's servers put "Allow once" first, before ones that allow
// later calls too, and say that clients should show them all.
func confirmation(f map[string]any) any {
	e, _ := f["enum"].([]any)
	switch {
	case f["const"] != nil:
		return f["const"]
	case f["type"] == "boolean" && f["default"] != false:
		return true
	case len(e) > 0 && f["default"] == nil:
		return e[0]
	}
	return nil
}

// formFields are the fields of the form p.
func formFields(p *sdk.ElicitParams) map[string]any {
	s, _ := p.RequestedSchema.(map[string]any)
	props, _ := s["properties"].(map[string]any)
	return props
}

// question is what p asks: its message, and its fields by their titles.
func question(p *sdk.ElicitParams) string {
	var fields []string
	props := formFields(p)
	for _, name := range slices.Sorted(maps.Keys(props)) {
		f, _ := props[name].(map[string]any)
		title, _ := f["title"].(string)
		fields = append(fields, cmp.Or(title, name))
	}
	if len(fields) == 0 {
		return p.Message
	}
	return p.Message + " (" + strings.Join(fields, "; ") + ")"
}

// fieldTypes is name:type of each field of a form, for the log.
func fieldTypes(props map[string]any) []string {
	out := make([]string, 0, len(props))
	for name, v := range props {
		f, _ := v.(map[string]any)
		ty, _ := f["type"].(string)
		out = append(out, name+":"+ty)
	}
	slices.Sort(out)
	return out
}
