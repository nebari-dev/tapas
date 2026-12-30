package broker_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/appidentity"
	"github.com/nebari-dev/javo/internal/appmcp"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// The broker's token source and forwarder as the gateway builds them with
// app tools on: wrapped by internal/appmcp, which adds one app, bob's
// "notes", shared with everyone signed in and serving a tool "note" at
// /mcp. What a connector's shared connection promises holds behind it.

// notesApp is the app's own MCP server, and what it was sent.
type notesApp struct {
	mu   sync.Mutex
	seen []http.Header
	url  *url.URL
}

func newNotesApp(t *testing.T) *notesApp {
	t.Helper()
	a := &notesApp{}
	server := sdk.NewServer(&sdk.Implementation{Name: "notes", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{Name: "note", InputSchema: map[string]any{"type": "object"}, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "noted"}}}, nil
		})
	h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.seen = append(a.seen, r.Header.Clone())
		a.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	a.url, _ = url.Parse(srv.URL)
	return a
}

func (a *notesApp) headers() []http.Header {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]http.Header(nil), a.seen...)
}

type oneApp struct{ app model.App }

func (o oneApp) Get(_ context.Context, id string) (model.App, error) {
	if id != o.app.ID {
		return model.App{}, store.ErrNotFound
	}
	return o.app, nil
}

func (o oneApp) ListAll(context.Context) ([]model.App, error) { return []model.App{o.app}, nil }

type webTemplate struct{}

func (webTemplate) Get(_ context.Context, name string) (model.Template, error) {
	return model.Template{Name: name, Spec: model.TemplateSpec{MaxSharing: model.AccessSignedIn}}, nil
}

// withAppTools is the fixture option that wraps the broker's parts as the
// gateway does with app tools on, and the app it adds.
func withAppTools(t *testing.T) (func(broker.Connectors, connectors.TokenSource, client.Forwarder) (broker.Connectors, connectors.TokenSource, client.Forwarder), *notesApp) {
	t.Helper()
	notes := newNotesApp(t)
	src := appmcp.New(appmcp.Config{
		Apps: oneApp{model.App{
			ID: "a-1", Owner: "bob", Name: "notes", DisplayName: "Notes", Template: "web", ToolsPath: "/mcp",
			Sharing: model.Sharing{Access: model.AccessSignedIn}, Status: model.AppStatus{Phase: "Running"},
		}},
		Templates: webTemplate{},
		Resolve: func(context.Context, *model.App, *model.Template) (appmcp.Backend, error) {
			return appmcp.Backend{URL: notes.url}, nil
		},
		AppURL:   func(*model.App) string { return "https://tapas.example.org/u/bob/notes/" },
		Identity: &appidentity.Identity{},
	})
	return src.Wrap, notes
}

func sharedBehindAppTools(t *testing.T) (*fixture, *notesApp) {
	t.Helper()
	wrap, notes := withAppTools(t)
	return keyedFixtureWith(t, teamKey, options{wrap: wrap}), notes
}

// A shared connection still serves its group with app tools on: the call
// goes out with the shared key in its header, and the audit row says the
// shared connection was used.
func TestTheSharedConnectionWorksWithAppToolsOn(t *testing.T) {
	t.Parallel()
	f, _ := sharedBehindAppTools(t)
	bob := person("bob", "sales", "team")
	if res := call(t, f, bob, "fake__echo", `{"text":"hi"}`); res.IsError {
		t.Fatalf("echo %+v", res)
	}
	if calls := f.fake.Calls(); len(calls) != 1 || calls[0].Key != teamKey || calls[0].Bearer != "" {
		t.Fatalf("calls %+v", calls)
	}
	if _, d := lastCall(t, f.db); d["connection"] != "shared" || d["outcome"] != "ok" {
		t.Fatalf("audit %v", d)
	}
}

// An app's call gets the app's identity and nothing of a connector's
// connection: no shared key, and the audit row names no shared connection.
func TestAnAppCallGetsOnlyTheAppsIdentity(t *testing.T) {
	t.Parallel()
	f, notes := sharedBehindAppTools(t)
	bob := person("bob", "sales", "team")
	name := appmcp.Slug("a-1") + "__note"
	if res := call(t, f, bob, name, `{}`); res.IsError || text(t, res) != "noted" {
		t.Fatalf("note %+v", res)
	}
	var called bool
	for _, h := range notes.headers() {
		if h.Get("X-Api-Key") != "" || strings.Contains(strings.Join(headerValues(h), " "), teamKey) {
			t.Fatalf("the app was sent the shared key: %v", h)
		}
		if h.Get("Authorization") != "" {
			if h.Get("X-Tapas-Id") != "bob" || !strings.HasPrefix(h.Get("Authorization"), "Bearer ey") {
				t.Fatalf("the app's call: %v", h)
			}
			called = true
		}
	}
	if !called {
		t.Fatal("no request of the call named its caller")
	}
	if row, d := lastCall(t, f.db); row.ObjectName != appmcp.Slug("a-1") || d["connection"] == "shared" {
		t.Fatalf("audit %s %v", row.ObjectName, d)
	}
}

func headerValues(h http.Header) []string {
	var out []string
	for _, v := range h {
		out = append(out, v...)
	}
	return out
}

// The shared key a connector repeats in its answer is masked with app tools
// on, as without.
func TestTheSharedKeyIsMaskedWithAppToolsOn(t *testing.T) {
	t.Parallel()
	f, _ := sharedBehindAppTools(t)
	f.fake.AddAnswer("echo", `{"whoami":"key `+teamKey+`"}`)
	res := call(t, f, person("bob", "sales", "team"), "fake__echo", `{}`)
	if got := text(t, res); res.IsError || strings.Contains(got, teamKey) || !strings.Contains(got, "[masked]") {
		t.Fatalf("answer %q", got)
	}
}

// A write planned through the shared connection stays pinned to it with app
// tools on: once the person's calls move to their own connection, approving
// it sends nothing; back on the shared one, it goes out with the key.
func TestAWritePinnedToTheSharedConnectionWithAppToolsOn(t *testing.T) {
	t.Parallel()
	f, _ := sharedBehindAppTools(t)
	if err := f.vault.Put(ctx, admin, f.conn, "alice", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	if err := f.vault.SetUseShared(ctx, admin, f.conn, "alice", true); err != nil {
		t.Fatal(err)
	}
	alice := person("alice", "sales", "team")
	pl, err := as(f, alice).Plan(ctx, proposal(`{"text":"hello"}`))
	if err != nil || !strings.Contains(pl.Summary, "shared connection") {
		t.Fatalf("plan %+v, %v", pl, err)
	}
	if err := f.vault.SetUseShared(ctx, admin, f.conn, "alice", false); err != nil {
		t.Fatal(err)
	}
	browser := alice
	browser.Token, browser.Client = token.Token{}, ""
	if err := as(f, browser).Apply(ctx, pl.Proposal); kind(t, err) != broker.RefusedChanged || len(f.fake.Calls()) != 0 {
		t.Fatalf("apply after moving off the shared one = %v, calls %v", err, f.fake.Calls())
	}
	if err := f.vault.SetUseShared(ctx, admin, f.conn, "alice", true); err != nil {
		t.Fatal(err)
	}
	if err := as(f, browser).Apply(ctx, pl.Proposal); err != nil {
		t.Fatal(err)
	}
	if calls := f.fake.Calls(); len(calls) != 1 || calls[0].Key != teamKey {
		t.Fatalf("calls %+v", calls)
	}
}

// staleShared is a connector's shared connection whose first bearer the
// connector refuses; replacing it, on the connection named, gives one it
// takes.
type staleShared struct {
	mu       sync.Mutex
	replaced []connectors.Via
}

func (s *staleShared) Token(context.Context, connectors.Connector, string) (string, error) {
	return "", connectors.ErrNotConnected
}

func (s *staleShared) TokenVia(context.Context, connectors.Connector, connectors.Caller) (string, connectors.Via, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.replaced) == 0 {
		return "stale", connectors.Via{Shared: true}, nil
	}
	return bearer, connectors.Via{Shared: true}, nil
}

func (s *staleShared) InvalidateVia(_ context.Context, _ connectors.Connector, _ connectors.Caller, via connectors.Via, refused string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if refused != "stale" {
		return nil
	}
	s.replaced = append(s.replaced, via)
	return nil
}

// A shared bearer the connector refuses is replaced, with app tools on, on
// the shared connection, and the call goes out once more with the new one.
func TestARefusedSharedTokenIsReplacedWithAppToolsOn(t *testing.T) {
	t.Parallel()
	wrap, _ := withAppTools(t)
	stale := &staleShared{}
	f := newFixture(t, options{tokens: stale, wrap: wrap})
	if res := call(t, f, alice(), "fake__echo", `{}`); res.IsError {
		t.Fatalf("echo %+v", res)
	}
	if len(stale.replaced) != 1 || !stale.replaced[0].Shared {
		t.Fatalf("replaced %+v", stale.replaced)
	}
	if calls := f.fake.Calls(); len(calls) != 1 || calls[0].Bearer != bearer {
		t.Fatalf("calls %+v", calls)
	}
}
