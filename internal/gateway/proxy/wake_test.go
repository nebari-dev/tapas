package proxy

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/session"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/features/exposuresubdomain"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// sleepingApp seeds bob's app "board", shared at access, and stops it the
// way the idle check does.
func sleepingApp(t *testing.T, f *fixture, access string) model.App {
	t.Helper()
	tpl := gatewaytest.Template("open", "streamlit")
	tpl.Spec.MaxSharing = model.AccessPublic
	app := gatewaytest.App("bob-bbbbbbbb", "board")
	app.Template, app.IdleStopMinutes = "open", 30
	app.Sharing = model.Sharing{Access: access}
	gatewaytest.Seed(t, f.db, []any{tpl, app})
	got, err := f.db.Apps().GetByOwnerName(context.Background(), "bob-bbbbbbbb", "board")
	if err != nil {
		t.Fatal(err)
	}
	stopped, err := f.db.Apps().StopIdle(context.Background(), got.ID, got.Version)
	if err != nil {
		t.Fatal(err)
	}
	return stopped
}

// pageLoad marks r as a browser opening a page in its window.
func pageLoad(r *http.Request) {
	r.Header.Set("Sec-Fetch-Mode", "navigate")
	r.Header.Set("Sec-Fetch-Dest", "document")
}

// open requests app's address as viewer (nobody when nil), with edit
// applied to the request first.
func open(t *testing.T, f *fixture, app model.App, viewer *authz.Principal, edit func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	ctx := context.Background()
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = app.ObjectName() + ".apps.example.com"
	if edit != nil {
		edit(r)
	}
	if viewer != nil {
		ui, err := f.store.Create(ctx, session.Session{Principal: *viewer, Provider: "local", Kind: session.KindUI, RevalidateAt: time.Now().Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		tok, err := f.store.Create(ctx, session.Session{Principal: *viewer, Provider: "local", Kind: session.KindApp,
			Parent: session.ID(ui), Workspace: app.Namespace + "/" + app.ObjectName()})
		if err != nil {
			t.Fatal(err)
		}
		tg, _ := exposuresubdomain.New(config.URLs{Mode: "subdomain", AppsDomain: "apps.example.com"}).Match(r)
		r.AddCookie(&http.Cookie{Name: f.proxy.(*proxy).appCookie(tg).Name, Value: tok})
	}
	return f.do(r)
}

// now reads app again.
func now(t *testing.T, f *fixture, app model.App) model.App {
	t.Helper()
	got, err := f.db.Apps().Get(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// hasPage fails unless w is code's page.
func hasPage(t *testing.T, w *httptest.ResponseRecorder, code reasons.MessageCode) {
	t.Helper()
	if want := html.EscapeString(reasons.PageFor(code).Title); !strings.Contains(w.Body.String(), "<h1>"+want+"</h1>") {
		t.Fatalf("got %d, want the page %q:\n%s", w.Code, want, w.Body)
	}
}

// Someone the app is shared with opens it in their browser: it starts, they
// see a page that says so and loads the address again by itself, and the
// audit log names them.
func TestOpeningAnIdleAppStartsIt(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
	app := sleepingApp(t, f, model.AccessSignedIn)
	w := open(t, f, app, &alice, pageLoad)
	hasPage(t, w, reasons.MsgAppStarting)
	if !strings.Contains(w.Body.String(), `<meta http-equiv="refresh"`) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("the starting page does not load again by itself:\n%v\n%s", w.Header(), w.Body)
	}
	if got := now(t, f, app); got.Paused {
		t.Fatal("the app was not started")
	}
	events, err := f.db.Audit().Page(context.Background(), store.AuditFilter{Action: "app.start_on_open"}, store.AuditCursor{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Actor != alice.ID {
		t.Fatalf("audit: %+v", events)
	}
}

// Only a browser opening the page in its window starts the app: not a fetch
// of one of its files, a websocket, HEAD, a prefetch or prerender, or a
// client that says nothing of what it fetches (a link preview, a script).
// Each is told the app is asleep.
func TestOnlyAPageLoadStartsAnIdleApp(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(*http.Request){
		"no fetch metadata": nil,
		"HEAD":              func(r *http.Request) { pageLoad(r); r.Method = http.MethodHead },
		"POST":              func(r *http.Request) { pageLoad(r); r.Method = http.MethodPost },
		"an image": func(r *http.Request) {
			r.Header.Set("Sec-Fetch-Mode", "no-cors")
			r.Header.Set("Sec-Fetch-Dest", "image")
		},
		"a frame":          func(r *http.Request) { pageLoad(r); r.Header.Set("Sec-Fetch-Dest", "iframe") },
		"a script's fetch": func(r *http.Request) { r.Header.Set("Sec-Fetch-Mode", "cors"); r.Header.Set("Sec-Fetch-Dest", "empty") },
		"a websocket": func(r *http.Request) {
			r.Header.Set("Sec-Fetch-Mode", "websocket")
			r.Header.Set("Sec-Fetch-Dest", "empty")
			r.Header.Set("Connection", "Upgrade")
			r.Header.Set("Upgrade", "websocket")
		},
		"a prefetch":         func(r *http.Request) { pageLoad(r); r.Header.Set("Sec-Purpose", "prefetch") },
		"a prerender":        func(r *http.Request) { pageLoad(r); r.Header.Set("Sec-Purpose", "prefetch;prerender") },
		"an old prefetch":    func(r *http.Request) { pageLoad(r); r.Header.Set("Purpose", "prefetch") },
		"a Firefox prefetch": func(r *http.Request) { pageLoad(r); r.Header.Set("X-Moz", "prefetch") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
			app := sleepingApp(t, f, model.AccessSignedIn)
			w := open(t, f, app, &alice, edit)
			if got := now(t, f, app); !got.Paused {
				t.Fatal("started the app")
			}
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("got %d", w.Code)
			}
			if name != "HEAD" {
				hasPage(t, w, reasons.MsgAppAsleep)
			}
		})
	}
}

// A private app keeps the page it had: opening it, even as its owner, starts
// nothing (the owner starts it from its card).
func TestOpeningAPrivateIdleAppStartsNothing(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
	app := sleepingApp(t, f, model.AccessPrivate)
	bob := authz.Principal{ID: "bob-bbbbbbbb", Username: "bob"}
	w := open(t, f, app, &bob, pageLoad)
	if got := now(t, f, app); !got.Paused || w.Code != http.StatusBadGateway {
		t.Fatalf("got %d, paused %v", w.Code, got.Paused)
	}
	if r, _ := reasons.Lookup(reasons.AppUnreachable); !strings.Contains(w.Body.String(), html.EscapeString(r.Title)) {
		t.Fatalf("not the page it had:\n%s", w.Body)
	}
}

// A shared app that a person stopped (its owner or an admin) stays stopped,
// and the page says a person stopped it without saying who.
func TestOpeningAnAppAPersonStoppedSaysSo(t *testing.T) {
	t.Parallel()
	for _, byAdmin := range []bool{false, true} {
		f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
		app := sleepingApp(t, f, model.AccessSignedIn)
		started, err := f.db.Apps().UpdateSpec(context.Background(), gatewaytest.Actor, app.ID, app.Version, func(a *model.App) error {
			a.Paused = false
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		app, err = f.db.Apps().UpdateSpec(context.Background(), gatewaytest.Actor, app.ID, started.Version, func(a *model.App) error {
			a.Paused, a.StoppedByAdmin = true, byAdmin
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		w := open(t, f, app, &alice, pageLoad)
		hasPage(t, w, reasons.MsgAppStoppedByPerson)
		if got := now(t, f, app); !got.Paused {
			t.Fatal("started an app a person stopped")
		}
		if strings.Contains(strings.ToLower(visibleText(w.Body.String())), "bob") || strings.Contains(strings.ToLower(visibleText(w.Body.String())), "admin") {
			t.Fatalf("the page says who stopped it:\n%s", w.Body)
		}
	}
}

// Nobody signed in starts a public app by opening it: they are told it is
// asleep.
func TestAnAnonymousVisitorDoesNotStartAPublicApp(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
	app := sleepingApp(t, f, model.AccessPublic)
	w := open(t, f, app, nil, pageLoad)
	hasPage(t, w, reasons.MsgAppAsleep)
	if got := now(t, f, app); !got.Paused {
		t.Fatal("an anonymous visitor started the app")
	}
	if strings.Contains(w.Body.String(), `class="btn`) {
		t.Fatalf("an anonymous visitor got a button to a page they cannot open:\n%s", w.Body)
	}
}

// Someone the app is not shared with gets the not-found page and starts
// nothing.
func TestOnlySomeoneWhoMayOpenTheAppStartsIt(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
	app := sleepingApp(t, f, model.AccessRestricted)
	w := open(t, f, app, &carol, pageLoad)
	hasPage(t, w, reasons.MsgAppNotFound)
	if got := now(t, f, app); !got.Paused {
		t.Fatal("someone who may not open the app started it")
	}
}

// stopAgain stops app the way the idle check does, again.
func stopAgain(t *testing.T, f *fixture, app model.App) model.App {
	t.Helper()
	got := now(t, f, app)
	stopped, err := f.db.Apps().StopIdle(context.Background(), got.ID, got.Version)
	if err != nil {
		t.Fatal(err)
	}
	return stopped
}

// Starts are limited per app: people opening it again and again after each
// idle stop cannot keep it running.
func TestStartsOfOneAppAreLimited(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), nil)
	app := sleepingApp(t, f, model.AccessSignedIn)
	for i := range startsPerApp.Burst {
		viewer := authz.Principal{ID: fmt.Sprintf("p%d-pppppppp", i), Username: fmt.Sprintf("p%d", i)}
		hasPage(t, open(t, f, app, &viewer, pageLoad), reasons.MsgAppStarting)
		app = stopAgain(t, f, app)
	}
	w := open(t, f, app, &alice, pageLoad)
	hasPage(t, w, reasons.MsgAppStartsLimited)
	if w.Code != http.StatusTooManyRequests || !now(t, f, app).Paused {
		t.Fatalf("got %d, paused %v", w.Code, now(t, f, app).Paused)
	}
}

// Starts are limited per person: one person cannot start app after app.
func TestStartsByOnePersonAreLimited(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), nil)
	tpl := gatewaytest.Template("open", "streamlit")
	tpl.Spec.MaxSharing = model.AccessPublic
	gatewaytest.Seed(t, f.db, []any{tpl})
	var last model.App
	for i := range startsPerPerson.Burst + 1 {
		in := gatewaytest.App("bob-bbbbbbbb", fmt.Sprintf("board%d", i))
		in.Template, in.IdleStopMinutes, in.Sharing = "open", 30, model.Sharing{Access: model.AccessSignedIn}
		gatewaytest.Seed(t, f.db, []any{in})
		got, err := f.db.Apps().GetByOwnerName(context.Background(), "bob-bbbbbbbb", in.Name)
		if err != nil {
			t.Fatal(err)
		}
		last = stopAgain(t, f, got)
		w := open(t, f, last, &alice, pageLoad)
		if i < startsPerPerson.Burst {
			hasPage(t, w, reasons.MsgAppStarting)
		} else {
			hasPage(t, w, reasons.MsgAppStartsLimited)
		}
	}
	if !now(t, f, last).Paused {
		t.Fatal("started an app past the person's limit")
	}
}

// The owner's limits hold as for their own start: an owner with as many apps
// running as they may has this one stay stopped, and the visitor is told.
func TestAStartPastTheOwnersLimitIsRefused(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
	app := sleepingApp(t, f, model.AccessSignedIn)
	gatewaytest.Seed(t, f.db, []any{gatewaytest.App("bob-bbbbbbbb", "other")})
	f.db.SetLimits(store.Limits{RunningApps: 1})
	w := open(t, f, app, &alice, pageLoad)
	hasPage(t, w, reasons.MsgAppCannotStart)
	if !now(t, f, app).Paused {
		t.Fatal("started past the owner's limit")
	}
}

// An app restored from a backup that an admin has not let go yet does not
// start.
func TestAHeldAppDoesNotStartOnOpen(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
	tpl := gatewaytest.Template("open", "streamlit")
	tpl.Spec.MaxSharing = model.AccessPublic
	in := gatewaytest.App("bob-bbbbbbbb", "board")
	in.Template, in.Sharing = "open", model.Sharing{Access: model.AccessSignedIn}
	in.Paused, in.IdleStopMinutes, in.StoppedIdleAfter, in.RestoreHold = true, 30, 30, "r1"
	gatewaytest.Seed(t, f.db, []any{tpl, in})
	app, err := f.db.Apps().GetByOwnerName(context.Background(), "bob-bbbbbbbb", "board")
	if err != nil || !app.Held(time.Now()) || app.StoppedIdleAfter == 0 {
		t.Fatalf("seed: %v, %+v", err, app)
	}
	w := open(t, f, app, &alice, pageLoad)
	hasPage(t, w, reasons.MsgAppCannotStart)
	if !now(t, f, app).Paused {
		t.Fatal("started a held app")
	}
}

// Two people opening the app at once start it once, and both see it
// starting.
func TestTwoPeopleOpeningAtOnceStartItOnce(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), nil)
	app := sleepingApp(t, f, model.AccessSignedIn)
	var wg sync.WaitGroup
	ws := make([]*httptest.ResponseRecorder, 2)
	for i, viewer := range []authz.Principal{alice, carol} {
		wg.Go(func() { ws[i] = open(t, f, app, &viewer, pageLoad) })
	}
	wg.Wait()
	for _, w := range ws {
		hasPage(t, w, reasons.MsgAppStarting)
	}
	events, err := f.db.Audit().Page(context.Background(), store.AuditFilter{Action: "app.start_on_open"}, store.AuditCursor{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("%d starts recorded", len(events))
	}
}

// started is app started by opening it, with the status the controller
// reports for it (none when phase is empty).
func started(t *testing.T, f *fixture, app model.App, phase string) model.App {
	t.Helper()
	hasPage(t, open(t, f, app, &alice, pageLoad), reasons.MsgAppStarting)
	got := now(t, f, app)
	if phase != "" {
		if err := f.db.Apps().SetStatus(context.Background(), got.ID, got.Version, model.AppStatus{Phase: phase}); err != nil {
			t.Fatal(err)
		}
	}
	return now(t, f, app)
}

// While the app starts, the page loads again and again show the starting
// page; once it runs, the same address opens the app.
func TestTheStartingPageMovesOnToTheApp(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "the app") }), nil)
	app := started(t, f, sleepingApp(t, f, model.AccessSignedIn), "")
	hasPage(t, open(t, f, app, &carol, pageLoad), reasons.MsgAppStarting)
	for _, phase := range []string{"Pending", "Starting", "Running"} {
		if err := f.db.Apps().SetStatus(context.Background(), app.ID, app.Version, model.AppStatus{Phase: phase}); err != nil {
			t.Fatal(err)
		}
		w := open(t, f, now(t, f, app), &carol, pageLoad)
		if phase != "Running" {
			hasPage(t, w, reasons.MsgAppStarting)
		} else if w.Code != http.StatusOK || w.Body.String() != "the app" {
			t.Fatalf("a running app: %d %s", w.Code, w.Body)
		}
	}
}

// What is not a page load goes on to the app while it starts, as before.
func TestOtherRequestsGoOnWhileTheAppStarts(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "the app") }), nil)
	app := started(t, f, sleepingApp(t, f, model.AccessSignedIn), "Starting")
	if w := open(t, f, app, &carol, nil); w.Body.String() != "the app" {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

// A start that fails, or that takes too long, says so.
func TestAStartThatFailsOrTakesTooLongSaysSo(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
	app := started(t, f, sleepingApp(t, f, model.AccessSignedIn), "Failed")
	w := open(t, f, app, &carol, pageLoad)
	hasPage(t, w, reasons.MsgAppStartFailed)
	if strings.Contains(w.Body.String(), `http-equiv="refresh"`) {
		t.Fatal("the failure page loads again by itself")
	}

	app = started(t, f, stopAgain(t, f, app), "Starting")
	f.proxy.(*proxy).now = func() time.Time { return app.StartedOnOpenAt.Add(startWait + time.Second) }
	hasPage(t, open(t, f, app, &carol, pageLoad), reasons.MsgAppStartSlow)
}

// Long after a start on open, the app restarting on its own (its pod
// replaced) is not that start: requests go on as before.
func TestALaterRestartIsNotTheStartOnOpen(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "the app") }), nil)
	app := started(t, f, sleepingApp(t, f, model.AccessSignedIn), "Starting")
	f.proxy.(*proxy).now = func() time.Time { return app.StartedOnOpenAt.Add(startForget + time.Second) }
	if w := open(t, f, app, &carol, pageLoad); w.Body.String() != "the app" {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

// An app whose template keeps it private (the chat app, a terminal) is
// private whatever level it was given: opening it starts nothing.
func TestAnAppItsTemplateKeepsPrivateStartsNothing(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
	tpl := gatewaytest.Template("talk", "chat")
	tpl.Spec.MaxSharing = model.AccessPublic
	in := gatewaytest.App("bob-bbbbbbbb", "chat")
	in.Template, in.IdleStopMinutes, in.Sharing = "talk", 30, model.Sharing{Access: model.AccessSignedIn}
	gatewaytest.Seed(t, f.db, []any{tpl, in})
	got, err := f.db.Apps().GetByOwnerName(context.Background(), "bob-bbbbbbbb", "chat")
	if err != nil {
		t.Fatal(err)
	}
	app := stopAgain(t, f, got)
	if app.Sharing.Access != model.AccessSignedIn {
		t.Fatalf("seeded at %q", app.Sharing.Access)
	}
	bob := authz.Principal{ID: "bob-bbbbbbbb", Username: "bob"}
	w := open(t, f, app, &bob, pageLoad)
	if !now(t, f, app).Paused || w.Code != http.StatusBadGateway {
		t.Fatalf("got %d, paused %v", w.Code, now(t, f, app).Paused)
	}
}

// form marks r as the Start button's form, sent from a page of host as a
// browser sends it over plain http: an Origin and no fetch metadata.
func form(path, to, origin string) func(*http.Request) {
	return func(r *http.Request) {
		r.Method, r.URL.Path = http.MethodPost, path
		r.Body = io.NopCloser(strings.NewReader(url.Values{"to": {to}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
	}
}

// Over plain http a browser sends no fetch metadata, so opening an idle app
// starts nothing: a signed-in person gets a Start button, which starts it
// and leads back to the address they opened, where the page follows the
// start until the app answers.
func TestAPersonOverPlainHTTPStartsAnIdleAppWithAButton(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "the app") }), nil)
	app := sleepingApp(t, f, model.AccessSignedIn)
	plain := func(r *http.Request) {
		r.URL.Path, r.URL.RawQuery = "/reports/3", `q="x"&y=1`
		r.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	}
	w := open(t, f, app, &alice, plain)
	hasPage(t, w, reasons.MsgAppAsleepStart)
	const to = `/reports/3?q="x"&y=1`
	body := w.Body.String()
	if !strings.Contains(body, `<form method="post" action="/_javo/start">`) || !strings.Contains(html.UnescapeString(body), `name="to" value="`+to+`"`) ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "form-action 'self'") || strings.Contains(visibleText(body), "Sign in") {
		t.Fatalf("no Start button:\n%v\n%s", w.Header(), body)
	}
	if !now(t, f, app).Paused {
		t.Fatal("showing the button started the app")
	}

	w = open(t, f, app, &alice, form("/_javo/start", to, "http://"+app.ObjectName()+".apps.example.com"))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != to || now(t, f, app).Paused {
		t.Fatalf("pressing Start: %d to %q, paused %v", w.Code, w.Header().Get("Location"), now(t, f, app).Paused)
	}
	hasPage(t, open(t, f, app, &alice, plain), reasons.MsgAppStarting)

	app = now(t, f, app)
	if err := f.db.Apps().SetStatus(context.Background(), app.ID, app.Version, model.AppStatus{Phase: "Running"}); err != nil {
		t.Fatal(err)
	}
	if w := open(t, f, app, &alice, plain); w.Body.String() != "the app" {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

// The Start button's address starts an app only for a page of the app's own
// host, never for another site, a sibling app or a request that does not say
// where it comes from, and only for someone signed in.
func TestOnlyTheAppsOwnPageMayPressStart(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(r *http.Request){
		"another site":  func(r *http.Request) { form("/_javo/start", "/", "https://evil.example.net")(r) },
		"a sibling app": func(r *http.Request) { form("/_javo/start", "/", "http://other.apps.example.com")(r) },
		"no origin":     func(r *http.Request) { form("/_javo/start", "/", "")(r) },
		"an opaque one": func(r *http.Request) { form("/_javo/start", "/", "null")(r) },
		"another site, by metadata": func(r *http.Request) {
			form("/_javo/start", "/", "http://"+r.Host)(r)
			r.Header.Set("Sec-Fetch-Site", "cross-site")
		},
		"a link": func(r *http.Request) { r.URL.Path = "/_javo/start" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
			app := sleepingApp(t, f, model.AccessSignedIn)
			open(t, f, app, &alice, edit)
			if !now(t, f, app).Paused {
				t.Fatal("started the app")
			}
		})
	}
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
	app := sleepingApp(t, f, model.AccessPublic)
	hasPage(t, open(t, f, app, nil, func(r *http.Request) { form("/_javo/start", "/", "http://"+r.Host)(r) }), reasons.MsgAppAsleep)
	if !now(t, f, app).Paused {
		t.Fatal("an anonymous visitor started the app")
	}
}

// Start never leads off the app's host, and never reaches the app: pressed
// when the app already runs, it only leads back.
func TestStartLeadsBackToTheAppOnly(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
	app := sleepingApp(t, f, model.AccessSignedIn)
	for _, to := range []string{"//evil.example.net/", "https://evil.example.net/", "/x"} {
		want := "/"
		if to == "/x" {
			want = to
		}
		w := open(t, f, app, &alice, func(r *http.Request) { form("/_javo/start", to, "http://"+r.Host)(r) })
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
			t.Errorf("to %q: %d to %q", to, w.Code, w.Header().Get("Location"))
		}
	}
}

// A start that did not happen costs nobody theirs: once the owner has room
// again, the app starts, however often people tried before.
func TestAStartThatDidNotHappenIsGivenBack(t *testing.T) {
	t.Parallel()
	f := subdomainSetup(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("backend reached") }), nil)
	app := sleepingApp(t, f, model.AccessSignedIn)
	gatewaytest.Seed(t, f.db, []any{gatewaytest.App("bob-bbbbbbbb", "other")})
	f.db.SetLimits(store.Limits{RunningApps: 1})
	for range startsPerApp.Burst + startsPerPerson.Burst {
		hasPage(t, open(t, f, app, &alice, pageLoad), reasons.MsgAppCannotStart)
	}
	f.db.SetLimits(store.Limits{})
	hasPage(t, open(t, f, app, &alice, pageLoad), reasons.MsgAppStarting)
}

// With apps under /u/ the button posts below the app's own address, and the
// same path asked for outside it is no app's.
func TestTheStartButtonStaysBelowTheAppsPath(t *testing.T) {
	t.Parallel()
	f := appsHostRoot(t)
	app := sleepingApp(t, &fixture{db: f.p.(*proxy).cfg.Store}, model.AccessSignedIn)
	w := f.send("/u/"+rootBob+"/board/", []*http.Cookie{f.appSession(rootAlice, rootBob, app.Name)})
	if want := `action="/u/` + rootBob + `/board/_javo/start"`; !strings.Contains(w.Body.String(), want) {
		t.Fatalf("got %d without %s:\n%s", w.Code, want, w.Body)
	}
}
