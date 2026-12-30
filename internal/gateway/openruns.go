package gateway

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// openRuns keeps what is private out of the answers an app gives in the
// open (store.OpenRuns): each request of the app's for anything private
// turns its runs private before it is answered. Which run asked is not
// asked: the app could say another.
type openRuns struct {
	runs    *store.OpenRuns
	now     func() time.Time
	product string
}

func openRunsOf(cfg Config) openRuns {
	o := openRuns{now: cfg.Now, product: "Tapas"}
	if cfg.Store != nil {
		o.runs = cfg.Store.OpenRuns()
	}
	if cfg.Branding != nil {
		o.product = cfg.Branding.ShortName()
	}
	if o.now == nil {
		o.now = time.Now
	}
	return o
}

// private marks app's runs private because it asks for needs.
func (o openRuns) private(ctx context.Context, app token.App, needs string) error {
	return o.runs.Private(ctx, store.OpenRunApp(app.Namespace, app.Name), needs, o.now())
}

// any reports whether app answers in the open now; also when that cannot be
// told.
func (o openRuns) any(ctx context.Context) bool {
	tok, ok := authn.APIToken(ctx)
	if !ok || tok.App == nil {
		return false
	}
	open, err := o.runs.Any(ctx, store.OpenRunApp(tok.App.Namespace, tok.App.Name), o.now())
	if err != nil {
		slog.Error("open runs", "err", err)
	}
	return open || err != nil
}

// openRoutes are the API's routes an app may ask while it answers in the
// open: what it takes to make, change, start and look into apps and jobs,
// as the agents' guide teaches, and the model that answers. Every other
// route is private, those here with false among them: they lie under one
// that is open.
var openRoutes = map[string]bool{
	agentproxy.Route + "/":      true,
	"POST " + chat.PrivateRoute: true,
	"GET /api/me":               true,
	"GET /api/info":             true,
	"GET /api/branding":         true,
	"GET /api/openapi.json":     true,
	"GET /api/templates":        true,
	"GET /api/sizes":            true,
	"GET /api/idle-stop":        true,
	"GET /api/environments":     true,
	"GET /api/engines":          true,
	"POST /api/plans":           true,

	"/api/workspaces":                  true,
	"/api/workspaces/{name}":           true,
	"/api/workspaces/{name}/{rest...}": true,
	"/api/workspaces/export":           false,
	"/api/workspaces/report/{rest...}": false,

	"/api/jobs":                       true,
	"/api/jobs/{name}":                true,
	"/api/jobs/{name}/{rest...}":      true,
	"/api/jobs/{name}/runs/{rest...}": false,
}

// guard has next answer an app's request only once the app's runs are
// private, unless the request is for one of openRoutes. The person is told
// of it by the route's summary in doc.
func (o openRuns) guard(doc *huma.OpenAPI, next http.Handler) http.Handler {
	routes, summaries := http.NewServeMux(), http.NewServeMux()
	for pattern := range openRoutes {
		routes.HandleFunc(pattern, func(http.ResponseWriter, *http.Request) {})
	}
	said := map[string]string{}
	for path, item := range doc.Paths {
		for method, op := range map[string]*huma.Operation{
			http.MethodGet: item.Get, http.MethodPost: item.Post, http.MethodPut: item.Put, http.MethodPatch: item.Patch, http.MethodDelete: item.Delete,
		} {
			if op != nil && op.Summary != "" {
				pattern := method + " " + path
				said[pattern] = op.Summary
				summaries.HandleFunc(pattern, func(http.ResponseWriter, *http.Request) {})
			}
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := authn.APIToken(r.Context())
		if _, pattern := routes.Handler(r); !ok || tok.App == nil || openRoutes[pattern] {
			next.ServeHTTP(w, r)
			return
		}
		needs := o.product
		if _, pattern := summaries.Handler(r); said[pattern] != "" {
			needs += " (" + said[pattern] + ")"
		}
		if err := o.private(r.Context(), *tok.App, needs); err != nil {
			slog.Error("a request was not marked private", "path", r.URL.Path, "err", err)
			problem.Write(w, http.StatusInternalServerError, reasons.Msg(reasons.MsgServerError))
			return
		}
		next.ServeHTTP(w, r)
	})
}
