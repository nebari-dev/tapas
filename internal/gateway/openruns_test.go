package gateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/confine"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// openRun has alice's agent answer the conversation c1 in the open.
func openRun(t *testing.T, f agentFixture) func() store.OpenRun {
	t.Helper()
	app := f.GetWorkspace(apitest.LocalAlice(), "pi")
	runs := f.Db.OpenRuns()
	if err := runs.Open(context.Background(), "c1", store.OpenRunApp(app.Namespace, app.ObjectName()), time.Now()); err != nil {
		t.Fatal(err)
	}
	return func() store.OpenRun {
		t.Helper()
		r, err := runs.Get(context.Background(), "c1")
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
}

// channelFixture is an agentFixture whose platform locks agents in, with
// alice's apps:
//
//	plain      a dashboard in agents/plain, which her agent made
//	page       a page in agents/page, which her agent made
//	hers       a dashboard in agents/hers, which she made
//	kept       one whose code Tapas keeps
//	keyed      one that holds a secret of hers
//	lifted     one she let out in the browser after it was confined
//	image      an image of its own
//	top        a file at the top of her home
//	whole      one whose folder is around the agent's own
//	nightly    a dashboard whose folder a job of hers runs
type channelFixture struct {
	agentFixture
	run func() store.OpenRun
}

func newChannelFixture(t *testing.T, o apitest.Options) channelFixture {
	t.Helper()
	o.LockAgents = true
	f := newAgentFixtureWith(t, true, o)
	ctx, by := context.Background(), model.Actor{System: model.SystemController}
	for name, change := range map[string]func(*model.TemplateSpec){
		"streamlit":   func(s *model.TemplateSpec) { s.Category, s.PodFiles = "dashboards", true },
		"static-site": func(s *model.TemplateSpec) { s.Category, s.PodFiles, s.FileExtensions = "web", true, []string{".html"} },
		"container":   func(s *model.TemplateSpec) { s.Category, s.UserImage, s.Image, s.FileExtensions = "web", true, "", nil },
	} {
		tpl := gatewaytest.Template(name, "streamlit")
		tpl.Source, tpl.Spec.FromRepo = "admin", model.FromRepoOptional
		change(&tpl.Spec)
		version := int64(0)
		if had, err := f.Db.Templates().Get(ctx, name); err == nil {
			version = had.Version
		}
		if _, err := f.Db.Templates().Put(ctx, by, *tpl, version); err != nil {
			t.Fatal(err)
		}
	}
	add := func(name, template, file string, change func(*model.App)) {
		app := gatewaytest.Workspace(name, apitest.LocalAlice(), name)
		app.Template, app.File = template, file
		if change != nil {
			change(app)
		}
		if _, err := f.Db.Apps().Create(ctx, by, app); err != nil {
			t.Fatal(name, err)
		}
	}
	add("page", "static-site", "agents/page/index.html", func(a *model.App) { a.MadeBy = "pi" })
	add("hers", "streamlit", "agents/hers/app.py", nil)
	add("kept", "streamlit", "app.py", func(a *model.App) { a.Source = &model.Source{Managed: true} })
	add("lifted", "streamlit", "agents/lifted/app.py", func(a *model.App) { a.MadeBy, a.Confined = "pi", model.ConfinedNoMore })
	add("image", "container", "", func(a *model.App) { a.Image = "registry.example.com/a/b:1" })
	add("top", "streamlit", "app.py", func(a *model.App) { a.MadeBy = "pi" })
	add("whole", "streamlit", "projects/app.py", func(a *model.App) { a.MadeBy = "pi" })
	add("nightly", "streamlit", "reports/app.py", func(a *model.App) { a.MadeBy = "pi" }) // plainjob runs reports/sales.ipynb
	for name, file := range map[string]string{"plain": "agents/plain/app.py", "keyed": "agents/keyed/app.py"} {
		app := f.GetWorkspace(apitest.LocalAlice(), name)
		if _, err := f.Db.Apps().UpdateSpec(ctx, model.Actor{Person: apitest.LocalAlice(), Token: "t", Agent: "pi"}, app.ID, app.Version, func(a *model.App) error { a.File = file; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	for _, app := range f.Apps() {
		if err := f.Db.Apps().SetStatus(ctx, app.ID, app.Version, model.AppStatus{Phase: "Running"}); err != nil {
			t.Fatal(err)
		}
	}
	runs, pi := f.Db.OpenRuns(), f.GetWorkspace(apitest.LocalAlice(), "pi")
	if err := errors.Join(runs.Open(ctx, "c2", store.OpenRunApp(pi.Namespace, pi.ObjectName()), time.Now()), runs.PrivateRun(ctx, "c2", "your files", time.Now())); err != nil {
		t.Fatal(err)
	}
	return channelFixture{f, openRun(t, f)}
}

// controller replaces the pods of confined apps, as the controller does,
// until the test ends.
func (f channelFixture) controller(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			apps, _ := f.Db.Apps().ListAll(ctx)
			for _, app := range apps {
				if app.Confined == model.Confined && !app.Status.Confined {
					_ = f.Db.Apps().SetStatus(ctx, app.ID, app.Version, model.AppStatus{Phase: "Running", Confined: true})
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	t.Cleanup(func() { stop(); <-done })
}

func plan(action, target string) string {
	return `{"source":"mcp:agent","proposal":{"action":"` + action + `","target":"` + target + `"}}`
}

func createPlan(params string) string {
	return `{"source":"mcp:agent","proposal":{"action":"create-app","target":"New one","params":` + params + `}}`
}

// What an agent needs to work on apps leaves its run in the open, as long
// as the platform holds each app to its own folder, which it then does.
// Anything else it asks the API for, also what nobody thought of, has turned
// the run private by the time it is answered.
func TestOnlyWorkOnAppsLeavesARunOpen(t *testing.T) {
	t.Parallel()
	const own = "projects/pi/channels/c1/"
	for _, c := range []struct {
		request, body string
		open          bool
		// confines is the app that is held to its own folder after.
		confines string
	}{
		{request: "GET /api/templates", open: true}, {request: "GET /api/sizes", open: true}, {request: "GET /api/environments"},
		{request: "GET /api/me", open: true}, {request: "GET /api/workspaces", open: true}, {request: "GET /api/workspaces/plain", open: true},
		{request: "GET /api/jobs", open: true}, {request: "POST /api/workspaces/plain/stop", open: true},
		{request: "GET /api/workspaces/nobodys/logs", open: true}, // there is none
		{request: "GET /api/me?full=true"}, {request: "GET /api/workspaces?full=true"}, {request: "GET /api/workspaces/plain?full=true"}, {request: "GET /api/jobs?full=true"},

		// The person's apps, changed, started or restarted.
		{request: "POST /api/workspaces/plain/restart", open: true, confines: "plain"},
		{request: "POST /api/workspaces/plain/start", open: true, confines: "plain"},
		{request: "POST /api/workspaces/page/redeploy", open: true, confines: "page"},
		{request: "PUT /api/workspaces/plain/launch", body: `{}`, open: true, confines: "plain"},
		{request: "PUT /api/workspaces/plain/env", body: `{"env":[{"name":"A","value":"1"}]}`, open: true, confines: "plain"},
		{request: "PUT /api/workspaces/plain/env", body: `{"env":[{"name":"A","secret":"API_KEY"}]}`},
		{request: "PUT /api/workspaces/plain/env", body: `{"env":[{"name":"A","Secret":"API_KEY"}]}`},
		{request: "POST /api/plans", body: plan("restart", "plain"), open: true, confines: "plain"},
		{request: "POST /api/plans", body: plan("resize", "plain"), open: true, confines: "plain"},
		{request: "POST /api/plans", body: plan("publish-draft", "kept"), open: true},
		{request: "POST /api/workspaces/kept/restart", open: true},
		{request: "GET /api/workspaces/kept/logs", open: true}, {request: "GET /api/workspaces/kept/thumbnail", open: true},
		{request: "GET /api/code/" + apitest.LocalAlice() + "/kept.git/info/refs?service=git-upload-pack", open: true},

		// The platform confines no app that she made: it may need more.
		{request: "POST /api/workspaces/hers/restart"}, {request: "PUT /api/workspaces/hers/launch", body: `{}`}, {request: "POST /api/plans", body: plan("resize", "hers")},
		{request: "GET /api/workspaces/hers/logs"},
		// What the platform cannot hold to a folder of its own.
		{request: "POST /api/workspaces/keyed/restart"}, {request: "POST /api/workspaces/lifted/restart"}, {request: "POST /api/workspaces/image/restart"},
		{request: "POST /api/workspaces/top/restart"}, {request: "POST /api/workspaces/whole/restart"}, {request: "POST /api/workspaces/nightly/restart"},
		{request: "POST /api/plans", body: plan("restart", "keyed")},
		{request: "POST /api/plans", body: plan("attach-secret", "plain")}, {request: "POST /api/plans", body: plan("job-connectors", "plainjob")},
		{request: "POST /api/plans", body: `{}`}, {request: "POST /api/plans", body: `not json`},

		// What an app that was not held to its folder wrote.
		{request: "GET /api/workspaces/plain/logs?tail=5"}, {request: "GET /api/workspaces/plain/logs/stream"}, {request: "GET /api/workspaces/plain/diagnosis"},
		{request: "GET /api/workspaces/plain/events"}, {request: "GET /api/workspaces/plain/steps/Started/log"}, {request: "GET /api/workspaces/keyed/logs"}, {request: "GET /api/workspaces/plain/thumbnail"},

		// New apps, in the run's own folder only, with nothing else to them.
		{request: "POST /api/workspaces", body: `{"displayName":"New one","template":"streamlit","file":"` + own + `new/app.py"}`, open: true, confines: "new-one"},
		{request: "POST /api/plans", body: createPlan(`{"template":"streamlit","file":"` + own + `new/app.py"}`), open: true, confines: "new-one"},
		{request: "POST /api/workspaces", body: `{"displayName":"New one","template":"streamlit","file":"taxes/app.py"}`},
		{request: "POST /api/workspaces", body: `{"displayName":"New one","template":"streamlit","file":"` + own + `../../../../taxes/app.py"}`},
		{request: "POST /api/workspaces", body: `{"displayName":"New one","template":"streamlit","file":"agents/plain/app.py"}`},
		// The folder of a conversation that is private, or never was open.
		{request: "POST /api/workspaces", body: `{"displayName":"New one","template":"streamlit","file":"projects/pi/channels/c2/new/app.py"}`},
		{request: "POST /api/plans", body: createPlan(`{"template":"streamlit","file":"projects/pi/channels/c3/new/app.py"}`)},
		{request: "POST /api/workspaces", body: `{"displayName":"New one","template":"streamlit","file":"` + own + `new/app.py","file ":"x"}`},
		{request: "POST /api/workspaces", body: `{"displayName":"New one","template":"streamlit","File":"taxes/app.py","file":"` + own + `new/app.py"}`},
		{request: "POST /api/workspaces", body: `{"displayName":"New one","template":"streamlit","sample":true}`},
		{request: "POST /api/workspaces", body: `{"displayName":"New one","template":"streamlit","file":"` + own + `new/app.py","env":[{"name":"K","secret":"API_KEY"}]}`},
		{request: "POST /api/workspaces", body: `{"displayName":"New one","template":"pi","file":"` + own + `new"}`},
		{request: "POST /api/plans", body: createPlan(`{"template":"streamlit","file":"taxes/app.py"}`)},
		{request: "POST /api/plans", body: createPlan(`{"template":"streamlit","files":"{}"}`)},

		// Jobs run outside any such folder, and the rest is hers.
		{request: "GET /api/jobs/plainjob"}, {request: "POST /api/jobs", body: `{}`}, {request: "POST /api/jobs/plainjob/run", body: `{}`},
		{request: "GET /api/jobs/plainjob/runs/r-1/log"},
		{request: "GET /api/chat/conversations"}, {request: "GET /api/memories"}, {request: "GET /api/files?path="}, {request: "GET /api/plans"},
		{request: "GET /api/secret-names"}, {request: "GET /api/home"}, {request: "GET /api/workspaces/export"}, {request: "GET /api/approval-requests"},
		{request: "GET /api/workspaces/plain/sharing"}, {request: "GET /api/workspaces/kept/drafts?owner=bob-0000"},
		{request: "POST /api/workspaces/kept/restart?owner=bob-0000"}, {request: "GET /api/workspaces/kept?owner=bob-0000"},
		{request: "GET /api/code/bob-0000/bobs.git/info/refs?service=git-upload-pack"},
		// No list names these: a request to one of her apps, and a route of
		// tomorrow's.
		{request: "GET /api/open/plain/"}, {request: "GET /api/workspaces/plain/never-heard-of-it"}, {request: "GET /api/never-heard-of-it"},
	} {
		t.Run(c.request+" "+c.body, func(t *testing.T) {
			t.Parallel()
			f := newChannelFixture(t, apitest.Options{})
			f.controller(t)
			method, path, _ := strings.Cut(c.request, " ")
			w := f.agent(method, path, c.body)
			if got := f.run(); got.Open(time.Now()) != c.open || !c.open && got.Needs == "" {
				t.Errorf("open %v (%q), want %v; answered %d %s", got.Open(time.Now()), got.Needs, c.open, w.Code, w.Body)
			}
			for _, app := range f.Apps() {
				if confined := app.Confined == model.Confined; confined != (app.Name == c.confines) {
					t.Errorf("%s: confined %v; answered %d %s", app.Name, confined, w.Code, w.Body)
				}
			}
		})
	}
}

// What is said of an app or a job in the open is which it is, how it is and
// where: nothing of what it runs with, was asked or found out. Asked for all
// of it, the run is private first.
func TestAnOpenRunIsToldOnlyWhichAppsThereAre(t *testing.T) {
	t.Parallel()
	const hers = "acme-merger"
	f := newChannelFixture(t, apitest.Options{})
	f.controller(t)
	ctx, by := context.Background(), model.Actor{System: model.SystemController}
	app := f.GetWorkspace(apitest.LocalAlice(), "plain")
	if _, err := f.Db.Apps().UpdateSpec(ctx, by, app.ID, app.Version, func(a *model.App) error {
		a.Env, a.AgentPrompt, a.Command = []model.EnvVar{{Name: "CUSTOMER", Value: hers}}, hers, "python "+hers
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	jobs, err := f.Db.Jobs().List(ctx, apitest.LocalAlice())
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		r, err := f.Db.Jobs().RecordRun(ctx, model.Run{Handle: j.Name + "-1", JobID: j.ID, Trigger: "manual", StartTime: time.Now(), FinishTime: time.Now(), Outcome: "Succeeded", Parameters: map[string]string{"who": hers}})
		if err == nil {
			err = f.Db.Jobs().SetRunResult(ctx, r.ID, hers)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	allowed := []string{"items", "name", "displayName", "template", "phase", "url", "id", "state", "approveURL"}
	var check func(what string, v any)
	check = func(what string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for field, value := range v {
				if !slices.Contains(allowed, field) {
					t.Errorf("%s says %s: %v", what, field, value)
				}
				check(what, value)
			}
		case []any:
			for _, item := range v {
				check(what, item)
			}
		}
	}
	for _, c := range [][3]string{
		{"GET", "/api/me"}, {"GET", "/api/workspaces"}, {"GET", "/api/workspaces/plain"}, {"GET", "/api/jobs"},
		{"POST", "/api/workspaces/plain/stop"}, {"POST", "/api/workspaces/plain/restart"}, {"PUT", "/api/workspaces/plain/launch", `{}`},
		{"PUT", "/api/workspaces/plain/idle-stop", `{"idleStopMinutes":60}`}, {"POST", "/api/plans", plan("start", "plain")},
	} {
		w := f.agent(c[0], c[1], c[2])
		var got any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code >= 300 || strings.Contains(w.Body.String(), hers) || !strings.Contains(w.Body.String(), "ame") && c[1] != "/api/plans" {
			t.Errorf("%s %s: %d %s", c[0], c[1], w.Code, w.Body)
		}
		check(c[1], got)
		if !f.run().Open(time.Now()) {
			t.Fatalf("%s %s: private (%q)", c[0], c[1], f.run().Needs)
		}
	}
	// A refusal is said, and what was filled in in it is not.
	if w := f.agent("POST", "/api/plans", plan("start", "plain")); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"... is already like that`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if w := f.agent("GET", "/api/workspaces/plain?full=true", ""); f.run().Open(time.Now()) || !strings.Contains(w.Body.String(), hers) {
		t.Errorf("in full: open %v, %s", f.run().Open(time.Now()), w.Body)
	}
}

// What the app asks for between two answers, when the shell left something
// running, is in no later answer that others read.
func TestARunIsPrivateAfterSomethingWasAskedForSinceItEnded(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/api/memories", "/api/chat/conversations", "/api/jobs/plainjob", "/api/home", "/api/plans", "/api/workspaces"} {
		f := newChannelFixture(t, apitest.Options{})
		ctx, runs, pi := context.Background(), f.Db.OpenRuns(), f.GetWorkspace(apitest.LocalAlice(), "pi")
		if err := runs.End(ctx, "c1", time.Now()); err != nil {
			t.Fatal(err)
		}
		f.agent("GET", path, "")
		if err := runs.Open(ctx, "c1", store.OpenRunApp(pi.Namespace, pi.ObjectName()), time.Now()); err != nil {
			t.Fatal(err)
		}
		if got, want := f.run().Open(time.Now()), path == "/api/workspaces"; got != want {
			t.Errorf("%s: open again %v", path, got)
		}
	}
}

// An app is worked on in the open only once nothing of it runs with more
// than its folder: a pod that does not end in time makes the run private,
// before the request is answered.
func TestAnAppThatIsNotConfinedInTimeIsPrivate(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t, apitest.Options{ConfineSettle: time.Millisecond})
	wantCode(t, "restart", f.agent("POST", "/api/workspaces/plain/restart", ""), http.StatusOK)
	if got := f.run(); got.Open(time.Now()) || !strings.Contains(got.Needs, "Restart an app") {
		t.Errorf("open %v, %q", got.Open(time.Now()), got.Needs)
	}
}

// What holds an app to its folder is asked each time, not once: after its
// owner let it out in the browser, or gave it a secret, a later run that
// reads what it wrote is private.
func TestAnAppLetOutIsPrivateToLaterRuns(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"let out": `{"env":[{"name":"A","value":"2"}]}`, "given a secret": `{"env":[{"name":"K","secret":"API_KEY"}]}`,
	} {
		f := newChannelFixture(t, apitest.Options{})
		f.controller(t)
		wantCode(t, "restart", f.agent("POST", "/api/workspaces/plain/restart", ""), http.StatusOK)
		f.agent("GET", "/api/workspaces/plain/logs", "")
		if !f.run().Open(time.Now()) {
			t.Fatalf("%s: private before: %q", name, f.run().Needs)
		}
		wantCode(t, name, f.Do("PUT", "/api/workspaces/plain/env", body, f.alice), http.StatusOK)
		f.agent("GET", "/api/workspaces/plain/logs", "")
		if f.run().Open(time.Now()) {
			t.Errorf("%s: its log was read in the open", name)
		}
	}
}

// The owner takes the hold off an app in the browser, and no token does. The
// agent does not confine it again.
func TestTheOwnerLetsAnAppOutOfItsFolder(t *testing.T) {
	t.Parallel()
	const route = "/api/workspaces/plain/confined"
	f := newChannelFixture(t, apitest.Options{})
	f.controller(t)
	began := time.Now()
	wantCode(t, "restart", f.agent("POST", "/api/workspaces/plain/restart", ""), http.StatusOK)
	apps := confine.Apps{DB: f.Db, Lock: true}
	if held, err := apps.Since(context.Background(), apitest.LocalAlice(), began); err != nil || !slices.Equal(held, []string{"Plain"}) {
		t.Errorf("confined since: %q %v", held, err)
	}
	if held, _ := apps.Since(context.Background(), apitest.LocalAlice(), time.Now()); held != nil {
		t.Errorf("confined after: %q", held)
	}
	if w := f.agent("DELETE", route, ""); w.Code != http.StatusForbidden {
		t.Errorf("the agent: %d %s", w.Code, w.Body)
	}
	w := f.Do("DELETE", route, "", f.alice)
	if app := f.GetWorkspace(apitest.LocalAlice(), "plain"); w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"confined":true`) || app.Confined != model.ConfinedNoMore {
		t.Errorf("the owner: %d, confined %q", w.Code, app.Confined)
	}
	pi := f.GetWorkspace(apitest.LocalAlice(), "pi")
	if err := f.Db.OpenRuns().Open(context.Background(), "c9", store.OpenRunApp(pi.Namespace, pi.ObjectName()), time.Now()); err != nil {
		t.Fatal(err)
	}
	f.agent("POST", "/api/workspaces/plain/restart", "")
	if r, _ := f.Db.OpenRuns().Get(context.Background(), "c9"); r.Open(time.Now()) || f.GetWorkspace(apitest.LocalAlice(), "plain").Confined != model.ConfinedNoMore {
		t.Errorf("worked on in the open again: %+v", r)
	}
}

// What the agent asks one of the person's apps for is private: the app gives
// it what they would see. The run is marked before the app gets any of it,
// an upload as well, and when it cannot be marked the app is not asked.
func TestARequestToTheirAppIsPrivateBeforeItIsSent(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/api/open/videos/", "/api/open/videos", "/api/open/videos/upload", "/api/open/videos/a%2Fb"} {
		f := newOpenFixture(t, openURLs)
		runs := f.Db.OpenRuns()
		if err := runs.Open(context.Background(), "c1", store.OpenRunApp(f.chat.Namespace, f.chat.ObjectName()), time.Now()); err != nil {
			t.Fatal(err)
		}
		var asked store.OpenRun
		f.app = func(w http.ResponseWriter, _ *http.Request) {
			asked, _ = runs.Get(context.Background(), "c1")
			_, _ = io.WriteString(w, "her films")
		}
		w := f.ask("POST", path, strings.NewReader("a film"))
		if f.asked.Load() != 1 || !asked.Private() || !strings.HasSuffix(asked.Needs, "(Use one of your apps)") {
			t.Errorf("%s: answered %d; the app was asked %d times, private %v, needs %q", path, w.Code, f.asked.Load(), asked.Private(), asked.Needs)
		}
	}
	f := newOpenFixture(t, openURLs)
	if err := f.Db.OpenRuns().Open(context.Background(), "c1", store.OpenRunApp(f.chat.Namespace, f.chat.ObjectName()), time.Now()); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, f.Db, "ALTER TABLE chat_open_runs RENAME COLUMN needs TO gone")
	if w := f.ask("GET", "/api/open/videos/", nil); w.Code != http.StatusInternalServerError || f.asked.Load() != 0 {
		t.Errorf("not marked: answered %d, asked %d times", w.Code, f.asked.Load())
	}
}

// Where the platform locks nothing in, no app of the home is worked on in
// the open.
func TestWithoutTheLockAppsArePrivate(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t, true)
	run := openRun(t, f)
	f.agent("POST", "/api/workspaces/plain/restart", "")
	if run().Open(time.Now()) {
		t.Error("open")
	}
}

// The chat asks what its shell may open before each command, and whether a
// file may be: the uploads and the folder of the conversation, and those of
// the apps that are confined. Asking confines none.
func TestWhatTheShellOfAnOpenAnswerReaches(t *testing.T) {
	t.Parallel()
	base := []string{"chat-uploads/c1", "projects/pi/channels/c1"}
	plain := append(slices.Clone(base), "agents/plain")
	for _, c := range []struct {
		name, ask, changed string
		folders            []string // nil: private
	}{
		{"a command", ``, "", base},
		{"its own file", `,"file":"projects/pi/channels/c1/x"`, "", base},
		{"after a change of an app", ``, "plain", plain},
		{"a file of that app", `,"file":"agents/plain/app.py"`, "plain", plain},
		{"a file of an app before any", `,"file":"agents/plain/app.py"`, "", nil},
		{"an app that holds a secret", `,"file":"agents/keyed/app.py"`, "", nil},
		{"an app she made", `,"file":"agents/hers/app.py"`, "", nil},
		{"a file of theirs", `,"file":"taxes/2025.txt"`, "", nil},
		{"another conversation's", `,"file":"projects/pi/channels/c2/x"`, "", nil},
		{"out of an app's folder", `,"file":"agents/plain/../../taxes/2025.txt"`, "plain", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newChannelFixture(t, apitest.Options{})
			f.controller(t)
			if c.changed != "" {
				wantCode(t, "restart", f.agent("POST", "/api/workspaces/"+c.changed+"/restart", ""), http.StatusOK)
			}
			w := f.agent("POST", "/api/chat/open", `{"conversation":"c1"`+c.ask+`}`)
			wantCode(t, c.name, w, http.StatusOK)
			var got struct {
				Private bool
				Project string
				Folders []string
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Private != (c.folders == nil) || !slices.Equal(got.Folders, c.folders) && c.folders != nil || got.Project != base[1] || f.run().Open(time.Now()) == got.Private {
				t.Errorf("%+v, open %v; want %v", got, f.run().Open(time.Now()), c.folders)
			}
			if app := f.GetWorkspace(apitest.LocalAlice(), "plain"); (app.Confined != "") != (c.changed != "") {
				t.Errorf("confined %q", app.Confined)
			}
		})
	}
}

// The person's own requests, in the browser, say nothing of the agent.
func TestThePersonsOwnRequestsLeaveTheRunOpen(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t, true)
	run := openRun(t, f)
	f.Do("GET", "/api/files?path=", "", f.alice)
	if !run().Open(time.Now()) {
		t.Error("the run turned private")
	}
}

// An app that is about to use what the gateway cannot see says so first.
// What it says in its own words goes nowhere.
func TestAnAppSaysThatItUsesSomethingPrivate(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]struct {
		code  int
		needs string
	}{
		`{"what":"files"}`: {http.StatusNoContent, "your files"}, `{"what":"tools"}`: {http.StatusNoContent, "a tool of your own"},
		`{"what":"her salary is 10"}`: {http.StatusUnprocessableEntity, ""},
	} {
		f := newAgentFixture(t, true)
		run := openRun(t, f)
		wantCode(t, body, f.agent("POST", "/api/chat/private", body), want.code)
		if got := run(); got.Open(time.Now()) != (want.needs == "") || got.Needs != want.needs {
			t.Errorf("%s: %+v", body, got)
		}
	}
}

// While an agent answers in the open its model is not told what the person
// said in other chats; before and after, it is.
func TestAnOpenRunIsNotToldMemories(t *testing.T) {
	t.Parallel()
	var seen string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	t.Cleanup(up.Close)
	f := newAgentFixtureWith(t, true, apitest.Options{Memory: &searchSpy{}, AgentModel: &agentproxy.Proxy{
		Upstream: apitest.FixedUpstream(agentproxy.Upstream{BaseURL: up.URL, APIKey: "sk-admin", Model: "m"}), MaxRequestBytes: 1 << 20,
	}})
	told := func() bool {
		t.Helper()
		wantCode(t, "a model call", f.agent("POST", agentproxy.Route+"/chat/completions", `{"model":"m","messages":[{"role":"user","content":"which editor do I like"}]}`), http.StatusOK)
		return strings.Contains(seen, "note for ")
	}
	if !told() {
		t.Fatal("no memories to leave out")
	}
	run := openRun(t, f)
	if told() || !run().Open(time.Now()) {
		t.Errorf("told a memory in the open; run %+v", run())
	}
	f.agent("GET", "/api/memories", "")
	if !told() {
		t.Error("not told a memory in private")
	}
}
