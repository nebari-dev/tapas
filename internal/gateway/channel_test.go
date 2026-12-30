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
	f := channelFixture{agentFixture: newAgentFixtureWith(t, true, apitest.Options{Mcp: true})}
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
	w := f.ask("POST", "/api/workspaces", `{"displayName":"Lunch votes","template":"streamlit","file":"work/app.py","env":[{"name":"LOG_LEVEL","value":"info"}]}`)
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
		w := f.ask("POST", "/api/workspaces", `{"displayName":"App","template":"streamlit","file":"work/app.py",`+extra+`}`)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s", extra, w.Code, w.Body)
		}
	}
	wantCode(t, "an agent of its own", f.ask("POST", "/api/workspaces", `{"displayName":"App","template":"channel"}`), http.StatusUnprocessableEntity)
	// A name one of the person's apps has gives another, and says nothing of theirs.
	w := f.ask("POST", "/api/workspaces", `{"displayName":"Plain","template":"streamlit","file":"work/app.py"}`)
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
