package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/activity"
	"github.com/nebari-dev/javo/internal/agenthelper"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/ext/exposure"
	"github.com/nebari-dev/javo/internal/features/exposurepath"
	"github.com/nebari-dev/javo/internal/features/exposuresubdomain"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/gateway/proxy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
	"github.com/nebari-dev/javo/internal/workload"
)

var openURLs = config.URLs{Mode: "subdomain", UIHost: "javo.example.com", AppsDomain: "apps.example.com", Scheme: "https"}

// openFixture is a gateway on a real listener with alice's chat app, the
// chat's token and helper, and one app server that every app resolves to.
type openFixture struct {
	*apitest.Fixture
	helper  http.Handler
	gateway *httptest.Server
	// app answers for the apps; asked counts what reached it.
	app   http.HandlerFunc
	asked atomic.Int32
	chat  *model.App
}

// openTemplate is a template whose apps are ordinary web apps.
func openTemplate(name, kind string, change func(*model.TemplateSpec)) *model.Template {
	t := gatewaytest.Template(name, kind)
	t.Spec.MaxSharing = model.AccessPublic
	if change != nil {
		change(&t.Spec)
	}
	return t
}

func appOf(owner, name, template string) *model.App {
	a := gatewaytest.App(owner, name)
	a.Template = template
	return a
}

func newOpenFixture(t *testing.T, urls config.URLs, objs ...any) *openFixture {
	t.Helper()
	chatTpl := apitest.AgentTemplate()
	chatTpl.Name, chatTpl.Spec.Kind, chatTpl.Spec.Category = "chat", "chat", model.CategoryAgents
	chatTpl.Spec.AgentDeploy, chatTpl.Spec.AgentModel = true, true
	f := &openFixture{chat: appOf(apitest.LocalAlice(), "chat", "chat")}
	f.app = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hello") }
	f.Fixture = apitest.New(t, apitest.Options{Urls: urls, InternalHost: "127.0.0.1"}, append([]any{
		chatTpl, f.chat, openTemplate("web", "custom", nil), appOf(apitest.LocalAlice(), "videos", "web"),
	}, objs...)...)
	f.LoginAlice()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.asked.Add(1)
		f.app(w, r)
	}))
	t.Cleanup(backend.Close)
	at, _ := url.Parse(backend.URL)
	var exp exposure.Backend = exposurepath.New(urls)
	if urls.Mode == "subdomain" {
		exp = exposuresubdomain.New(urls)
	}
	f.Srv.Apps(proxy.New(proxy.Config{
		Store: f.Db, Sessions: f.Store, Revalidator: f.Revalidator, Exposure: exp, URLs: urls, Activity: activity.NewTracker(nil), RecheckEvery: 20 * time.Millisecond,
		Resolve: proxy.ResolveAt(exp, func(context.Context, workload.Ref, int32) (string, error) { return at.Host, nil }),
	}))
	f.gateway = httptest.NewServer(f.Srv)
	t.Cleanup(f.gateway.Close)
	f.helper = f.helperWith(f.AppToken(f.chat, token.ScopeReadWrite))
	return f
}

func (f *openFixture) helperWith(tok string) http.Handler {
	api, _ := url.Parse(f.gateway.URL)
	return agenthelper.Handler(agenthelper.Config{API: api, Token: tok, Log: slog.New(slog.DiscardHandler)})
}

// ask is a request of the agent's, through its helper's unix socket.
func (f *openFixture) ask(method, target string, body io.Reader, headers ...string) *httptest.ResponseRecorder {
	f.T.Helper()
	r := httptest.NewRequest(method, "http://localhost"+target, body)
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, net.Addr(&net.UnixAddr{Name: "api.sock", Net: "unix"})))
	for i := 0; i < len(headers); i += 2 {
		r.Header.Add(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	f.helper.ServeHTTP(w, r)
	return w
}

type openRow struct {
	Method, Path, Outcome string
	Status                int
	Request               string
}

// uses are the audit rows of the agent's use of apps, oldest first.
func (f *openFixture) uses() (rows []store.AuditEvent, details []openRow) {
	f.T.Helper()
	all, err := f.Db.Audit().List(context.Background(), 200)
	if err != nil {
		f.T.Fatal(err)
	}
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Action != "app.agent_use" {
			continue
		}
		var d openRow
		if err := json.Unmarshal(all[i].Detail, &d); err != nil {
			f.T.Fatal(err)
		}
		rows, details = append(rows, all[i]), append(details, d)
	}
	return rows, details
}

// wantUse checks the rows of one request: one written before the app is
// asked, and one for how it ended, which names the same request.
func wantUse(t *testing.T, got []openRow, ended openRow) {
	t.Helper()
	if len(got) != 2 || got[0].Request == "" {
		t.Fatalf("audit: %+v", got)
	}
	ended.Request = got[0].Request
	sent := openRow{Method: ended.Method, Path: ended.Path, Outcome: "sent", Request: ended.Request}
	if got[0] != sent || got[1] != ended {
		t.Fatalf("audit: %+v, want %+v and %+v", got, sent, ended)
	}
}

// The chat's agent uploads a file to an app of its person's. The app gets
// the request as a visit of theirs, and nothing of Tapas's own.
func TestTheChatsAgentUploadsAFileToItsPersonsApp(t *testing.T) {
	for name, urls := range map[string]config.URLs{
		"each app on its own host": openURLs,
		"all under one host":       {},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOpenFixture(t, urls)
			video := bytes.Repeat([]byte("frame"), 1<<20)
			var got http.Header
			var path, query, host, file string
			var size int
			f.app = func(w http.ResponseWriter, r *http.Request) {
				got, path, query, host = r.Header, r.URL.Path, r.URL.RawQuery, r.Host
				in, h, err := r.FormFile("file")
				if err != nil {
					t.Error(err)
					return
				}
				b, _ := io.ReadAll(in)
				file, size = h.Filename, len(b)
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, "saved")
			}
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			part, _ := form.CreateFormFile("file", "demo.mov")
			_, _ = part.Write(video)
			_ = form.Close()

			w := f.ask("POST", "/api/open/videos/upload?folder=private-name", &body,
				"Content-Type", form.FormDataContentType(), "Authorization", "Bearer mine", "Cookie", model.SessionCookieName+"=x; csrf=1",
				"X-Tapas-Id", "bob-0000", "X-Tapas-Groups", "javo-admins")
			if w.Code != http.StatusCreated || w.Body.String() != "saved" {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if file != "demo.mov" || size != len(video) || query != "folder=private-name" {
				t.Errorf("the app got %q of %d bytes, query %q", file, size, query)
			}
			wantPath := "/upload"
			if urls.Mode == "" {
				wantPath = "/u/" + apitest.LocalAlice() + "/videos/upload"
			}
			if path != wantPath || urls.Mode != "" && !strings.HasSuffix(host, "-videos.apps.example.com") {
				t.Errorf("the app was asked for %q on %q", path, host)
			}
			if got.Get("X-Tapas-Id") != apitest.LocalAlice() || got.Get("X-Tapas-User") != "alice" || len(got.Values("X-Tapas-Id")) != 1 {
				t.Errorf("the app was told %q %q asks", got.Values("X-Tapas-Id"), got.Get("X-Tapas-User"))
			}
			if got.Get("Authorization") != "" || got.Get("Cookie") != "csrf=1" {
				t.Errorf("the app got Authorization %q, Cookie %q", got.Get("Authorization"), got.Get("Cookie"))
			}
			rows, details := f.uses()
			wantUse(t, details, openRow{Method: "POST", Path: "/upload", Outcome: "ok", Status: 201})
			e := rows[0]
			if e.Actor != apitest.LocalAlice() || e.ObjectName != "videos" || e.ObjectOwner != apitest.LocalAlice() || !e.Allowed || !strings.HasPrefix(e.Via, "token:") {
				t.Errorf("audit row %+v", e)
			}
			if strings.Contains(string(e.Detail), "private-name") {
				t.Errorf("the audit row holds the query: %s", e.Detail)
			}
		})
	}
}

// Only the chat's own agent, with full API access, uses apps this way.
func TestNoOtherCallerOpensAppsThroughTheAPI(t *testing.T) {
	coder := apitest.CodingAgentTemplate()
	pi, helper := appOf(apitest.LocalAlice(), "pi", "coder"), appOf(apitest.LocalAlice(), "helper", "tokened")
	tokened := openTemplate("tokened", "fastapi", func(s *model.TemplateSpec) { s.APIToken = true })
	f := newOpenFixture(t, config.URLs{}, coder, pi, tokened, helper)
	alice := f.LoginAlice()
	personal := f.NewToken(alice, `{"name":"mine","scope":"read-write"}`).Token
	for name, tok := range map[string]string{
		"another coding agent": f.AppToken(pi, token.ScopeReadWrite),
		"another app":          f.AppToken(helper, token.ScopeReadWrite),
		"the person's token":   personal,
	} {
		w := f.Bearer("GET", "/api/open/videos/", "", tok, nil)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "chat") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := f.DoWith("GET", "/api/open/videos/", "", alice, nil); w.Code != http.StatusForbidden {
		t.Errorf("a browser session: %d %s", w.Code, w.Body)
	}
	if w := f.Do("GET", "/api/open/videos/", "", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("nobody: %d", w.Code)
	}
	if f.asked.Load() != 0 {
		t.Errorf("the app got %d requests", f.asked.Load())
	}
}

// Apps that are not the person's are not there at all, whoever may open
// them in a browser.
func TestTheChatsAgentReachesOnlyItsPersonsApps(t *testing.T) {
	shared := appOf("bob-0000", "bobs", "web")
	shared.Sharing.Access = model.AccessPublic
	f := newOpenFixture(t, config.URLs{}, shared)
	for _, p := range []string{"/api/open/bobs/", "/api/open/bob-0000/bobs/", "/api/open/nope/", "/api/open/local-alice-videos/", "/api/open/BOBS/"} {
		if w := f.ask("GET", p, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	if f.asked.Load() != 0 {
		t.Errorf("an app got %d requests", f.asked.Load())
	}
}

// No app that gives whoever opens it a shell, an editor, a kernel or an
// agent is reached, the chat itself included, nor a preview of a pull request.
func TestTheChatsAgentReachesNoAppThatRunsWhatItIsTold(t *testing.T) {
	var objs []any
	names := []string{"chat"}
	add := func(name, kind string, change func(*model.TemplateSpec)) {
		objs = append(objs, openTemplate(name, kind, change), appOf(apitest.LocalAlice(), name, name))
		names = append(names, name)
	}
	for _, kind := range []string{"terminal", "jupyterlab", "whybook", "claude-code", "pi", "herdr", "harf", "vscode", "rstudio", "marimo", "pluto"} {
		add(kind, kind, nil)
	}
	add("own-agent", "custom", func(s *model.TemplateSpec) { s.Category = model.CategoryAgents })
	add("own-editor", "custom", func(s *model.TemplateSpec) { s.Category = "notebooks" })
	add("names-an-agent", "custom", func(s *model.TemplateSpec) { s.Agent = "pi" })
	add("own-lab", "custom", func(s *model.TemplateSpec) { s.Activity = model.ActivityJupyter })
	f := newOpenFixture(t, openURLs, objs...)
	parent := f.GetWorkspace(apitest.LocalAlice(), "videos")
	child := appOf(apitest.LocalAlice(), "videos-pr-7", "web")
	child.ParentID = parent.ID
	gatewaytest.Seed(t, f.Db, []any{child})
	for _, n := range append(names, child.Name) {
		w := f.ask("GET", "/api/open/"+n+"/", nil)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s", n, w.Code, w.Body)
		}
	}
	if f.asked.Load() != 0 {
		t.Errorf("an app got %d requests", f.asked.Load())
	}
}

// A path never leaves the app, and an upgrade or an odd method is refused.
func TestARequestToAnAppStaysInTheApp(t *testing.T) {
	f := newOpenFixture(t, config.URLs{})
	var paths []string
	f.app = func(_ http.ResponseWriter, r *http.Request) { paths = append(paths, r.URL.EscapedPath()) }
	for _, p := range []string{"/api/open/videos/../../me", "/api/open/videos/%2e%2e/%2e%2e/me", "/api/open/videos/..%2f..%2fme", "/api%2fopen%2fvideos%2fx", "/%61pi/open/videos/x"} {
		if w := f.ask("GET", p, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	for _, m := range []string{"TRACE", "PROPFIND"} {
		if w := f.ask(m, "/api/open/videos/x", nil); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", m, w.Code)
		}
	}
	if w := f.ask("GET", "/api/open/videos/ws", nil, "Connection", "Upgrade", "Upgrade", "websocket"); w.Code != http.StatusBadRequest {
		t.Errorf("a websocket: %d %s", w.Code, w.Body)
	}
	if len(paths) != 0 {
		t.Fatalf("the app was asked for %q", paths)
	}
	// What is part of a name stays part of it.
	if w := f.ask("GET", "/api/open/videos/a%2Fb%20c", nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if want := "/u/" + apitest.LocalAlice() + "/videos/a%2Fb%20c"; len(paths) != 1 || paths[0] != want {
		t.Errorf("the app was asked for %q, want %q", paths, want)
	}
}

// A redirect within the app stays on the agent's address of it; one to
// anywhere else is only told: a client that followed it would ask the
// agent's helper, which would add its token.
func TestARedirectNeverTakesTheAgentOutOfTheApp(t *testing.T) {
	alice := apitest.LocalAlice()
	for name, c := range map[string]struct {
		urls                config.URLs
		location, want, out string
	}{
		"its own path":           {openURLs, "/done?id=1", "/api/open/videos/done?id=1", ""},
		"relative":               {openURLs, "next", "/api/open/videos/a/next", ""},
		"the platform's path":    {openURLs, "/api/plans", "/api/open/videos/api/plans", ""},
		"another host":           {openURLs, "https://javo.example.com/api/plans", "", "https://javo.example.com/api/plans"},
		"another host, no name":  {openURLs, "//evil.example.org/api/plans", "", "//evil.example.org/api/plans"},
		"not a web address":      {openURLs, "file:///etc/passwd", "", "file:///etc/passwd"},
		"under its prefix":       {config.URLs{}, "/u/" + alice + "/videos/done", "/api/open/videos/done", ""},
		"outside its prefix":     {config.URLs{}, "/api/plans", "", "/api/plans"},
		"another app beside it":  {config.URLs{}, "/u/" + alice + "/videos2/x", "", "/u/" + alice + "/videos2/x"},
		"out of it by dot paths": {config.URLs{}, "/u/" + alice + "/videos/../../../api/plans", "", "/u/" + alice + "/videos/../../../api/plans"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOpenFixture(t, c.urls)
			f.app = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", c.location)
				w.WriteHeader(http.StatusTemporaryRedirect)
			}
			w := f.ask("POST", "/api/open/videos/a/b", strings.NewReader("x"))
			if w.Code != http.StatusTemporaryRedirect || w.Header().Get("Location") != c.want || w.Header().Get("Tapas-Redirect") != c.out {
				t.Errorf("%d Location %q, Tapas-Redirect %q", w.Code, w.Header().Get("Location"), w.Header().Get("Tapas-Redirect"))
			}
		})
	}
}

// An app's cookies reach the agent for its address of the app, so a form
// that needs one works, and none can be the platform's.
func TestAnAppsCookiesAreForTheAppAlone(t *testing.T) {
	f := newOpenFixture(t, openURLs)
	f.app = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add("Set-Cookie", "csrf=1; Path=/; Domain=example.com")
		w.Header().Add("Set-Cookie", model.SessionCookieName+"=x")
	}
	got := f.ask("GET", "/api/open/videos/", nil).Header().Values("Set-Cookie")
	if len(got) != 1 || got[0] != "csrf=1; Path=/api/open/videos" {
		t.Errorf("cookies %q", got)
	}
}

// A stopped app is not started, as when a browser opens it, and the agent
// is told; an app that does not answer is said so and still logged.
func TestAStoppedOrSilentAppSaysSo(t *testing.T) {
	stopped := appOf(apitest.LocalAlice(), "stopped", "web")
	stopped.Paused = true
	f := newOpenFixture(t, openURLs, stopped)
	if w := f.ask("GET", "/api/open/stopped/", nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "/start") {
		t.Errorf("stopped: %d %s", w.Code, w.Body)
	}
	f.app = func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	if w := f.ask("POST", "/api/open/videos/", strings.NewReader("x")); w.Code != http.StatusBadGateway {
		t.Errorf("silent: %d %s", w.Code, w.Body)
	}
	_, details := f.uses()
	wantUse(t, details, openRow{Method: "POST", Path: "/", Outcome: "no_answer", Status: 502})
}

// Reading the API is all a chat whose owner lowered its access may do.
func TestAReadOnlyChatOpensNoApp(t *testing.T) {
	f := newOpenFixture(t, openURLs)
	app := f.GetWorkspace(apitest.LocalAlice(), "chat")
	if _, err := f.Db.Apps().UpdateSpec(context.Background(), model.Actor{Person: app.Owner}, app.ID, app.Version, func(a *model.App) error {
		a.APIAccess = model.APIAccessRead
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.helper = f.helperWith(f.AppToken(app, token.ScopeRead))
	if w := f.ask("GET", "/api/open/videos/", nil); w.Code != http.StatusForbidden || f.asked.Load() != 0 {
		t.Errorf("%d %s, asked %d", w.Code, w.Body, f.asked.Load())
	}
}

// A request still open ends once the agent may not send it any more.
func TestAnOpenRequestToAnAppEndsWithTheAgentsAccess(t *testing.T) {
	f := newOpenFixture(t, openURLs)
	f.app = func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "first")
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}
	helper := httptest.NewServer(f.helper)
	defer helper.Close()
	res, err := http.Get(helper.URL + "/api/open/videos/feed")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	first := make([]byte, 5)
	if _, err := io.ReadFull(res.Body, first); err != nil || string(first) != "first" {
		t.Fatalf("%q %v", first, err)
	}
	app := f.GetWorkspace(apitest.LocalAlice(), "chat")
	if err := f.Db.Apps().MarkDeleted(context.Background(), model.Actor{Person: app.Owner}, app.ID); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, res.Body); close(ended) }()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the request is still open")
	}
}

// An answer whose audit row cannot be written is kept from the agent.
func TestNoAnswerFromAnAppWithoutItsAuditRow(t *testing.T) {
	f := newOpenFixture(t, openURLs)
	f.app = func(w http.ResponseWriter, _ *http.Request) {
		storetest.Exec(t, f.Db, "DROP TABLE audit_events")
		_, _ = io.WriteString(w, "what the app says")
	}
	w := f.ask("GET", "/api/open/videos/", nil)
	if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "what the app says") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

// An app may act on the first bytes of a request that is still open: the
// audit row is there before it gets any.
func TestTheAuditRowIsThereBeforeTheAppActs(t *testing.T) {
	f := newOpenFixture(t, openURLs)
	acted := make(chan []openRow, 1)
	f.app = func(_ http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadFull(r.Body, make([]byte, 5)); err != nil {
			t.Error(err)
		}
		_, rows := f.uses()
		acted <- rows
		_, _ = io.Copy(io.Discard, r.Body)
	}
	body, send := io.Pipe()
	done := make(chan struct{})
	go func() { f.ask("POST", "/api/open/videos/act", body); _ = body.Close(); close(done) }()
	_, _ = io.WriteString(send, "first")
	select {
	case rows := <-acted:
		if len(rows) != 1 || rows[0].Outcome != "sent" || rows[0].Path != "/act" || rows[0].Status != 0 {
			t.Errorf("rows while the request is open: %+v", rows)
		}
	case <-time.After(10 * time.Second):
		t.Error("the app got nothing")
	}
	_ = send.Close()
	<-done
}

// A use that cannot be recorded does not happen.
func TestNoRequestReachesAnAppWithoutItsAuditRow(t *testing.T) {
	f := newOpenFixture(t, openURLs)
	storetest.Exec(t, f.Db, "DROP TABLE audit_events")
	w := f.ask("POST", "/api/open/videos/act", strings.NewReader("x"))
	if w.Code != http.StatusInternalServerError || f.asked.Load() != 0 {
		t.Errorf("%d %s, asked %d", w.Code, w.Body, f.asked.Load())
	}
}

// An agent in a loop is told to wait, after far more requests than a page
// with many files or an upload in parts makes at once.
func TestTheChatsAgentIsLimitedInHowOftenItAsks(t *testing.T) {
	f := newOpenFixture(t, openURLs)
	for i := range 2000 {
		w := f.ask("GET", "/api/open/nope/", nil)
		if w.Code == http.StatusNotFound {
			continue
		}
		if s, err := strconv.Atoi(w.Header().Get("Retry-After")); w.Code != http.StatusTooManyRequests || err != nil || s < 1 {
			t.Fatalf("%d %s, Retry-After %q", w.Code, w.Body, w.Header().Get("Retry-After"))
		}
		if i < 300 {
			t.Errorf("limited after %d requests", i)
		}
		return
	}
	t.Fatal("never limited")
}

// An agent holds only so many requests open, and gets a place back when one
// ends.
func TestTheChatsAgentHoldsOnlySoManyRequestsOpen(t *testing.T) {
	f := newOpenFixture(t, openURLs)
	open, end := make(chan struct{}, 100), make(chan struct{})
	f.app = func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hold" {
			open <- struct{}{}
			<-end
		}
	}
	var wg sync.WaitGroup
	held, limited := 0, false
	for ; held < 100 && !limited; held++ {
		full := make(chan int, 1)
		wg.Go(func() { full <- f.ask("GET", "/api/open/videos/hold", nil).Code })
		select {
		case <-open:
		case code := <-full:
			limited = true
			if code != http.StatusTooManyRequests {
				t.Errorf("answer %d", code)
			}
		}
	}
	if !limited || held < 10 {
		t.Errorf("limited %v after %d", limited, held)
	}
	close(end)
	wg.Wait()
	if w := f.ask("GET", "/api/open/videos/", nil); w.Code != http.StatusOK {
		t.Errorf("after they ended: %d %s", w.Code, w.Body)
	}
}

// What a private chat sends to an app made for a Slack channel can end up on
// the volume the channel's agent reads: from then on nothing of that channel
// is shown there. It is so before the app is asked anything.
func TestAskingAnAppOfAChannelInPrivateClosesTheChannel(t *testing.T) {
	t.Parallel()
	f := newOpenFixture(t, openURLs)
	ctx := t.Context()
	c, err := f.Db.Channels().Ensure(ctx, gatewaytest.Namespace, apitest.LocalAlice(), "T1/C1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Db.Apps().Create(ctx, model.Actor{Person: apitest.LocalAlice(), Agent: "work", Channel: c.ID}, appOf(apitest.LocalAlice(), "votes", "web")); err != nil {
		t.Fatal(err)
	}
	closed := false
	f.app = func(w http.ResponseWriter, _ *http.Request) {
		now, err := f.Db.Channels().Get(ctx, c.ID)
		closed = err == nil && now.Closed()
	}
	if w := f.ask("GET", "/api/open/votes/?note=private", nil); w.Code != http.StatusOK || !closed {
		t.Errorf("%d %s, closed by then: %t", w.Code, w.Body, closed)
	}
}
