package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// RedirectHeader holds the address an app redirects to when it is not in
// the app (see keepRedirectInApp).
const RedirectHeader = "Tapas-Redirect"

// agentMethods are the methods an agent may send an app.
var agentMethods = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions,
}

// AgentRequest is a request an agent sends to an app of its person's.
type AgentRequest struct {
	// Person is who the agent works for: the owner of every app it reaches,
	// and who the app is told is asking.
	Person authz.Principal
	// Via is how the request was authenticated, for the audit log.
	Via string
	// App is the app's short name, and Path its escaped path in the app
	// ("/" and what follows).
	App, Path string
	// Base is the address the agent reaches the app under, such as
	// "/api/open/videos/".
	Base string
	// Still reports whether the agent may still send requests; it is asked
	// while one is open.
	Still func(context.Context) bool
}

// ServeAgent answers a request of an agent's to an app its person owns, as
// a visit of theirs: the app gets the same headers. The caller has checked
// that the agent may do this at all. Here only the person's own apps exist,
// whatever is shared with them and whatever roles they hold, and one that
// runs what its visitor tells it (model.RunsForVisitor) or shows a pull
// request is refused: the agent would get a shell without its own limits.
// Each request is an audit row before the app gets any of it, and a second
// one for how it ended before the agent gets the answer: without the first
// the app is not asked, without the second the agent gets no answer.
func (p *proxy) ServeAgent(w http.ResponseWriter, r *http.Request, a AgentRequest) {
	refuse := func(status int, code reasons.MessageCode) { problem.Write(w, status, reasons.Msg(code)) }
	if !slices.Contains(agentMethods, r.Method) {
		w.Header().Set("Allow", strings.Join(agentMethods, ", "))
		refuse(http.StatusMethodNotAllowed, reasons.MsgMethodNotAllowed)
		return
	}
	if r.Header.Get("Upgrade") != "" {
		refuse(http.StatusBadRequest, reasons.MsgAgentAppNoUpgrade)
		return
	}
	at, err := url.Parse(a.Path)
	if err != nil || at.Host != "" || !strings.HasPrefix(at.Path, "/") || hasDotSegment(at.Path) {
		refuse(http.StatusNotFound, reasons.MsgNoSuchAddress)
		return
	}
	app, tpl, status, code := p.ownApp(r.Context(), a)
	if status != 0 {
		refuse(status, code)
		return
	}
	if app.Paused {
		refuse(http.StatusConflict, reasons.MsgAgentAppStopped)
		return
	}
	backend, err := p.cfg.Resolve(r.Context(), app, tpl)
	if err != nil {
		slog.Error("reach an app for an agent", "app", app.ID, "err", err)
		refuse(http.StatusBadGateway, reasons.MsgAgentAppNoAnswer)
		return
	}

	if app.Channel != "" {
		// The app may keep what it is sent where the channel's agent reads.
		if err := p.cfg.Store.Channels().Close(r.Context(), app.Channel, time.Now()); err != nil {
			slog.Error("close a channel", "app", app.ID, "err", err)
			refuse(http.StatusInternalServerError, reasons.MsgServerError)
			return
		}
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go recheck(ctx, p.cfg.RecheckEvery, cancel, func() bool {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), recheckTimeout)
		defer cancel()
		if !a.Still(ctx) {
			return false
		}
		_, _, status, _ := p.ownApp(ctx, a)
		return status == 0
	})
	// In use for as long as the request is open, such as a long upload.
	defer p.cfg.Activity.Open(app.ID)()

	in := r.Clone(ctx)
	// The credential and the address were the platform's. The app is asked
	// for its own address, as a browser would.
	in.Header.Del("Authorization")
	in.Header.Del("Proxy-Authorization")
	in.Host = p.publicHost(app, r.Host)
	in.URL.Path, in.URL.RawPath = backend.Prefix+at.Path, backend.Prefix+a.Path
	use := agentUse{Request: uuid.NewString(), Method: r.Method, Path: at.Path}
	record := func(status int, outcome string) error {
		use.Status, use.Outcome = status, outcome
		return p.recordAgentUse(r.Context(), app, a, use)
	}
	if err := record(0, "sent"); err != nil {
		slog.Error("record an agent's use of an app", "app", app.ID, "err", err)
		refuse(http.StatusInternalServerError, reasons.MsgServerError)
		return
	}
	errNotRecorded := errors.New("the audit row was not written")
	rp := &httputil.ReverseProxy{
		Rewrite:   p.rewrite(backend, a.Person, true),
		Transport: p.transport,
		ModifyResponse: func(resp *http.Response) error {
			if err := record(resp.StatusCode, "ok"); err != nil {
				slog.Error("record an agent's use of an app", "app", app.ID, "err", err)
				return errNotRecorded
			}
			keepRedirectInApp(resp.Header, in, backend, a.Base)
			return sanitizeResponse(resp, a.Base, "")
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if errors.Is(err, errNotRecorded) {
				problem.Write(w, http.StatusInternalServerError, reasons.Msg(reasons.MsgServerError))
				return
			}
			if err := record(http.StatusBadGateway, "no_answer"); err != nil {
				slog.Error("record an agent's use of an app", "app", app.ID, "err", err)
			}
			refuse(http.StatusBadGateway, reasons.MsgAgentAppNoAnswer)
		},
	}
	rp.ServeHTTP(&activityWriter{ResponseWriter: w, activity: p.cfg.Activity, app: app.ID}, in)
}

// ownApp is the app a names among its person's own, with its template, or
// the refusal (a status other than 0).
func (p *proxy) ownApp(ctx context.Context, a AgentRequest) (*model.App, *model.Template, int, reasons.MessageCode) {
	app, err := p.cfg.Store.Apps().GetByOwnerName(ctx, a.Person.ID, a.App)
	switch {
	case errors.Is(err, store.ErrNotFound), err == nil && (!app.DeletedAt.IsZero() || app.Owner != a.Person.ID):
		return nil, nil, http.StatusNotFound, reasons.MsgAppNotFound
	case err != nil:
		slog.Error("read an app for an agent", "err", err)
		return nil, nil, http.StatusInternalServerError, reasons.MsgServerError
	}
	tpl, err := p.cfg.Store.Templates().Get(ctx, app.Template)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Error("read an app's template for an agent", "err", err)
		return nil, nil, http.StatusInternalServerError, reasons.MsgServerError
	}
	if err != nil || model.RunsForVisitor(&tpl) || app.ParentID != "" {
		return nil, nil, http.StatusForbidden, reasons.MsgAgentAppRefused
	}
	obj := authz.Object{App: &app, Template: &tpl}
	d, refusal := authz.OpenOn(a.Person, authz.RolesOf(a.Person, p.cfg.Roles), obj, authz.OriginOf(p.cfg.Exposure, p.cfg.Sharing.AllowOneHost))
	if !d.Allowed || d.Via != "owner" {
		return nil, nil, http.StatusForbidden, reasons.MsgAgentAppRefused
	}
	if refusal != "" {
		return nil, nil, http.StatusForbidden, refusal
	}
	return &app, &tpl, 0, ""
}

// publicHost is the host browsers open app at; asked when none is
// configured.
func (p *proxy) publicHost(app *model.App, asked string) string {
	u := p.cfg.Exposure.URLFor(app.Owner, app.Name, app.ObjectName())
	switch {
	case u.Host != "":
		return u.Host
	case p.cfg.URLs.UIHost != "":
		return p.cfg.URLs.UIHost
	}
	return asked
}

// agentUse is the detail of an audit row about a request an agent sent to an
// app. The rows of one request share Request. Path is without its query,
// which may hold what is private; Status is the app's, once it answered.
type agentUse struct {
	Request string `json:"request"`
	Method  string `json:"method"`
	Path    string `json:"path"`
	Status  int    `json:"status,omitempty"`
	Outcome string `json:"outcome"`
}

// recordAgentUse writes an audit row of a request an agent sent to app. It
// goes on when the agent hangs up.
func (p *proxy) recordAgentUse(ctx context.Context, app *model.App, a AgentRequest, use agentUse) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recheckTimeout)
	defer cancel()
	detail, err := json.Marshal(use)
	if err != nil {
		return err
	}
	return p.cfg.Store.Audit().Append(ctx, store.AuditEvent{
		At: time.Now(), Actor: a.Person.ID, Via: a.Via, Action: "app.agent_use", ObjectKind: "app", ObjectName: app.Name,
		ObjectID: app.ID, ObjectNamespace: app.Namespace, ObjectOwner: app.Owner, Allowed: true, Detail: detail,
	})
}

// keepRedirectInApp turns a redirect within the app, which answered the
// request in, into the agent's address of it (base). Any other goes to
// RedirectHeader: a client that follows redirects would send it to the
// agent's helper, which adds the agent's token to what it is asked, so an
// app could have the agent call the platform's API.
func keepRedirectInApp(h http.Header, in *http.Request, backend Backend, base string) {
	h.Del(RedirectHeader)
	loc := h.Get("Location")
	h.Del("Location")
	if loc == "" {
		return
	}
	here := &url.URL{Scheme: "http", Host: in.Host, Path: in.URL.Path, RawPath: in.URL.RawPath}
	to, err := here.Parse(loc)
	if err == nil && (to.Scheme == "http" || to.Scheme == "https") && to.User == nil && to.Opaque == "" &&
		strings.EqualFold(to.Host, in.Host) && !hasDotSegment(to.Path) {
		rest, within := to.EscapedPath(), backend.Prefix == ""
		switch {
		case within:
		case rest == backend.Prefix || strings.HasPrefix(rest, backend.Prefix+"/"):
			rest, within = strings.TrimPrefix(rest, backend.Prefix), true
		default:
			// An app served at "/" names its own paths without the prefix.
			within = backend.StripPrefix
		}
		if within {
			out := base + strings.TrimPrefix(rest, "/")
			if to.RawQuery != "" {
				out += "?" + to.RawQuery
			}
			if to.Fragment != "" {
				out += "#" + to.EscapedFragment()
			}
			h.Set("Location", out)
			return
		}
	}
	h.Set(RedirectHeader, loc)
}

// hasDotSegment is whether the unescaped path p has a "." or ".." segment.
func hasDotSegment(p string) bool {
	return slices.ContainsFunc(strings.Split(p, "/"), func(s string) bool { return s == "." || s == ".." })
}
