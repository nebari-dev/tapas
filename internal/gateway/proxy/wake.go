package proxy

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// startRefresh is how often, in seconds, the starting page loads the app's
// address again.
const startRefresh = "3"

// startWait is how long a start on open may take before the page says it
// takes too long. After startForget the app starting again (its pod
// replaced) is no longer taken for that start.
const (
	startWait   = 5 * time.Minute
	startForget = 30 * time.Minute
)

// Starts on open are limited per app and per person (on each gateway): a
// few at once, then one every while.
var (
	startsPerApp    = ratelimit.Spec{Every: 10 * time.Minute, Burst: 3}
	startsPerPerson = ratelimit.Spec{Every: 5 * time.Minute, Burst: 5}
)

// wake answers a request for a stopped app: a person who may open a shared
// app, opening it in their browser, starts it when the idle check stopped
// it. A private app (shared) gets the not-answering page, as before. Until the app
// so started runs, opening it shows how the start goes (startingOnOpen). It
// returns false when the request goes on to the app.
func (p *proxy) wake(w http.ResponseWriter, r *http.Request, a access) bool {
	app := a.app
	if !app.Paused {
		return p.startingOnOpen(w, r, a)
	}
	if !shared(a) {
		// Nothing listens, so do not wait to dial.
		p.badGateway(w, ownName(a.who, a.signedIn, app))
		return true
	}
	if app.StoppedIdleAfter == 0 {
		p.sleeping(w, a, reasons.MsgAppStoppedByPerson)
		return true
	}
	if !a.signedIn || !opensPage(r) {
		p.sleeping(w, a, reasons.MsgAppAsleep)
		return true
	}
	if app.Held(p.now()) {
		p.sleeping(w, a, reasons.MsgAppCannotStart)
		return true
	}
	if _, ok := p.starts.Take(ratelimit.Bucket{Key: "app:" + app.ID, Spec: startsPerApp}, ratelimit.Bucket{Key: "person:" + a.who.ID, Spec: startsPerPerson}); !ok {
		p.pages.write(w, http.StatusTooManyRequests, page{Page: reasons.PageFor(reasons.MsgAppStartsLimited)})
		return true
	}
	_, err := p.cfg.Store.Apps().StartOnOpen(r.Context(), model.Actor{Person: a.who.ID}, app.ID, app.Version)
	var limit *store.LimitError
	switch {
	case err == nil, errors.Is(err, store.ErrConflict):
		// Started, or changed since it was read (most often: someone else
		// opening it started it). The starting page loads the address
		// again, which shows how the app is now.
		p.starting(w)
	case errors.As(err, &limit):
		p.sleeping(w, a, reasons.MsgAppCannotStart)
	default:
		slog.Error("start app on open", "app", app.ID, "err", err)
		p.pages.show(w, http.StatusInternalServerError, reasons.MsgServerError, false)
	}
	return true
}

// shared is true when the app opens for more people than its owner: its
// sharing level within its template's cap (as authz reads it) is above
// Private. An app of a private-only kind, such as the chat app, never is.
func shared(a access) bool {
	return min(model.AccessRank(a.app.Sharing.Access), model.AccessRank(model.MaxSharing(a.tpl))) > model.AccessRank(model.AccessPrivate)
}

// startingOnOpen answers a page load of an app that opening it started and
// that does not run yet: the starting page, or that the start failed or
// takes too long. Anything else, and every request once the app runs or
// startForget after the start, goes on to the app (false).
func (p *proxy) startingOnOpen(w http.ResponseWriter, r *http.Request, a access) bool {
	app, at := a.app, p.now()
	since := at.Sub(app.StartedOnOpenAt)
	if app.StartedOnOpenAt.IsZero() || since >= startForget || !opensPage(r) {
		return false
	}
	seen := app.Status.ObservedVersion >= app.Version
	switch {
	case seen && app.Status.Phase == "Running":
		return false
	case seen && app.Status.Phase == "Failed":
		p.sleeping(w, a, reasons.MsgAppStartFailed)
	case since >= startWait:
		p.sleeping(w, a, reasons.MsgAppStartSlow)
	default:
		p.starting(w)
	}
	return true
}

// opensPage is true for a browser opening a page in its window, as a person
// does with a link, a bookmark or the address bar: a GET that the browser's
// fetch metadata says is a navigation to a document, and that no header marks
// as a prefetch or prerender. A client that sends no fetch metadata (a link
// preview, a script, an old browser) is not one. Unlike pageView, it is what
// may start an app.
func opensPage(r *http.Request) bool {
	h := r.Header
	return r.Method == http.MethodGet && h.Get("Sec-Fetch-Mode") == "navigate" && h.Get("Sec-Fetch-Dest") == "document" &&
		h.Get("Upgrade") == "" && h.Get("Sec-Purpose") == "" && h.Get("Purpose") == "" && h.Get("X-Moz") == ""
}

// sleeping writes code's page about a stopped app, with the button to the
// app's page in the web UI for its owner and to their apps for anyone else
// signed in.
func (p *proxy) sleeping(w http.ResponseWriter, a access, code reasons.MessageCode) {
	pg := page{Page: reasons.PageFor(code)}
	switch {
	case ownName(a.who, a.signedIn, a.app) != "":
		pg.Link, pg.LinkText = "/apps/"+a.app.Name, "View app status"
	case a.signedIn:
		pg.Link, pg.LinkText = "/apps", "See your apps"
	}
	p.pages.write(w, http.StatusServiceUnavailable, pg)
}

// starting writes the page that says the app is starting and loads the
// address again by itself, until the app answers in its place.
func (p *proxy) starting(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", startRefresh)
	p.pages.write(w, http.StatusServiceUnavailable, page{Page: reasons.PageFor(reasons.MsgAppStarting), Refresh: startRefresh})
}
