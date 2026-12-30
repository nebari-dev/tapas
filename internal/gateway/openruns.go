package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/agenthelper"
	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/confine"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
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
	// apps says which of the person's apps the answer may work on.
	apps confine.Apps
}

func openRunsOf(cfg Config) openRuns {
	o := openRuns{now: cfg.Now, product: "Tapas", apps: confine.Apps{DB: cfg.Store, Lock: cfg.LockAgents, Settle: cfg.ConfineSettle}}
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

// rule decides whether an answer others read may get what r asks for on
// app, the asking app: false marks it private first. What it needs for that
// to hold (an app confined to its own folder) it has done by then.
type rule func(ctx context.Context, o openRuns, r *http.Request, app *model.App) (bool, *http.Request, error)

// openRoutes are the API's routes an app may ask while it answers in the
// open: what it takes to make, change, start and look into apps, as the
// agents' guide teaches, and the model that answers. Every other route is
// private, also one named here as never: it lies under one that is open.
var openRoutes = map[string]rule{
	agentproxy.Route + "/":      always,
	"POST " + chat.PrivateRoute: always,
	"POST " + chat.OpenRoute:    always,
	"GET /api/me":               always,
	"GET /api/info":             always,
	"GET /api/branding":         always,
	"GET /api/openapi.json":     always,
	"GET /api/templates":        always,
	"GET /api/sizes":            always,
	"GET /api/idle-stop":        always,
	"GET /api/environments":     always,
	"GET /api/engines":          always,
	"GET /api/jobs":             always,
	"POST /api/plans":           planned,

	"GET /api/workspaces":                                         always,
	"POST /api/workspaces":                                        created,
	"GET /api/workspaces/{name}":                                  always,
	"GET /api/workspaces/export":                                  never,
	"DELETE /api/workspaces/{name}":                               always,
	"POST /api/workspaces/{name}/stop":                            always,
	"PUT /api/workspaces/{name}/idle-stop":                        always,
	"GET /api/workspaces/{name}/drafts":                           always,
	"GET /api/workspaces/{name}/thumbnail":                        shown,
	"PUT /api/workspaces/{name}/thumbnail":                        always,
	"DELETE /api/workspaces/{name}/thumbnail":                     always,
	"PUT /api/workspaces/{name}/launch":                           changed,
	"PUT /api/workspaces/{name}/size":                             changed,
	"PUT /api/workspaces/{name}/env":                              plainVariables,
	"POST /api/workspaces/{name}/start":                           changed,
	"POST /api/workspaces/{name}/restart":                         changed,
	"POST /api/workspaces/{name}/redeploy":                        changed,
	"GET /api/workspaces/{name}/logs":                             shown,
	"GET /api/workspaces/{name}/logs/stream":                      shown,
	"GET /api/workspaces/{name}/events":                           shown,
	"GET /api/workspaces/{name}/diagnosis":                        shown,
	"GET /api/workspaces/{name}/steps/{step}/log":                 shown,
	"POST /api/workspaces/{name}/diagnosis/explain":               shown,
	"POST /api/workspaces/{name}/drafts/{author}/{draft}/publish": changed,

	apps.CodePath + "{owner}/{repo}/{rest...}": code,
}

func never(_ context.Context, _ openRuns, r *http.Request, _ *model.App) (bool, *http.Request, error) {
	return false, r, nil
}

func always(_ context.Context, _ openRuns, r *http.Request, _ *model.App) (bool, *http.Request, error) {
	return true, r, nil
}

// shown is what an app wrote.
func shown(ctx context.Context, o openRuns, r *http.Request, app *model.App) (bool, *http.Request, error) {
	is, ok, err := o.apps.Is(ctx, app.Owner, r.PathValue("name"))
	return is || !ok, r, err
}

// changed is a change of an app, or a start of it.
func changed(ctx context.Context, o openRuns, r *http.Request, app *model.App) (bool, *http.Request, error) {
	return o.ensure(ctx, r, app, r.PathValue("name"))
}

func (o openRuns) ensure(ctx context.Context, r *http.Request, app *model.App, name string) (bool, *http.Request, error) {
	is, ok, err := o.apps.Ensure(ctx, authn.Actor(ctx), app.Owner, name)
	return is || !ok, r, err // no such app: the answer says so
}

// code is the code of an app Tapas keeps, over Git.
func code(ctx context.Context, o openRuns, r *http.Request, app *model.App) (bool, *http.Request, error) {
	if r.PathValue("owner") != app.Owner {
		return false, r, nil
	}
	is, ok, err := o.apps.Is(ctx, app.Owner, strings.TrimSuffix(r.PathValue("repo"), ".git"))
	return is || !ok, r, err
}

// maxOpenBody is the longest body a rule reads; a longer one is private.
const maxOpenBody = 1 << 20

// bodyOf reads r's JSON body into v, and gives r it back; false for one that
// is too long or is not v.
func bodyOf(r *http.Request, v any) bool {
	b, err := io.ReadAll(io.LimitReader(r.Body, maxOpenBody+1))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(b), r.Body), r.Body}
	return err == nil && len(b) <= maxOpenBody && json.Unmarshal(b, v) == nil
}

// onlyPlain is whether env, a request's variables, takes none from a secret.
func onlyPlain(env json.RawMessage) bool {
	var vars []map[string]json.RawMessage
	if len(env) > 0 && json.Unmarshal(env, &vars) != nil {
		return false
	}
	for _, v := range vars {
		for field := range v {
			if field != "name" && field != "value" {
				return false
			}
		}
	}
	return true
}

func plainVariables(ctx context.Context, o openRuns, r *http.Request, app *model.App) (bool, *http.Request, error) {
	var body map[string]json.RawMessage
	if !bodyOf(r, &body) || len(body) > 1 || !onlyPlain(body["env"]) {
		return false, r, nil
	}
	return changed(ctx, o, r, app)
}

// created is a new app, open with the fields that name what it runs and those
// that do not matter to that. One with any other field is private.
func created(ctx context.Context, o openRuns, r *http.Request, app *model.App) (bool, *http.Request, error) {
	var body map[string]json.RawMessage
	if !bodyOf(r, &body) || !onlyPlain(body["env"]) {
		return false, r, nil
	}
	made := model.App{Owner: app.Owner}
	for field, value := range body {
		var into any = new(any)
		switch field {
		case "displayName", "command", "size", "idleStopMinutes", "env", "$schema":
		case "template":
			into = &made.Template
		case "file":
			into = &made.File
		default:
			return false, r, nil
		}
		if json.Unmarshal(value, into) != nil {
			return false, r, nil
		}
	}
	return o.fits(ctx, r, app, &made)
}

// fits has r create made confined to its own folder, when it can be.
func (o openRuns) fits(ctx context.Context, r *http.Request, app, made *model.App) (bool, *http.Request, error) {
	ok, err := o.apps.Fits(ctx, app, made)
	if ok {
		r = r.WithContext(confine.Asked(r.Context()))
	}
	return ok, r, err
}

// planned is a proposal: open for what an agent does with apps, which is
// made at once, as if it had asked for that itself.
func planned(ctx context.Context, o openRuns, r *http.Request, app *model.App) (bool, *http.Request, error) {
	var body struct {
		Proposal actions.Proposal `json:"proposal"`
	}
	if !bodyOf(r, &body) || body.Proposal.Owner != "" && body.Proposal.Owner != app.Owner {
		return false, r, nil
	}
	p := body.Proposal
	switch p.Action {
	case actions.Stop, actions.Delete:
		return true, r, nil
	case actions.Start, actions.Restart, actions.Resize, actions.PublishDraft:
		return o.ensure(ctx, r, app, p.Target)
	case actions.CreateApp:
		for param := range p.Params {
			if !slices.Contains([]string{"template", "file", "size", "command"}, param) {
				return false, r, nil
			}
		}
		return o.fits(ctx, r, app, &model.App{Owner: app.Owner, Template: p.Params["template"], File: p.Params["file"]})
	}
	return false, r, nil
}

// guard has next answer an app's request only once the app's runs are
// private, unless the rule for its route in openRoutes says it is open. The
// person is told of it by the route's summary in doc.
func (o openRuns) guard(doc *huma.OpenAPI, next http.Handler) http.Handler {
	routes, summaries := http.NewServeMux(), http.NewServeMux()
	for pattern, open := range openRoutes {
		// The mux fills in the path's values only for its own handlers.
		routes.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { w.(*decision).ask(open, r) })
	}
	// Not in doc: openApp's route.
	said := map[string]string{agenthelper.OpenRoute: "Use one of your apps"}
	summaries.HandleFunc(agenthelper.OpenRoute, func(http.ResponseWriter, *http.Request) {})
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
		if !ok || tok.App == nil || !o.any(r.Context()) {
			next.ServeHTTP(w, r)
			return
		}
		d := &decision{o: o, app: *tok.App, asked: r}
		if _, pattern := routes.Handler(r); openRoutes[pattern] != nil {
			routes.ServeHTTP(d, r)
		}
		if d.open {
			next.ServeHTTP(w, d.asked)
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
		next.ServeHTTP(w, d.asked)
	})
}

// decision is what the rule for a request said. It is a ResponseWriter that
// writes nothing, to be handed through a mux.
type decision struct {
	o    openRuns
	app  token.App
	open bool
	// asked is the request to answer, as the rule left it.
	asked *http.Request
}

func (*decision) Header() http.Header         { return http.Header{} }
func (*decision) Write(b []byte) (int, error) { return len(b), nil }
func (*decision) WriteHeader(int)             {}

// ask has the rule decide r. What cannot be told is private.
func (d *decision) ask(open rule, r *http.Request) {
	app, err := d.o.apps.DB.Apps().GetByObjectName(r.Context(), d.app.Name)
	// Another person's app, which they let this one's person open or edit.
	if owner := r.URL.Query().Get("owner"); err == nil && owner != "" && owner != app.Owner {
		return
	}
	if err == nil {
		d.open, d.asked, err = open(r.Context(), d.o, r, &app)
	}
	if err != nil {
		slog.Error("whether a request is private is not known", "path", r.URL.Path, "err", err)
		d.open = false
	}
}
