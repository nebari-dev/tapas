package appmcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/appidentity"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

type oneApp struct{ app *model.App }

func (o oneApp) Get(_ context.Context, id string) (model.App, error) {
	if id != o.app.ID {
		return model.App{}, store.ErrNotFound
	}
	return *o.app, nil
}

func (o oneApp) ListAll(context.Context) ([]model.App, error) { return []model.App{*o.app}, nil }

type anyTemplate struct{}

func (anyTemplate) Get(_ context.Context, name string) (model.Template, error) {
	return model.Template{Name: name, Spec: model.TemplateSpec{MaxSharing: model.AccessPublic}}, nil
}

type noConnectors struct{}

func (noConnectors) ListEnabled(context.Context) ([]connectors.Connector, error) { return nil, nil }
func (noConnectors) BySlug(context.Context, string) (connectors.Connector, error) {
	return connectors.Connector{}, store.ErrNotFound
}

// sourceFixture is alice's running app "notes", serving its tools at /mcp
// from backend, as the app connectors see it.
type sourceFixture struct {
	app    *model.App
	conn   connectors.Connector
	tokens connectors.TokenSource
	fwd    client.Forwarder
}

var alice = authz.Principal{ID: "alice-1", Username: "alice", Email: "alice@example.com"}

func newSourceFixture(t *testing.T, backend http.Handler, limit ratelimit.Spec) *sourceFixture {
	t.Helper()
	srv := httptest.NewServer(backend)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	app := &model.App{ID: "a-1", Owner: "alice-1", Name: "notes", Template: "web", ToolsPath: "/mcp", Status: model.AppStatus{Phase: "Running"}}
	s := New(Config{
		Apps: oneApp{app}, Templates: anyTemplate{},
		Resolve: func(context.Context, *model.App, *model.Template) (Backend, error) {
			return Backend{URL: u, Prefix: "/u/alice/notes"}, nil
		},
		AppURL:   func(a *model.App) string { return "https://platform.example.com/u/alice/" + a.Name + "/" },
		Identity: &appidentity.Identity{},
		Limit:    limit,
	})
	conns, tokens, fwd := s.Wrap(noConnectors{}, nil, nil)
	all, err := conns.ListEnabled(context.Background())
	if err != nil || len(all) != 1 {
		t.Fatalf("connectors %v %v", all, err)
	}
	return &sourceFixture{app: app, conn: all[0], tokens: tokens, fwd: fwd}
}

func (f *sourceFixture) bearer(t *testing.T, who authz.Principal) string {
	t.Helper()
	b, err := f.tokens.(interface {
		TokenFor(context.Context, connectors.Connector, connectors.Caller) (string, error)
	}).TokenFor(context.Background(), f.conn, connectors.Caller{Principal: who})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mcpServer() http.Handler {
	server := sdk.NewServer(&sdk.Implementation{Name: "notes", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{Name: "lookup", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "ok"}}}, nil
	})
	return sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil)
}

// The gateway sends an app's calls to that app's backend at its prefix and
// tools path, and follows no redirect it answers with.
func TestAnAppsRedirectIsNotFollowed(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	t.Cleanup(other.Close)
	var paths []string
	f := newSourceFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		http.Redirect(w, r, other.URL+"/mcp", http.StatusTemporaryRedirect)
	}), ratelimit.Spec{})
	_, err := f.fwd.ListTools(context.Background(), client.Target{URL: f.conn.URL}, f.bearer(t, alice))
	if err == nil || elsewhere.Load() != 0 {
		t.Fatalf("listing: %v, the redirect's target got %d requests", err, elsewhere.Load())
	}
	if len(paths) == 0 || paths[0] != "/u/alice/notes/mcp" {
		t.Fatalf("the app got %v", paths)
	}
}

// Only an address the app offers its tools at reaches it: another path,
// another app, a query or an identity made for another app is refused
// before anything is sent.
func TestOnlyTheAppsOwnToolsPathIsReached(t *testing.T) {
	var got atomic.Int32 // MCP messages; a session's closing DELETE may come late
	inner := mcpServer()
	f := newSourceFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			got.Add(1)
		}
		inner.ServeHTTP(w, r)
	}), ratelimit.Spec{})
	ctx := context.Background()
	bearer := f.bearer(t, alice)
	if _, err := f.fwd.ListTools(ctx, client.Target{URL: f.conn.URL}, bearer); err != nil {
		t.Fatalf("the app's own path: %v", err)
	}
	reached := got.Load()
	otherAud, _ := (&appidentity.Identity{}).Mint(ctx, "https://platform.example.com/u/alice/other/", alice)
	for _, tc := range []struct{ target, bearer string }{
		{"app://a-1/admin", bearer},
		{"app://a-2/mcp", bearer},
		{"app://a-1/mcp?x=1", bearer},
		{f.conn.URL, otherAud},
		{f.conn.URL, ""},
	} {
		if _, err := f.fwd.ListTools(ctx, client.Target{URL: tc.target}, tc.bearer); err == nil {
			t.Errorf("%s with %.10q was sent", tc.target, tc.bearer)
		}
	}
	if got.Load() != reached {
		t.Fatalf("the app got %d more requests", got.Load()-reached)
	}
}

// A stopped app is answered at once, without asking it; one person's many
// calls are slowed without slowing another's.
func TestStoppedAndBusyAppsAnswerAtOnce(t *testing.T) {
	f := newSourceFixture(t, mcpServer(), ratelimit.Spec{Every: time.Hour, Burst: 2})
	ct := f.tokens.(interface {
		TokenFor(context.Context, connectors.Connector, connectors.Caller) (string, error)
	})
	ctx := context.Background()
	for range 2 {
		f.bearer(t, alice)
	}
	if _, err := ct.TokenFor(ctx, f.conn, connectors.Caller{Principal: alice}); !errors.Is(err, connectors.ErrUnavailable) {
		t.Fatalf("a third call within the limit: %v", err)
	}
	carol := authz.Principal{ID: "carol-1", Username: "carol"}
	f.app.Sharing = model.Sharing{Access: model.AccessPublic}
	f.bearer(t, carol)

	f.app.Status.Phase = "Stopped"
	if _, err := ct.TokenFor(ctx, f.conn, connectors.Caller{Principal: carol}); !errors.Is(err, connectors.ErrNotConnected) {
		t.Fatalf("a stopped app: %v", err)
	}
}
