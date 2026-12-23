package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/mcp"
)

// fakeBroker offers one tool and answers every connector call itself,
// recording who called.
type fakeBroker struct {
	mu      sync.Mutex
	callers []connectors.Caller
	names   []string
	none    bool // Tools offers nothing
}

func (b *fakeBroker) Tools(_ context.Context, c connectors.Caller) []*sdk.Tool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.callers = append(b.callers, c)
	if b.none {
		return nil
	}
	return []*sdk.Tool{{Name: "fake__echo", Description: "Fake: echo", InputSchema: map[string]any{"type": "object"}}}
}

func (b *fakeBroker) Call(_ context.Context, c connectors.Caller, name string, args json.RawMessage) (*sdk.CallToolResult, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.names = append(b.names, name)
	b.callers = append(b.callers, c)
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "from " + name + " " + string(args)}}}, true
}

type bearer struct{ tok string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return http.DefaultTransport.RoundTrip(r)
}

func serve(t *testing.T, b mcp.Broker) *sdk.ClientSession {
	t.Helper()
	return serveWith(t, b, http.NotFoundHandler(), "")
}

func serveWith(t *testing.T, b mcp.Broker, api http.Handler, publicURL string) *sdk.ClientSession {
	t.Helper()
	return serveAs(t, b, api, publicURL, connectors.Caller{
		Principal: authz.Principal{ID: "alice"}, Token: token.Token{ID: "t-1", Owner: "alice"},
	})
}

// serveAs serves b to a client whose every request is caller's.
func serveAs(t *testing.T, b mcp.Broker, api http.Handler, publicURL string, caller connectors.Caller) *sdk.ClientSession {
	t.Helper()
	verify := func(_ context.Context, raw string, _ *http.Request) (*auth.TokenInfo, error) {
		info := &auth.TokenInfo{UserID: caller.Principal.ID, Scopes: []string{mcp.ScopeRead}}
		mcp.SetCaller(info, caller)
		return info, nil
	}
	h := mcp.NewHandler(mcp.Config{
		API: api, Doc: &huma.OpenAPI{}, Verify: verify, Broker: b, PublicURL: publicURL,
		Actions: []actions.Info{{ID: actions.Stop, Summary: "Stop an app"}},
	})
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c := sdk.NewClient(&sdk.Implementation{Name: "claude-code", Version: "1"}, nil)
	cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{
		Endpoint: s.URL, HTTPClient: &http.Client{Transport: bearer{"tok"}}, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// The broker's tools are listed next to Tapas's own, for the caller the
// bearer check found, and a connector tool's call goes to the broker.
func TestBrokerToolsAreListedAndCalled(t *testing.T) {
	t.Parallel()
	b := &fakeBroker{}
	cs := serve(t, b)
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tl := range list.Tools {
		names[tl.Name] = true
	}
	if !names["fake__echo"] || !names["stop_workspace"] {
		t.Fatalf("tools %v", names)
	}
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "fake__echo", Arguments: map[string]any{"a": 1}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Content[0].(*sdk.TextContent).Text; got != `from fake__echo {"a":1}` {
		t.Fatalf("call answered %q", got)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.callers {
		if c.Principal.ID != "alice" || c.Token.ID != "t-1" || c.Client != "claude-code" {
			t.Fatalf("caller %+v", c)
		}
	}
}

// A job's connectors token is offered the broker's tools and the run tools
// alone, never Tapas's other tools: its calls are the connector calls on the
// job's list and its run's own. Every other caller is offered the broker's
// tools and Tapas's, never the run tools.
func TestAJobIsListedOnlyTheBrokersTools(t *testing.T) {
	t.Parallel()
	job := connectors.Caller{
		Principal: authz.Principal{ID: "alice"},
		Token:     token.Token{ID: "jt-1", Owner: "alice", Scope: token.ScopeConnectors, Job: "job-1"},
		Job:       &connectors.JobCaller{ID: "job-1", Run: "run-1", Attempt: "a-1"},
	}
	person := connectors.Caller{Principal: authz.Principal{ID: "alice"}, Token: token.Token{ID: "t-1", Owner: "alice"}}
	// A connectors token whose job caller was not set is still a job's
	// token: never offered Tapas's own tools.
	noJob := connectors.Caller{
		Principal: authz.Principal{ID: "alice"},
		Token:     token.Token{ID: "jt-2", Owner: "alice", Scope: token.ScopeConnectors, Job: "job-1"},
	}
	runs := []string{mcp.ToolAskPerson, mcp.ToolGetQuestion, mcp.ToolRunInfo, mcp.ToolSetResult, mcp.ToolStateDelete, mcp.ToolStateGet, mcp.ToolStateList, mcp.ToolStateSet, mcp.ToolTellPerson}
	for _, tc := range []struct {
		name   string
		caller connectors.Caller
		none   bool // the broker offers nothing (a void grant)
		want   []string
	}{
		{name: "a job's connectors token", caller: job, want: append([]string{mcp.ToolAskPerson, "fake__echo"}, runs[1:]...)},
		{name: "a job's connectors token offered nothing", caller: job, none: true, want: runs},
		{name: "a person's token", caller: person, want: []string{"fake__echo", "stop_workspace"}},
		{name: "a connectors token with no job caller", caller: noJob, want: append([]string{mcp.ToolAskPerson, "fake__echo"}, runs[1:]...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := &fakeBroker{none: tc.none}
			cs := serveAs(t, b, http.NotFoundHandler(), "", tc.caller)
			list, err := cs.ListTools(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			got := []string{}
			for _, tl := range list.Tools {
				if tl.Name == "fake__echo" || tl.Name == "stop_workspace" || slices.Contains(runs, tl.Name) || tc.caller.Job != nil || tc.caller.Token.Scope == token.ScopeConnectors {
					got = append(got, tl.Name)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("tools %v, want %v", got, tc.want)
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			if len(b.callers) != 1 || b.callers[0].Job != tc.caller.Job {
				t.Fatalf("broker asked for %+v", b.callers)
			}
		})
	}
}

// Tapas's own tools never get to the broker, and the broker is never
// asked without a caller.
func TestOwnToolsDoNotReachTheBroker(t *testing.T) {
	t.Parallel()
	b := &fakeBroker{}
	cs := serve(t, b)
	if _, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "stop_workspace", Arguments: map[string]any{"name": "sales"}}); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.names) != 0 {
		t.Fatalf("broker got %v", b.names)
	}
}

// proposingBroker proposes every call it gets as a plan, through the
// caller's Propose, and answers what became of it.
type proposingBroker struct{ fakeBroker }

func (b *proposingBroker) Call(ctx context.Context, c connectors.Caller, name string, _ json.RawMessage) (*sdk.CallToolResult, bool) {
	if c.Propose == nil {
		return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "no proposer"}}}, true
	}
	p, err := c.Propose(ctx, actions.Proposal{Action: actions.ConnectorCall, Target: name, Params: map[string]string{"arguments": `{"a":1}`}})
	text := p.ID + " " + p.ApproveURL
	var refused *connectors.ProposalRefused
	if errors.As(err, &refused) {
		text = "refused: " + refused.Text
	} else if err != nil {
		text = "error: " + err.Error()
	}
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}, true
}

// A connector call is proposed as a request to POST /api/plans carrying
// the agent's own Authorization header and naming the agent as its source;
// the route's refusal reaches the broker as its words.
func TestTheBrokerProposesThroughThePlansRoute(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var auths, bodies []string
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		auths, bodies = append(auths, r.Header.Get("Authorization")), append(bodies, r.Method+" "+r.URL.Path+" "+string(body))
		n := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n > 1 {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"title":"This API token can only read."}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"p-1","state":"pending"}`))
	})
	cs := serveWith(t, &proposingBroker{}, api, "https://tapas.example.org")
	if got := callText(t, cs, "fake__post"); got != "p-1 https://tapas.example.org/approvals/p-1" {
		t.Fatalf("proposed: %q", got)
	}
	if got := callText(t, cs, "fake__post"); got != "refused: This API token can only read." {
		t.Fatalf("refused: %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	want := `POST /api/plans {"proposal":{"action":"connector-call","target":"fake__post","params":{"arguments":"{\"a\":1}"}},"source":"mcp:claude-code"}`
	if auths[0] != "Bearer tok" || bodies[0] != want {
		t.Fatalf("request %q %q", auths[0], bodies[0])
	}
}

func callText(t *testing.T, cs *sdk.ClientSession, name string) string {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(*sdk.TextContent).Text
}

// notifyingBroker tells the caller "held" when it may, and answers whether
// it could.
type notifyingBroker struct{ fakeBroker }

func (b *notifyingBroker) Call(ctx context.Context, c connectors.Caller, _ string, _ json.RawMessage) (*sdk.CallToolResult, bool) {
	text := "no way to tell"
	if c.Notify != nil {
		text = "told"
		if err := c.Notify(ctx, "held"); err != nil {
			text = err.Error()
		}
	}
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}, true
}

// holding sets HoldHeader on every request.
type holding struct{ value string }

func (h holding) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer tok")
	if h.value != "" {
		r.Header.Set(mcp.HoldHeader, h.value)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// A client that set HoldHeader and gave a progress token can be told about
// its call while the call is open; any other client cannot.
func TestOnlyAClientThatAskedToWaitIsNotified(t *testing.T) {
	t.Parallel()
	verify := func(context.Context, string, *http.Request) (*auth.TokenInfo, error) {
		info := &auth.TokenInfo{UserID: "alice", Scopes: []string{mcp.ScopeRead}}
		mcp.SetCaller(info, connectors.Caller{Principal: authz.Principal{ID: "alice"}, Token: token.Token{ID: "t-1", Owner: "alice"}})
		return info, nil
	}
	s := httptest.NewServer(mcp.NewHandler(mcp.Config{API: http.NotFoundHandler(), Doc: &huma.OpenAPI{}, Verify: verify, Broker: &notifyingBroker{}}))
	t.Cleanup(s.Close)
	for _, tc := range []struct {
		name, header string
		token        any
		want         string
		told         bool
	}{
		{"asked with a token", mcp.HoldApproval, "p-1", "told", true},
		{"asked without a token", mcp.HoldApproval, nil, "no way to tell", false},
		{"did not ask", "", "p-1", "no way to tell", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			told := make(chan string, 1)
			c := sdk.NewClient(&sdk.Implementation{Name: "pi", Version: "1"}, &sdk.ClientOptions{
				ProgressNotificationHandler: func(_ context.Context, req *sdk.ProgressNotificationClientRequest) {
					told <- req.Params.Message
				},
			})
			cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{
				Endpoint: s.URL, HTTPClient: &http.Client{Transport: holding{tc.header}}, MaxRetries: -1,
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer cs.Close()
			params := &sdk.CallToolParams{Name: "fake__post", Arguments: map[string]any{}}
			if tc.token != nil {
				params.SetProgressToken(tc.token)
			}
			res, err := cs.CallTool(context.Background(), params)
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Content[0].(*sdk.TextContent).Text; got != tc.want {
				t.Fatalf("answer %q, want %q", got, tc.want)
			}
			select {
			case m := <-told:
				if !tc.told || m != "held" {
					t.Fatalf("told %q", m)
				}
			case <-time.After(200 * time.Millisecond):
				if tc.told {
					t.Fatal("the client was not told")
				}
			}
		})
	}
}
