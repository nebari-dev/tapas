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

// any reports whether the asking app has a run others may read more of
// (store.OpenRuns.Any), and whether it answers one now; both also when that
// cannot be told.
func (o openRuns) any(ctx context.Context) (kept, live bool) {
	tok, ok := authn.APIToken(ctx)
	if !ok || tok.App == nil {
		return false, false
	}
	kept, live, err := o.runs.Any(ctx, store.OpenRunApp(tok.App.Namespace, tok.App.Name), o.now())
	if err != nil {
		slog.Error("open runs", "err", err)
		return true, true
	}
	return kept, live
}

// rule decides whether an answer others read may get what r asks for on
// app, the asking app: false marks it private first. What it needs for that
// to hold (an app confined to its own folder) it has done by then.
type rule func(ctx context.Context, o openRuns, r *http.Request, app *model.App) (bool, *http.Request, error)

// openRoute is a route an app may ask while it answers in the open: by may,
// and only what gives names of the answer.
type openRoute struct {
	may   rule
	gives gives
}

// gives is what of a JSON answer is passed on, in the open: each field by
// its path, "[]" for the items of a list. A nil one passes the answer on as
// it is: it holds nothing of the person's, or is what an app wrote that the
// rule lets be read.
type gives []string

var (
	// oneApp and its lists are what is said of any app or job. The rest (its
	// variables, command, prompt, results) is the person's.
	oneApp  = gives{"name", "displayName", "template", "phase", "url"}
	allApps = gives{"items.[].name", "items.[].displayName", "items.[].template", "items.[].phase", "items.[].url"}
	aPlan   = gives{"id", "state", "approveURL"}
)

// openRoutes are the API's routes an app may ask while it answers in the
// open: what it takes to make, change, start and look into apps, as the
// agents' guide teaches, and the model that answers. Every other route is
// private, also one named here as never: it lies under one that is open.
var openRoutes = map[string]openRoute{
	agentproxy.Route + "/":      {may: always},
	"POST " + chat.PrivateRoute: {may: always},
	"POST " + chat.OpenRoute:    {may: always},
	"GET /api/info":             {may: always},
	"GET /api/branding":         {may: always},
	"GET /api/openapi.json":     {may: always},
	"GET /api/templates":        {may: always},
	"GET /api/sizes":            {may: always},
	"GET /api/idle-stop":        {may: always},
	"GET /api/engines":          {may: always},
	"GET /api/me":               {brief, gives{"id", "displayName"}},
	"GET /api/jobs":             {brief, allApps},
	"POST /api/plans":           {planned, aPlan},

	"GET /api/workspaces":                                         {brief, allApps},
	"POST /api/workspaces":                                        {created, oneApp},
	"GET /api/workspaces/{name}":                                  {brief, oneApp},
	"GET /api/workspaces/export":                                  {may: never},
	"DELETE /api/workspaces/{name}":                               {always, oneApp},
	"POST /api/workspaces/{name}/stop":                            {always, oneApp},
	"PUT /api/workspaces/{name}/idle-stop":                        {always, oneApp},
	"GET /api/workspaces/{name}/drafts":                           {may: shown},
	"GET /api/workspaces/{name}/thumbnail":                        {may: shown},
	"PUT /api/workspaces/{name}/thumbnail":                        {always, oneApp},
	"DELETE /api/workspaces/{name}/thumbnail":                     {always, oneApp},
	"PUT /api/workspaces/{name}/launch":                           {changed, oneApp},
	"PUT /api/workspaces/{name}/size":                             {changed, oneApp},
	"PUT /api/workspaces/{name}/env":                              {plainVariables, oneApp},
	"POST /api/workspaces/{name}/start":                           {changed, oneApp},
	"POST /api/workspaces/{name}/restart":                         {changed, oneApp},
	"POST /api/workspaces/{name}/redeploy":                        {changed, oneApp},
	"GET /api/workspaces/{name}/logs":                             {may: shown},
	"GET /api/workspaces/{name}/logs/stream":                      {may: shown},
	"GET /api/workspaces/{name}/events":                           {may: shown},
	"GET /api/workspaces/{name}/diagnosis":                        {may: shown},
	"GET /api/workspaces/{name}/steps/{step}/log":                 {may: shown},
	"POST /api/workspaces/{name}/diagnosis/explain":               {may: shown},
	"POST /api/workspaces/{name}/drafts/{author}/{draft}/publish": {changed, gives{"state"}},

	apps.CodePath + "{owner}/{repo}/{rest...}": {may: code},
}

func never(_ context.Context, _ openRuns, r *http.Request, _ *model.App) (bool, *http.Request, error) {
	return false, r, nil
}

func always(_ context.Context, _ openRuns, r *http.Request, _ *model.App) (bool, *http.Request, error) {
	return true, r, nil
}

// brief is a list or a look that is given in part (gives). Asked with any
// parameter, such as ?full=true, it is private, and then given in full.
func brief(_ context.Context, _ openRuns, r *http.Request, _ *model.App) (bool, *http.Request, error) {
	return r.URL.RawQuery == "", r, nil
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
		routes.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { w.(*decision).ask(open.may, r) })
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
		kept, _ := o.any(r.Context())
		if !ok || tok.App == nil || !kept {
			next.ServeHTTP(w, r)
			return
		}
		d := &decision{o: o, app: *tok.App, asked: r}
		_, pattern := routes.Handler(r)
		route, listed := openRoutes[pattern]
		if listed {
			routes.ServeHTTP(d, r)
		}
		if d.open {
			if route.gives != nil {
				t := &trimmed{ResponseWriter: w, code: http.StatusOK}
				defer t.write(route.gives)
				w = t
			}
			next.ServeHTTP(w, d.asked)
			return
		}
		needs := o.product
		if _, pattern = summaries.Handler(r); said[pattern] != "" {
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

// trimmed holds an answer back until it is trimmed to what may be given.
type trimmed struct {
	http.ResponseWriter
	code int
	body bytes.Buffer
}

func (t *trimmed) WriteHeader(code int)        { t.code = code }
func (t *trimmed) Write(b []byte) (int, error) { return t.body.Write(b) }

func (t *trimmed) write(only gives) {
	if t.code >= http.StatusBadRequest {
		var p struct {
			Title  string `json:"title"`
			Errors []struct {
				Message  string `json:"message"`
				Location string `json:"location"`
			} `json:"errors"`
		}
		_ = json.Unmarshal(t.body.Bytes(), &p)
		// What is filled in in a text may be the person's.
		var texts []string
		add := func(text string) {
			if text = reasons.Unfilled(text); text != "" && !slices.Contains(texts, text) {
				texts = append(texts, text)
			}
		}
		add(p.Title)
		for _, e := range p.Errors {
			add(e.Message)
		}
		if texts == nil {
			texts = []string{http.StatusText(t.code)}
		}
		t.Header().Del("Content-Length")
		problem.Write(t.ResponseWriter, t.code, strings.Join(texts, " "))
		return
	}
	body := t.body.Bytes()
	if len(body) > 0 {
		var v any
		if err := json.Unmarshal(body, &v); err != nil {
			slog.Error("an answer in the open could not be trimmed", "err", err)
			problem.Write(t.ResponseWriter, http.StatusInternalServerError, reasons.Msg(reasons.MsgServerError))
			return
		}
		body, _ = json.Marshal(only.of(v, ""))
	}
	t.Header().Del("Content-Length")
	t.ResponseWriter.WriteHeader(t.code)
	_, _ = t.ResponseWriter.Write(body)
}

// of is v, which is at the path at, with nothing in it but what g names.
func (g gives) of(v any, at string) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for field, value := range v {
			if g.has(at + field) {
				out[field] = g.of(value, at+field+".")
			}
		}
		return out
	case []any:
		out := []any{}
		for _, item := range v {
			if g.has(at + "[]") {
				out = append(out, g.of(item, at+"[]."))
			}
		}
		return out
	}
	return v
}

// has is whether g names path or something under it.
func (g gives) has(path string) bool {
	return slices.ContainsFunc(g, func(p string) bool { return p == path || strings.HasPrefix(p, path+".") })
}
