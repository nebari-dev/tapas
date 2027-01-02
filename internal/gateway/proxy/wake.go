package proxy

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/httpx"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// startPath is the path below an app's base that the Start button of a
// sleeping app posts to (pressStart). It is never the app's.
const startPath = "_javo/start"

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

// wake answers a request for a stopped app at base: a person who may open a
// shared app, opening it in their browser, starts it when the idle check
// stopped it. A signed-in person whose request does not say that it opens a
// page (over plain http no browser says so) gets a Start button instead. A
// private app (shared) gets the not-answering page, as before. Until the app
// so started runs, opening it shows how the start goes (startingOnOpen). It
// returns false when the request goes on to the app.
func (p *proxy) wake(w http.ResponseWriter, r *http.Request, a access, base string) bool {
	switch {
	case !a.app.Paused:
		return p.startingOnOpen(w, r, a)
	case p.staysStopped(w, a):
	case !opensPage(r):
		p.pages.write(w, http.StatusServiceUnavailable, page{Page: reasons.PageFor(reasons.MsgAppAsleepStart),
			Start: base + startPath, StartTo: r.URL.RequestURI()})
	case p.start(w, r, a):
		p.starting(w)
	}
	return true
}

// pressStart answers startPath: the Start button of a stopped app at base
// starts it as opening it does, and leads back to the address it was pressed
// on. Anything but the button, such as the address opened by itself, only
// leads to the app. ServeHTTP refused a page of another app or site already
// where the browser names it; here the browser has to say that the app's own
// host sent the form, so a request that says nothing starts nothing either.
func (p *proxy) pressStart(w http.ResponseWriter, r *http.Request, a access, base string) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, base, http.StatusSeeOther)
		return
	}
	if !fromOwnHost(r) {
		p.refuseFromAnotherApp(w, r)
		return
	}
	if a.app.Paused && (p.staysStopped(w, a) || !p.start(w, r, a)) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	to := r.PostFormValue("to")
	if !httpx.IsLocalPath(to) {
		to = base
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// fromOwnHost is true when the browser says a page of r's own host sent it:
// by its fetch metadata or, where it sends none, by its Origin, which it puts
// on every form it posts.
func fromOwnHost(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin"
	}
	return r.Header.Get("Origin") != "" && !foreignOrigin(r)
}

// staysStopped answers, with the reason, a request for a stopped app that
// whoever asks cannot start; false when they may.
func (p *proxy) staysStopped(w http.ResponseWriter, a access) bool {
	switch {
	case !shared(a):
		// Nothing listens, so do not wait to dial.
		p.badGateway(w, ownName(a.who, a.signedIn, a.app))
	case a.app.StoppedIdleAfter == 0:
		p.sleeping(w, a, reasons.MsgAppStoppedByPerson)
	case !a.signedIn:
		p.sleeping(w, a, reasons.MsgAppAsleep)
	case a.app.Held(p.now()):
		p.sleeping(w, a, reasons.MsgAppCannotStart)
	default:
		return false
	}
	return true
}

// start starts a stopped app for the person who asks, within the limits. It
// returns true when the app is starting, and otherwise answers why not.
func (p *proxy) start(w http.ResponseWriter, r *http.Request, a access) bool {
	app := a.app
	giveBack, _, ok := p.starts.TakeBack(ratelimit.Bucket{Key: "app:" + app.ID, Spec: startsPerApp}, ratelimit.Bucket{Key: "person:" + a.who.ID, Spec: startsPerPerson})
	if !ok {
		p.pages.write(w, http.StatusTooManyRequests, page{Page: reasons.PageFor(reasons.MsgAppStartsLimited)})
		return false
	}
	_, err := p.cfg.Store.Apps().StartOnOpen(r.Context(), model.Actor{Person: a.who.ID}, app.ID, app.Version)
	if err != nil {
		giveBack() // this request started nothing
	}
	var limit *store.LimitError
	switch {
	case err == nil, errors.Is(err, store.ErrConflict):
		// Started, or changed since it was read (most often: someone else
		// opening it started it). The address is loaded again next, which
		// shows how the app is now.
		return true
	case errors.As(err, &limit):
		p.sleeping(w, a, reasons.MsgAppCannotStart)
	default:
		slog.Error("start app on open", "app", app.ID, "err", err)
		p.pages.show(w, http.StatusInternalServerError, reasons.MsgServerError, false)
	}
	return false
}

// shared is true when the app opens for more people than its owner: its
// sharing within its template's cap (authz.Level) is above Private. An app of
// a private-only kind, such as the chat app, never is.
func shared(a access) bool {
	return authz.Level(a.app, a.tpl) > model.AccessRank(model.AccessPrivate)
}

// startingOnOpen answers a page load of an app that opening it started and
// that does not run yet: the starting page, or that the start failed or
// takes too long. Anything else, and every request once the app runs or
// startForget after the start, goes on to the app (false).
func (p *proxy) startingOnOpen(w http.ResponseWriter, r *http.Request, a access) bool {
	app, at := a.app, p.now()
	since := at.Sub(app.StartedOnOpenAt)
	if app.StartedOnOpenAt.IsZero() || since >= startForget || !opensPage(r) && !maybeOpensPage(r) {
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

// maybeOpensPage is true for a GET without fetch metadata that asks for a
// page first, as a browser over plain http opening one does. A script can
// send the same, so it may be shown how a start goes but never starts an app.
func maybeOpensPage(r *http.Request) bool {
	h := r.Header
	return r.Method == http.MethodGet && h.Get("Sec-Fetch-Mode") == "" && h.Get("Upgrade") == "" && strings.HasPrefix(h.Get("Accept"), "text/html")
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
