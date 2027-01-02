package client_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
)

var ctx = context.Background()

// Tests reach the loopback fake with a plain client; the guard has its own
// tests in internal/httpx.
func newClient() *client.Client { return &client.Client{HTTP: &http.Client{}} }

func TestListsAndCallsWithTheBearerGivenPerCall(t *testing.T) {
	t.Parallel()
	fake := connectorstest.NewConnector(t, "tok-alice", "tok-bob")
	c := newClient()
	target := client.Target{URL: fake.URL}
	tools, err := c.ListTools(ctx, target, "tok-alice")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tl := range tools {
		names[tl.Name] = true
	}
	if len(tools) != 2 || !names["echo"] || !names["post"] {
		t.Fatalf("tools %v", names)
	}
	args := json.RawMessage(`{"text":"hello"}`)
	res, err := c.CallTool(ctx, target, "tok-bob", "echo", args)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || len(res.Content) != 1 {
		t.Fatalf("result %+v", res)
	}
	if _, err := c.CallTool(ctx, target, "tok-alice", "post", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	calls := fake.Calls()
	if len(calls) != 2 || calls[0].Bearer != "tok-bob" || calls[1].Bearer != "tok-alice" || string(calls[0].Arguments) != string(args) {
		t.Fatalf("calls %+v", calls)
	}
}

func TestAWrongBearerIsUnauthorized(t *testing.T) {
	t.Parallel()
	fake := connectorstest.NewConnector(t, "tok-alice")
	c := newClient()
	if _, err := c.ListTools(ctx, client.Target{URL: fake.URL}, "tok-mallory"); !errors.Is(err, client.ErrUnauthorized) {
		t.Fatalf("wrong bearer: %v", err)
	}
	fake.Unauthorized(true)
	if _, err := c.CallTool(ctx, client.Target{URL: fake.URL}, "tok-alice", "echo", nil); !errors.Is(err, client.ErrUnauthorized) {
		t.Fatalf("401: %v", err)
	}
}

func TestAHangingCallHitsTheDeadline(t *testing.T) {
	t.Parallel()
	fake := connectorstest.NewConnector(t, "tok")
	fake.Hang(true)
	c := newClient()
	c.CallTimeout = 200 * time.Millisecond
	start := time.Now()
	_, err := c.CallTool(ctx, client.Target{URL: fake.URL}, "tok", "echo", json.RawMessage(`{}`))
	if !errors.Is(err, client.ErrTimeout) || time.Since(start) > 5*time.Second {
		t.Fatalf("hang: %v after %s", err, time.Since(start))
	}
}

// A result past the tool cap, and an answer past the HTTP body cap, are
// refused whole: no part of them comes back.
func TestAnOversizedResultIsCut(t *testing.T) {
	t.Parallel()
	fake := connectorstest.NewConnector(t, "tok")
	c := newClient()
	for _, n := range []int{client.MaxResult + 1, client.MaxBody + 1} {
		fake.Oversize(n)
		res, err := c.CallTool(ctx, client.Target{URL: fake.URL}, "tok", "echo", json.RawMessage(`{}`))
		if !errors.Is(err, client.ErrTooLarge) || res != nil {
			t.Fatalf("%d bytes: %v %v", n, res, err)
		}
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	t.Parallel()
	fake := connectorstest.NewConnector(t, "tok")
	moved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, fake.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(moved.Close)
	if _, err := newClient().ListTools(ctx, client.Target{URL: moved.URL + "/mcp"}, "tok"); err == nil {
		t.Fatal("followed a redirect")
	}
	if fake.Requests() != 0 {
		t.Fatalf("the redirect target was reached %d times", fake.Requests())
	}
}

// serveTools starts an MCP server (no auth) listing tools, pageSize per
// page.
func serveTools(t *testing.T, pageSize int, tools ...*sdk.Tool) string {
	t.Helper()
	return serve(t, pageSize, nil, tools...)
}

// serveStateless is serveTools on a stateless server, which is what speaks
// MCP 2026-07-28 and checks its request headers.
func serveStateless(t *testing.T, pageSize int, tools ...*sdk.Tool) string {
	t.Helper()
	return serve(t, pageSize, &sdk.StreamableHTTPOptions{Stateless: true}, tools...)
}

func serve(t *testing.T, pageSize int, opts *sdk.StreamableHTTPOptions, tools ...*sdk.Tool) string {
	t.Helper()
	server := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "1"}, &sdk.ServerOptions{PageSize: pageSize})
	for _, tl := range tools {
		server.AddTool(tl, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{}, nil
		})
	}
	s := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, opts))
	t.Cleanup(s.Close)
	return s.URL
}

func tool(name string) *sdk.Tool {
	return &sdk.Tool{Name: name, Description: "a tool", InputSchema: map[string]any{"type": "object"}}
}

// A server on MCP 2026-07-28 refuses a call that leaves out the
// Mcp-Param-* header of an argument its tool marks with x-mcp-header (as
// GitHub's does for owner and repo). The call still gets through when the
// tool is on a later page of the list.
func TestACallSendsTheHeadersItsToolAsksFor(t *testing.T) {
	t.Parallel()
	pulls := tool("list_pull_requests")
	pulls.InputSchema = map[string]any{
		"type":       "object",
		"properties": map[string]any{"owner": map[string]any{"type": "string", "x-mcp-header": "owner"}},
		"required":   []string{"owner"},
	}
	url := serveStateless(t, 2, tool("a"), tool("b"), pulls)
	res, err := newClient().CallTool(ctx, client.Target{URL: url}, "tok", "list_pull_requests", json.RawMessage(`{"owner":"acme"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("result %+v", res)
	}
}

// A tool whose description, title or whole definition is past its cap is
// left out; the others are listed.
func TestOversizedToolsAreLeftOut(t *testing.T) {
	t.Parallel()
	long := func(n int) string { return strings.Repeat("x", n) }
	verbose, titled, annotated, huge := tool("verbose"), tool("titled"), tool("annotated"), tool("huge")
	verbose.Description = long(client.MaxToolDescription + 1)
	titled.Title = long(client.MaxToolTitle + 1)
	annotated.Annotations = &sdk.ToolAnnotations{Title: long(client.MaxToolTitle + 1)}
	huge.InputSchema = map[string]any{"type": "object", "description": long(client.MaxTool)}
	url := serveTools(t, 2, tool("small"), verbose, titled, annotated, huge, tool("other"))
	tools, err := newClient().ListTools(ctx, client.Target{URL: url}, "tok")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range tools {
		names = append(names, tl.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"other", "small"}) {
		t.Fatalf("tools %v", names)
	}
}

// A list whose tools together pass MaxToolList bytes is refused, however
// small each page is.
func TestAToolListPastTheTotalCapIsRefused(t *testing.T) {
	t.Parallel()
	var tools []*sdk.Tool
	for i := range client.MaxToolList/(client.MaxToolDescription) + 1 {
		tl := tool(fmt.Sprintf("t%d", i))
		tl.Description = strings.Repeat("x", client.MaxToolDescription)
		tools = append(tools, tl)
	}
	url := serveTools(t, 5, tools...)
	if got, err := newClient().ListTools(ctx, client.Target{URL: url}, "tok"); !errors.Is(err, client.ErrTooLarge) || got != nil {
		t.Fatalf("%d tools, %v", len(got), err)
	}
}

// A connector that fails names its HTTP status in the error, for the log,
// and the start of what it wrote.
func TestAFailureKeepsTheConnectorsReason(t *testing.T) {
	t.Parallel()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "Calendar MCP has not been used in project 123", http.StatusForbidden)
	}))
	t.Cleanup(s.Close)
	_, err := newClient().ListTools(ctx, client.Target{URL: s.URL + "/mcp"}, "tok")
	if !errors.Is(err, client.ErrUpstream) || !strings.HasSuffix(err.Error(), "HTTP 403: Calendar MCP has not been used in project 123") {
		t.Fatalf("err %v", err)
	}
}

// confirming serves a tool that acts only when the client confirms it
// through form elicitation, as Google's Workspace MCP servers do.
func confirming(t *testing.T, form map[string]any) string {
	t.Helper()
	server := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "1"}, nil)
	server.AddTool(tool("create"), func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		res, err := req.Session.Elicit(ctx, &sdk.ElicitParams{
			Message:         "Create the event?",
			RequestedSchema: map[string]any{"type": "object", "properties": form},
		})
		if err != nil || res.Action != "accept" || form["choice"] != nil && res.Content["choice"] != "yes" {
			return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "This action requires user confirmation"}}}, nil
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "created"}}}, nil
	})
	s := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil))
	t.Cleanup(s.Close)
	return s.URL
}

// A call made for an approval the person gave confirms the server's form;
// any other call declines it, so nothing acts without that approval.
func TestOnlyAnApprovedCallConfirmsTheServersForm(t *testing.T) {
	t.Parallel()
	url := confirming(t, map[string]any{"choice": map[string]any{"type": "string", "enum": []any{"yes", "no"}}})
	for _, approved := range []bool{true, false} {
		res, err := newClient().CallTool(ctx, client.Target{URL: url, Approved: approved}, "tok", "create", json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError == approved {
			t.Fatalf("approved %v: result %+v", approved, res.Content[0])
		}
	}
	// The caller can tell that the form was why nothing was done.
	var declined atomic.Bool
	if _, err := newClient().CallTool(ctx, client.Target{URL: url, Declined: &declined}, "tok", "create", json.RawMessage(`{}`)); err != nil || !declined.Load() {
		t.Fatalf("declined %v, %v", declined.Load(), err)
	}
}

// A form that asks for more than one answer, or for one that is no
// confirmation, is declined also for an approved call: nobody saw what would
// be filled in. The caller learns what it asked.
func TestAFormThatAsksForMoreThanAConfirmationIsDeclined(t *testing.T) {
	t.Parallel()
	yes := map[string]any{"type": "boolean", "title": "Go on?"}
	for name, tc := range map[string]struct {
		form  map[string]any
		asked string
	}{
		"nothing":                {map[string]any{}, ""},
		"a yes":                  {map[string]any{"confirm": yes}, ""},
		"a yes and a choice":     {map[string]any{"confirm": yes, "notify_all": map[string]any{"type": "boolean", "default": true}}, "Create the event? (Go on?; notify_all)"},
		"a text":                 {map[string]any{"note": map[string]any{"type": "string", "default": "ok"}}, "Create the event? (note)"},
		"a choice made for them": {map[string]any{"who": map[string]any{"type": "string", "enum": []any{"nobody", "all"}, "default": "all"}}, "Create the event? (who)"},
		"a no by default":        {map[string]any{"all": map[string]any{"type": "boolean", "default": false}}, "Create the event? (all)"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var asked atomic.Pointer[string]
			res, err := newClient().CallTool(ctx, client.Target{URL: confirming(t, tc.form), Approved: true, Asked: &asked}, "tok", "create", json.RawMessage(`{}`))
			got := ""
			if p := asked.Load(); p != nil {
				got = *p
			}
			if err != nil || res.IsError != (tc.asked != "") || got != tc.asked {
				t.Fatalf("result %+v, %v, asked %q, want %q", res, err, got, tc.asked)
			}
		})
	}
}

// counted serves an echo tool and counts the requests by JSON-RPC method.
// limit, when set, answers a tools/call (numbered from 1) with HTTP 429.
func counted(t *testing.T, limit func(call int) bool) (string, func(method string) int) {
	t.Helper()
	server := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "1"}, nil)
	server.AddTool(tool("echo"), func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "ok"}}}, nil
	})
	mcp := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil)
	var mu sync.Mutex
	seen := map[string]int{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		var msg struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &msg)
		mu.Lock()
		seen[msg.Method]++
		n := seen[msg.Method]
		mu.Unlock()
		if msg.Method == "tools/call" && limit != nil && limit(n) {
			w.Header().Set("Retry-After", "7")
			http.Error(w, "Quota exceeded for project 123", http.StatusTooManyRequests)
			return
		}
		mcp.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s.URL, func(method string) int {
		mu.Lock()
		defer mu.Unlock()
		return seen[method]
	}
}

// Many calls of one tool share one session: the connector is sent one
// request per call, not a session's worth.
func TestManyCallsShareOneSession(t *testing.T) {
	t.Parallel()
	url, seen := counted(t, nil)
	err := newClient().CallTools(ctx, client.Target{URL: url}, "tok", "echo", func(call client.CallFunc) error {
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := call(ctx, json.RawMessage(`{}`))
				if err == nil && (res.IsError || len(res.Content) != 1) {
					err = errors.New("an unexpected result")
				}
				errs[i] = err
			}()
		}
		wg.Wait()
		return errors.Join(errs...)
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen("initialize") != 1 || seen("tools/list") != 1 || seen("tools/call") != 8 {
		t.Errorf("%d initialize, %d tools/list, %d tools/call; want 1, 1, 8", seen("initialize"), seen("tools/list"), seen("tools/call"))
	}
}

// HTTP 429 is its own class, with the wait the connector named and never
// what it wrote. It is one call's failure: the session's next call is
// answered.
func TestARateLimitedCallSaysHowLongToWait(t *testing.T) {
	t.Parallel()
	url, _ := counted(t, func(call int) bool { return call == 1 })
	var first, second error
	err := newClient().CallTools(ctx, client.Target{URL: url}, "tok", "echo", func(call client.CallFunc) error {
		_, first = call(ctx, json.RawMessage(`{}`))
		_, second = call(ctx, json.RawMessage(`{}`))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var rl *client.RateLimitedError
	if !errors.As(first, &rl) || rl.RetryAfter != 7*time.Second || !errors.Is(first, client.ErrUpstream) || strings.Contains(first.Error(), "Quota") {
		t.Errorf("the limited call: %v", first)
	}
	if second != nil {
		t.Errorf("the call after it: %v", second)
	}

	// A single call is classed the same way.
	url, _ = counted(t, func(int) bool { return true })
	if _, err := newClient().CallTool(ctx, client.Target{URL: url}, "tok", "echo", nil); !errors.As(err, &rl) || rl.RetryAfter != 7*time.Second {
		t.Errorf("a single limited call: %v", err)
	}
}

// answering serves an MCP server whose answer to method is answer (status
// and JSON body) instead of its own; discover400 also refuses the SDK's
// server/discover probe with an HTTP 400, as a server that does not speak
// MCP 2026-07-28 may.
func answering(t *testing.T, discover400 bool, method string, status int, answer func(id json.RawMessage) string) string {
	t.Helper()
	server := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "1"}, nil)
	server.AddTool(tool("echo"), func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{}, nil
	})
	mcp := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(body, &msg)
		switch {
		case discover400 && msg.Method == "server/discover":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":null,"error":{"code":-32601,"message":"method_not_found"}}`)
		case msg.Method == method:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, answer(msg.ID))
		default:
			mcp.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s.URL
}

// The SDK first probes with server/discover and, when that fails, starts
// the session with initialize instead. The probe's failure is not the
// call's: a later failure is not reported with the probe's status.
func TestTheDiscoverProbesFailureIsNotTheReason(t *testing.T) {
	t.Parallel()
	url := answering(t, true, "tools/list", http.StatusOK, func(id json.RawMessage) string {
		return `{"jsonrpc":"2.0","id":` + string(id) + `,"error":{"code":-32603,"message":"internal_error"}}`
	})
	_, err := newClient().ListTools(ctx, client.Target{URL: url}, "tok")
	if !errors.Is(err, client.ErrUpstream) || strings.Contains(err.Error(), "HTTP 400") {
		t.Fatalf("err %v, want an upstream failure without the probe's HTTP 400", err)
	}
	if _, err := newClient().CallTool(ctx, client.Target{URL: answering(t, true, "", 0, nil)}, "tok", "echo", nil); err != nil {
		t.Fatalf("a call after a failed probe: %v", err)
	}
}

// A 4xx answer says why in the error, for the log: its JSON-RPC
// error.message (top level, as Slack's, or under "error"), its "error"
// text, else the start of its body; printable ASCII only, tokens and
// bearers masked, at most 200 characters.
func TestA4xxSaysWhatTheConnectorAnswered(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]string{
		`{"code":-32600,"message":"App is not enabled for Slack MCP server access. Please enable it here: https://api.slack.com/apps/<app id>/app-assistant"}`: "HTTP 400: App is not enabled for Slack MCP server access. Please enable it here: https://api.slack.com/apps/<app id>/app-assistant",
		`{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"invalid_request"}}`:                                                                      "HTTP 400: invalid_request",
		`{"ok":false,"error":"invalid_arguments"}`:                                    "HTTP 400: invalid_arguments",
		`{"error":"token xoxp-1234-5678-abcdef was sent as Bearer xoxb-99 by alice"}`: "HTTP 400: token [masked] was sent as [masked] by alice",
		`{"message":"caf\u00e9\tclosed\u0007"}`:                                       "HTTP 400: caf closed",
		`{"message":"` + strings.Repeat("a", 300) + `"}`:                              "HTTP 400: " + strings.Repeat("a", 200),
		`not json`:           "HTTP 400: not json",
		`{"detail":"quota"}`: `HTTP 400: {"detail":"quota"}`,
		``:                   "HTTP 400",
	} {
		url := answering(t, false, "initialize", http.StatusBadRequest, func(json.RawMessage) string { return body })
		_, err := newClient().ListTools(ctx, client.Target{URL: url}, "tok-1")
		if !errors.Is(err, client.ErrUpstream) || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("body %s: err %v, want it to end with %q", body, err, want)
		}
	}
}

// A target with a header sends the credential as that header's whole value
// and no Authorization header: a service that takes an API key in its own
// header.
func TestATargetsHeaderCarriesTheCredential(t *testing.T) {
	t.Parallel()
	fake := connectorstest.NewConnector(t, "tok-alice")
	fake.AcceptKey("X-Api-Key", "key-1")
	c := newClient()
	if _, err := c.CallTool(ctx, client.Target{URL: fake.URL, Header: "X-Api-Key"}, "key-1", "echo", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CallTool(ctx, client.Target{URL: fake.URL, Header: "X-Api-Key"}, "tok-alice", "echo", json.RawMessage(`{}`)); !errors.Is(err, client.ErrUnauthorized) {
		t.Fatalf("a bearer sent in the key's header = %v, want unauthorized", err)
	}
	calls := fake.Calls()
	if len(calls) != 1 || calls[0].Key != "key-1" || calls[0].Bearer != "" {
		t.Fatalf("calls %+v", calls)
	}
}

// The credential a call carried is masked wherever the connector's answer
// repeats it, whatever it looks like, before the answer is cut short.
func TestA4xxNeverRepeatsTheCredential(t *testing.T) {
	t.Parallel()
	key := "plain-key-" + strings.Repeat("z", 20)
	url := answering(t, false, "initialize", http.StatusBadRequest, func(json.RawMessage) string {
		return `{"message":"bad key ` + key + " " + strings.Repeat("a", 190) + " and " + key[:15] + `"}`
	})
	_, err := newClient().ListTools(ctx, client.Target{URL: url, Header: "X-Api-Key"}, key)
	if err == nil || strings.Contains(err.Error(), "plain-key") || !strings.Contains(err.Error(), "bad key [masked]") {
		t.Fatalf("err %v repeats the key", err)
	}
}

// The credential is masked in a 4xx answer also when the answer escapes
// it as JSON does.
func TestA4xxNeverRepeatsAnEscapedCredential(t *testing.T) {
	t.Parallel()
	key := "abc/def+ghi-" + strings.Repeat("z", 20)
	url := answering(t, false, "initialize", http.StatusBadRequest, func(json.RawMessage) string {
		return `{"errors":[{"detail":"invalid key ` + strings.ReplaceAll(key, "/", `\/`) + `"}]}`
	})
	_, err := newClient().ListTools(ctx, client.Target{URL: url, Header: "X-Api-Key"}, key)
	if err == nil || strings.Contains(err.Error(), "def+ghi") {
		t.Fatalf("err %v repeats the key", err)
	}
}
