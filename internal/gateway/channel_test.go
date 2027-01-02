//go:build !local

package gateway_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// channelFixture is an agentFixture where alice's agent also works for a
// Slack channel, in the app "work", with that one's token.
type channelFixture struct {
	agentFixture
	channel model.Channel
	work    string
}

func newChannelFixture(t *testing.T) channelFixture {
	t.Helper()
	f := channelFixture{agentFixture: newAgentFixtureWith(t, true, apitest.Options{Mcp: true, AllowOneHost: true, AppModels: true})}
	ctx := context.Background()
	tpl := apitest.AgentTemplate()
	tpl.Name, tpl.Spec.Kind, tpl.Spec.Hidden, tpl.Spec.Category = "channel", model.KindChannel, true, model.CategoryAgents
	tpl.Source = store.SourceBuiltin
	if _, err := f.Db.Templates().Put(ctx, model.Actor{System: model.SystemController}, *tpl, 0); err != nil {
		t.Fatal(err)
	}
	var err error
	if f.channel, err = f.Db.Channels().Ensure(ctx, gatewaytest.Namespace, apitest.LocalAlice(), "T1/C1", time.Now()); err != nil {
		t.Fatal(err)
	}
	app := gatewaytest.Workspace("work", apitest.LocalAlice(), "Work")
	app.Template, app.Channel = "channel", f.channel.ID
	made, err := f.Db.Apps().Create(ctx, model.Actor{Person: apitest.LocalAlice()}, app)
	if err != nil {
		t.Fatal(err)
	}
	f.work, _, err = f.Tokens.Create(ctx, model.Actor{System: model.SystemController}, token.Token{
		Name: "work", Owner: apitest.LocalAlice(), Scope: token.ScopeChannel,
		App: &token.App{Namespace: made.Namespace, Name: made.ObjectName(), Short: "work"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f channelFixture) ask(method, path, body string) *httptest.ResponseRecorder {
	f.T.Helper()
	return f.Bearer(method, path, body, f.work, nil)
}

// Every route of the API is refused to a channel's token but those named for
// it: one added later is refused until it is named.
func TestAChannelsTokenIsRefusedOnEveryOtherRoute(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	named, refused, open := 0, 0, 0
	fill := strings.NewReplacer("{name}", "plain", "{owner}", "alice", "{", "", "}", "")
	for path, item := range f.Srv.API.OpenAPI().Paths {
		for method, op := range map[string]bool{
			"GET": item.Get != nil, "POST": item.Post != nil, "PUT": item.Put != nil, "PATCH": item.Patch != nil, "DELETE": item.Delete != nil,
		} {
			if !op {
				continue
			}
			at := fill.Replace(path)
			if allowed := token.ScopeChannel.Allows(method, at); allowed != isNamed(method, path) {
				t.Errorf("%s %s: allowed is %t", method, path, allowed)
			} else if allowed {
				named++
				continue
			}
			if w := f.Bearer(method, at, "{}", "", nil); w.Code != http.StatusUnauthorized {
				open++ // anyone may call it: signing in, its options
				continue
			}
			w := f.ask(method, at, "{}")
			if w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
				t.Errorf("%s %s: %d %s", method, path, w.Code, w.Body)
			}
			refused++
		}
	}
	if named == 0 || refused < 100 || open > 10 {
		t.Errorf("%d named, %d refused and %d open to anyone", named, refused, open)
	}
	wantCode(t, "a named route", f.ask("GET", "/api/templates", ""), http.StatusOK)
	if w := f.ask("GET", "/api/files", ""); !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgTokenChannelOnly)) {
		t.Errorf("refused with %s", w.Body)
	}
}

func isNamed(method, path string) bool {
	return slices.Contains(token.ChannelRoutes, method+" "+path) || strings.HasPrefix(path, token.ModelRoute+"/")
}

// An app made for a channel is that channel's: its agent finds, changes and
// starts it, and runs it on the channel's volume. Any other app of the person's
// is not there for it: not in the list, not by name, on no route it may use,
// and nothing about it changes. Nor is the app the agent itself runs in.
func TestAChannelsAgentWorksOnlyOnTheAppsItMade(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	w := f.ask("POST", "/api/workspaces", `{"displayName":"Lunch votes","template":"streamlit","file":"projects/work/app.py","env":[{"name":"LOG_LEVEL","value":"info"}]}`)
	wantCode(t, "create", w, http.StatusCreated)
	made, err := f.Db.Apps().GetByOwnerName(t.Context(), apitest.LocalAlice(), "lunch-votes")
	if err != nil || made.Channel != f.channel.ID || made.MadeBy == "" || made.Namespace != f.channel.Namespace {
		t.Fatalf("made %+v, %v", made, err)
	}
	w = f.ask("GET", "/api/workspaces", "")
	if s := w.Body.String(); strings.Count(s, `"template"`) != 1 || !strings.Contains(s, "lunch-votes") {
		t.Errorf("it is shown %s", s)
	}
	before, err := f.Db.Apps().List(t.Context(), apitest.LocalAlice(), true)
	if err != nil {
		t.Fatal(err)
	}
	bodies := map[string]string{
		"env": `{"env":[]}`, "launch": `{"command":"x"}`, "size": `{"size":"small"}`, "idle-stop": `{"idleStopMinutes":60}`,
	}
	asked := 0
	for _, route := range token.ChannelRoutes {
		method, path, _ := strings.Cut(route, " ")
		if !strings.Contains(path, "{name}") {
			continue
		}
		body := bodies[path[strings.LastIndex(path, "/")+1:]]
		for _, name := range []string{"plain", "work", "missing"} {
			at := strings.NewReplacer("{name}", name, "{step}", "Ready").Replace(path)
			for _, at := range []string{at, at + "?owner=" + apitest.LocalAlice()} {
				if w := f.ask(method, at, body); w.Code != http.StatusNotFound {
					t.Errorf("%s %s: %d %s", method, at, w.Code, w.Body)
				}
			}
		}
		asked++
		if strings.HasSuffix(path, "/log") || strings.HasSuffix(path, "/logs") || strings.HasSuffix(path, "/thumbnail") {
			continue // no pod to read from, and pictures are off
		}
		at := strings.Replace(path, "{name}", "lunch-votes", 1)
		if w := f.ask(method, at, body); w.Code >= 300 && w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s %s: %d %s", method, at, w.Code, w.Body)
		}
	}
	if asked < 10 {
		t.Errorf("only %d routes", asked)
	}
	after, err := f.Db.Apps().List(t.Context(), apitest.LocalAlice(), true)
	if err != nil {
		t.Fatal(err)
	}
	for i, a := range after {
		if a.Name != "lunch-votes" && a.Version != before[i].Version {
			t.Errorf("%s changed", a.Name)
		}
	}
	if c, err := f.Db.Channels().Get(t.Context(), f.channel.ID); err != nil || c.Closed() {
		t.Errorf("its own changes closed the channel: %+v, %v", c, err)
	}
}

// What would bring something of the person's into an app made for a channel
// is refused: a secret, a repository, an environment, folders, a token.
func TestAnAppMadeForAChannelTakesNothingOfThePersons(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	for _, extra := range []string{
		`"env":[{"name":"A","secret":"API_KEY"}]`, `"source":{"url":"https://github.com/alice/app"}`, `"environment":{"id":"1"}`,
		`"folders":[{"path":"notes","mode":"read"}]`, `"team":"research"`, `"apiAccess":"ReadWrite"`,
	} {
		w := f.ask("POST", "/api/workspaces", `{"displayName":"App","template":"streamlit","file":"projects/work/app.py",`+extra+`}`)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s", extra, w.Code, w.Body)
		}
	}
	wantCode(t, "an agent of its own", f.ask("POST", "/api/workspaces", `{"displayName":"App","template":"channel"}`), http.StatusUnprocessableEntity)
	// A name one of the person's apps has gives another, and says nothing of theirs.
	w := f.ask("POST", "/api/workspaces", `{"displayName":"Plain","template":"streamlit","file":"projects/work/app.py"}`)
	wantCode(t, "a name in use", w, http.StatusCreated)
	if strings.Contains(w.Body.String(), `"name":"plain"`) {
		t.Errorf("made %s", w.Body)
	}
}

// It is nobody on the other doors that take a token: connectors and Tapas's
// tools over MCP, and the person's open apps.
func TestAChannelsTokenOpensNoOtherDoor(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	for _, tc := range [][2]string{{"POST", "/mcp"}, {"GET", "/api/open/plain/"}} {
		if w := f.ask(tc[0], tc[1], ""); w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: %d %s", tc[0], tc[1], w.Code, w.Body)
		}
	}
}

// An app that answers in a channel and that others may open is no agent any
// more, so its token names no channel to keep it to: it is refused on the
// routes a channel's agent has, too, and does not find every app of the
// person's.
func TestAChannelsTokenWithoutAChannelIsRefused(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	app, err := f.Db.Apps().GetByOwnerName(t.Context(), apitest.LocalAlice(), "work")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Db.Apps().UpdateSpec(t.Context(), model.Actor{System: model.SystemController}, app.ID, app.Version, func(a *model.App) error {
		a.Sharing.Access = model.AccessPublic
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/workspaces", "/api/workspaces/plain", "/api/templates"} {
		wantCode(t, path, f.ask("GET", path, ""), http.StatusForbidden)
	}
}

// Once its channel is closed the token is nobody's, the model included.
func TestAClosedChannelsTokenIsNobodys(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	if err := f.Db.Channels().Close(t.Context(), f.channel.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "templates", f.ask("GET", "/api/templates", ""), http.StatusUnauthorized)
}

const (
	copyOne = "1111111111111111111111111111111111111111111111111111111111111111"
	copyTwo = "2222222222222222222222222222222222222222222222222222222222222222"
)

// votes is the app votes that the channel's agent made, which runs from copy.
func (f channelFixture) votes(copy string) {
	f.T.Helper()
	tpl, err := f.Db.Templates().Get(f.T.Context(), "streamlit")
	if err != nil {
		f.T.Fatal(err)
	}
	tpl.Spec.MaxSharing = model.AccessPublic
	if _, err := f.Db.Templates().Put(f.T.Context(), model.Actor{System: model.SystemController}, tpl, tpl.Version); err != nil {
		f.T.Fatal(err)
	}
	wantCode(f.T, "make", f.ask("POST", "/api/workspaces", `{"displayName":"Votes","template":"streamlit","file":"projects/votes/app.py"}`), http.StatusCreated)
	f.runs(copy)
}

// runs has the controller say that votes runs, from copy.
func (f channelFixture) runs(copy string) {
	f.T.Helper()
	a := f.app("votes")
	if err := f.Db.Apps().SetStatus(f.T.Context(), a.ID, a.Version, model.AppStatus{Phase: "Running", Files: model.AppFiles{Copy: copy, Folder: "projects/votes"}}); err != nil {
		f.T.Fatal(err)
	}
}

// look has their owner start votes from a copy, which is then copy.
func (f channelFixture) look(copy string) {
	f.T.Helper()
	wantCode(f.T, "look", f.Do("POST", "/api/workspaces/votes/sharing/look", "", f.alice), http.StatusOK)
	f.runs(copy)
}

func (f channelFixture) app(name string) model.App {
	f.T.Helper()
	a, err := f.Db.Apps().GetByOwnerName(f.T.Context(), apitest.LocalAlice(), name)
	if err != nil {
		f.T.Fatal(err)
	}
	return a
}

type sharingView struct{ Exposes, Runs, Look string }

func (f channelFixture) sharing() sharingView {
	f.T.Helper()
	w := f.Do("GET", "/api/workspaces/votes/sharing", "", f.alice)
	wantCode(f.T, "read the sharing", w, http.StatusOK)
	return apitest.Decode[sharingView](f.T, w)
}

func (f channelFixture) share(access, runs string) *httptest.ResponseRecorder {
	return f.Do("PUT", "/api/workspaces/votes/sharing", `{"access":"`+access+`","users":[],"groups":[],"runs":"`+runs+`"}`, f.alice)
}

// Others get what the owner looked at: a copy of its folder that the app ran
// from when they opened it. While it runs in the folder itself, which goes on
// changing, there is nothing to share yet.
func TestAnAppMadeInAChannelIsSharedAsItsOwnerSawIt(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	f.votes("")
	if v := f.sharing(); v.Look != "Start" || v.Runs != "" {
		t.Errorf("before they look: %+v", v)
	}
	if w := f.share(model.AccessPublic, ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgShareChannelLookFirst)) {
		t.Errorf("not looked at: %d %s", w.Code, w.Body)
	}
	f.look(copyOne)
	seen := f.sharing()
	if a := f.app("votes"); a.FixedFiles != model.NewCopy || !a.Sharing.OwnerOnly() || seen.Look != "Copy" {
		t.Errorf("while they look it starts from %q, shared %+v, the page says %+v", a.FixedFiles, a.Sharing, seen)
	}
	if seen.Runs == "" {
		t.Fatal("the page is not told what the app runs")
	}
	for _, tc := range []struct {
		name, runs string
		change     func()
	}{
		{"a page that says nothing", "", func() {}},
		{"other files", seen.Runs, func() { f.runs(copyTwo) }},
		{"another command", seen.Runs, func() {
			f.runs(copyOne)
			wantCode(t, "idle stop", f.ask("PUT", "/api/workspaces/votes/idle-stop", `{"idleStopMinutes":60}`), http.StatusOK)
			f.runs(copyOne)
		}},
	} {
		tc.change()
		w := f.share(model.AccessPublic, tc.runs)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgShareChannelChanged)) {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body)
		}
	}
	// A change the controller has not made yet, and an app that does not run.
	wantCode(t, "restart", f.ask("POST", "/api/workspaces/votes/restart", ""), http.StatusOK)
	if w := f.share(model.AccessPublic, f.sharing().Runs); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgShareChannelNotRunning)) {
		t.Errorf("while it restarts: %d %s", w.Code, w.Body)
	}
	if a := f.app("votes"); !a.Sharing.OwnerOnly() {
		t.Fatalf("shared as %+v", a.Sharing)
	}

	f.runs(copyTwo)
	w := f.share(model.AccessSignedIn, f.sharing().Runs)
	wantCode(t, "share", w, http.StatusOK)
	if a := f.app("votes"); a.FixedFiles != copyTwo {
		t.Errorf("others get %q", a.FixedFiles)
	}
	// Opened wider it stays the same copy, whatever runs meanwhile.
	f.runs(copyOne)
	wantCode(t, "wider", f.share(model.AccessPublic, ""), http.StatusOK)
	if a := f.app("votes"); a.FixedFiles != copyTwo {
		t.Errorf("others get %q", a.FixedFiles)
	}
	if f.sharing().Look != "" {
		t.Error("the owner is asked to look at what others have already")
	}
	wantCode(t, "private again", f.share(model.AccessPrivate, ""), http.StatusOK)
	if a := f.app("votes"); a.FixedFiles != "" {
		t.Errorf("it stays at %q", a.FixedFiles)
	}
	// The same page can share it again once it runs for the owner alone.
	f.runs("")
	if v := f.sharing(); v.Look != "Start" || v.Runs != "" {
		t.Errorf("once it runs in its folder again: %+v", v)
	}
	f.look(copyOne)
	wantCode(t, "share again", f.share(model.AccessSignedIn, f.sharing().Runs), http.StatusOK)
	if a := f.app("votes"); a.FixedFiles != copyOne {
		t.Errorf("others get %q", a.FixedFiles)
	}
}

// An owner who has seen enough has the app run in its folder again. A stopped
// app is started to be looked at; one that others may open is not touched.
func TestLookingAtAChannelAppStartsAndStops(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	f.votes("")
	wantCode(t, "stop", f.Do("POST", "/api/workspaces/votes/stop", "", f.alice), http.StatusOK)
	f.look(copyOne)
	if a := f.app("votes"); a.Paused || a.FixedFiles != model.NewCopy {
		t.Errorf("paused %v, from %q", a.Paused, a.FixedFiles)
	}
	seen := f.sharing().Runs
	wantCode(t, "stop looking", f.Do("DELETE", "/api/workspaces/votes/sharing/look", "", f.alice), http.StatusOK)
	if a := f.app("votes"); a.FixedFiles != "" {
		t.Errorf("it stays at %q", a.FixedFiles)
	}
	if w := f.share(model.AccessPublic, seen); w.Code != http.StatusConflict {
		t.Errorf("shared after that: %d %s", w.Code, w.Body)
	}
	f.look(copyOne)
	wantCode(t, "share", f.share(model.AccessSignedIn, f.sharing().Runs), http.StatusOK)
	for _, method := range []string{"POST", "DELETE"} {
		wantCode(t, method, f.Do(method, "/api/workspaces/votes/sharing/look", "", f.alice), http.StatusConflict)
	}
	if a := f.app("votes"); a.FixedFiles != copyOne {
		t.Errorf("others get %q", a.FixedFiles)
	}
}

// Only the person in the browser lets others open such an app: an agent they
// trust to act without asking says it looked at what it did not.
func TestNoTokenSharesAChannelApp(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	f.votes("")
	f.look(copyOne)
	runs := f.sharing().Runs
	wantCode(t, "trust", f.Do("PUT", "/api/workspaces/pi/trust", `{"trusted":true,"hours":1}`, f.alice), http.StatusOK)
	personal := f.NewToken(f.alice, `{"name":"mine","scope":"read-write","expiresInDays":7}`).Token
	for name, tok := range map[string]string{"a trusted agent": f.token, "a personal token": personal} {
		w := f.Bearer("PUT", "/api/workspaces/votes/sharing", `{"access":"SignedIn","users":[],"groups":[],"runs":"`+runs+`"}`, tok, nil)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgShareChannelSessionOnly)) {
			t.Errorf("%s shares: %d %s", name, w.Code, w.Body)
		}
		if w := f.Bearer("DELETE", "/api/workspaces/votes/sharing/look", "", tok, nil); w.Code != http.StatusForbidden {
			t.Errorf("%s looks: %d %s", name, w.Code, w.Body)
		}
	}
	if a := f.app("votes"); !a.Sharing.OwnerOnly() || a.FixedFiles != model.NewCopy {
		t.Errorf("shared %+v from %q", a.Sharing, a.FixedFiles)
	}
}

// One shared by an earlier version has no copy, so it does not run, and
// "start it" would be no help: its owner first takes it back.
func TestAChannelAppSharedBeforeTheUpgradeIsTakenBackFirst(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	f.votes(copyOne)
	a := f.app("votes")
	if _, err := f.Db.Apps().UpdateSpec(t.Context(), model.Actor{Person: apitest.LocalAlice()}, a.ID, a.Version, func(a *model.App) error {
		a.Sharing = model.Sharing{Access: model.AccessSignedIn, Users: []string{apitest.LocalAlice()}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if v := f.sharing(); v.Look != "" {
		t.Error("the owner is asked to look at what cannot run")
	}
	put := func(body string) *httptest.ResponseRecorder {
		return f.Do("PUT", "/api/workspaces/votes/sharing", body, f.alice)
	}
	refused := func(name, body string) {
		t.Helper()
		if w := put(body); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "only you can open it") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	refused("wider", `{"access":"Public","users":[],"groups":[]}`)
	// People are taken away one by one, so letting fewer in is always taken.
	wantCode(t, "one person", put(`{"access":"Restricted","users":["`+apitest.LocalAlice()+`"],"groups":[]}`), http.StatusOK)
	refused("wider than one person", `{"access":"SignedIn","users":[],"groups":[]}`)
	wantCode(t, "taken back", f.share(model.AccessPrivate, ""), http.StatusOK)
}

// Nothing the channel's agent may call changes an app others may open. It
// still sees it, and an app only its owner opens stays the agent's to change.
func TestAChannelsAgentChangesNoAppOthersMayOpen(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	f.votes("")
	f.look(copyOne)
	wantCode(t, "share", f.share(model.AccessSignedIn, f.sharing().Runs), http.StatusOK)
	before := f.app("votes")
	refused := 0
	for _, route := range token.ChannelRoutes {
		method, path, _ := strings.Cut(route, " ")
		if method == "GET" || !strings.Contains(path, "{name}") || strings.HasSuffix(path, "/thumbnail") {
			continue // pictures are off here; they take the same way
		}
		body := map[string]string{"env": `{"env":[]}`, "launch": `{"command":""}`, "size": `{"size":"small"}`, "idle-stop": `{"idleStopMinutes":60}`}[path[strings.LastIndex(path, "/")+1:]]
		w := f.ask(method, strings.Replace(path, "{name}", "votes", 1), body)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "share it again") {
			t.Errorf("%s: %d %s", route, w.Code, w.Body)
		}
		refused++
	}
	if refused < 6 {
		t.Errorf("only %d routes", refused)
	}
	if a := f.app("votes"); a.Version != before.Version {
		t.Error("it changed")
	}
	wantCode(t, "read", f.ask("GET", "/api/workspaces/votes", ""), http.StatusOK)
	wantCode(t, "its owner restarts it", f.Do("POST", "/api/workspaces/votes/restart", "", f.alice), http.StatusOK)
	wantCode(t, "private again", f.share(model.AccessPrivate, ""), http.StatusOK)
	wantCode(t, "restart", f.ask("POST", "/api/workspaces/votes/restart", ""), http.StatusOK)
}

// The person is told where the app comes from, who will see it, and which
// folder it reads; their own apps say what they said.
func TestSharingSaysAnAppWasMadeInASlackChannel(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	f.votes(copyOne)
	got := f.sharing().Exposes
	for _, want := range []string{"in a Slack channel", "not in that channel", "~/projects/votes", "from the internet", "gone when it restarts"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q does not say %q", got, want)
		}
	}
	for _, not := range []string{"your home folder", "C1", "T1"} {
		if strings.Contains(got, not) {
			t.Errorf("%q says %q", got, not)
		}
	}
}

// An app with no folder of its own is refused when it is made, not left
// unable to start.
func TestAnAppMadeInAChannelNeedsAFolderOfItsOwn(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	for _, file := range []string{".pi/agent/app.py", "chat-uploads/a/app.py", "app.py", "votes/app.py"} {
		w := f.ask("POST", "/api/workspaces", `{"displayName":"Votes","template":"streamlit","file":"`+file+`"}`)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "folder of its own") {
			t.Errorf("%s: %d %s", file, w.Code, w.Body)
		}
	}
}

// An app made in a channel spends nothing on the model as its owner until
// they turn that on themselves: it is made without, its agent cannot turn it
// on, and a token it had would be refused. Turned on by the owner, the app
// has a token for the model alone, and the channel is closed, so the agent
// there cannot use it.
func TestAChannelsAppCallsTheModelOnlyOnceItsOwnerSaysSo(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	ctx := t.Context()
	tpl, err := f.Db.Templates().Get(ctx, "streamlit")
	if err != nil {
		t.Fatal(err)
	}
	tpl.Spec.ModelAccess = true
	if _, err := f.Db.Templates().Put(ctx, model.Actor{System: model.SystemController}, tpl, tpl.Version); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "create", f.ask("POST", "/api/workspaces", `{"displayName":"Lunch votes","template":"streamlit","file":"projects/work/app.py"}`), http.StatusCreated)
	made, err := f.Db.Apps().GetByOwnerName(ctx, apitest.LocalAlice(), "lunch-votes")
	if err != nil {
		t.Fatal(err)
	}
	if scope := token.ScopeOf(&made, &tpl); made.ModelAccess || scope != "" {
		t.Fatalf("made with model access %v and a token %q", made.ModelAccess, scope)
	}
	wantCode(t, "its agent turns it on", f.ask("PUT", "/api/workspaces/lunch-votes/model-access", `{"modelAccess":true}`), http.StatusForbidden)
	wanted := func() bool {
		t.Helper()
		ok, err := apps.AppTokenWanted(f.Db)(ctx, token.App{Namespace: made.Namespace, Name: made.ObjectName()}, token.ScopeModel)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	notice := func() string {
		t.Helper()
		return apitest.Decode[struct{ ModelAccessNotice string }](t, f.Do("GET", "/api/workspaces/lunch-votes", "", f.alice)).ModelAccessNotice
	}
	if got := notice(); got != reasons.Msg(reasons.MsgModelAccessEndsChannel) {
		t.Errorf("before turning it on the page says %q", got)
	}
	if wanted() {
		t.Fatal("a token for the model is accepted though nobody turned it on")
	}
	if _, err := f.Db.Apps().UpdateSpec(ctx, model.Actor{Person: apitest.LocalAlice()}, made.ID, made.Version, func(a *model.App) error {
		a.ModelAccess = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := notice(); got != "" {
		t.Errorf("with it on the page still says %q", got)
	}
	if !wanted() {
		t.Error("the owner turned it on and its token is refused")
	}
	if c, err := f.Db.Channels().Get(ctx, f.channel.ID); err != nil || !c.Closed() {
		t.Errorf("the channel's agent still works beside an app that spends as its owner: %+v, %v", c, err)
	}
}
