package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/envvars"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// appModelSetup is what an app with model access needs: the platform
// switch, a template that allows it, and the owner's switch on the app.
type appModelSetup struct {
	platformOff, templateOff, appOff bool
	// access is the app's API access; empty is the template's default
	// (ReadWrite, as the template sets apiToken).
	access string
	// plainMember makes alice a plain member, not a platform admin.
	plainMember bool
	// mcp serves /mcp, which the local build leaves out.
	mcp bool
}

type appModelFixture struct {
	*apitest.Fixture
	token string
	app   *model.App
	alice *http.Cookie
	calls *atomic.Int32
	spy   *searchSpy
}

// newAppModelFixture serves alice's regular app "approvals", shared with
// bob, from template "forms", and the token the app holds.
func newAppModelFixture(t *testing.T, s appModelSetup) appModelFixture {
	t.Helper()
	calls := &atomic.Int32{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only the proxy's calls count: a port scanner on the test host
		// may knock too.
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer sk-admin" {
			t.Errorf("the provider got %q, want the admin's key", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"approved"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	t.Cleanup(up.Close)
	spy := &searchSpy{}
	p := &agentproxy.Proxy{Upstream: apitest.FixedUpstream(agentproxy.Upstream{BaseURL: up.URL, APIKey: "sk-admin", Model: "m", More: []string{"m2"}}),
		MaxRequestBytes: 1 << 20}
	forms := gatewaytest.Template("forms", "streamlit")
	forms.Spec.APIToken, forms.Spec.ModelAccess = true, !s.templateOff
	app := gatewaytest.Workspace("approvals", apitest.LocalAlice(), "Approvals")
	app.Template, app.ModelAccess, app.APIAccess = "forms", !s.appOff, s.access
	app.Sharing = model.Sharing{Access: model.AccessRestricted, Users: []string{"bob"}}
	bobs := gatewaytest.Workspace("bobs-form", "bob-0000", "Bob's form")
	bobs.Template = "forms"
	o := apitest.Options{AgentModel: p, Memory: spy, AppModels: !s.platformOff, Mcp: s.mcp}
	if s.plainMember {
		o.Roles = &config.Roles{}
	}
	f := apitest.New(t, o, forms, app, bobs)
	alice := f.LoginAlice()
	scope := token.ScopeFor(s.access)
	switch s.access {
	case "":
		scope = token.ScopeReadWrite
	case model.APIAccessNone:
		scope = token.ScopeModel
	}
	stored := f.GetWorkspace(apitest.LocalAlice(), "approvals")
	text, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, token.Token{
		Name: "approvals", Owner: apitest.LocalAlice(), Scope: scope,
		App: &token.App{Namespace: stored.Namespace, Name: stored.ObjectName(), Short: "approvals"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return appModelFixture{Fixture: f, token: text, app: stored, alice: alice, calls: calls, spy: spy}
}

func (f appModelFixture) call(method, path, body string) *httptest.ResponseRecorder {
	f.T.Helper()
	return f.Bearer(method, path, body, f.token, nil)
}

const appModelChat = `{"model":"m","messages":[{"role":"user","content":"summarise this request"}]}`

// A regular app, shared with others, whose template allows model access and
// whose owner turned it on, calls the model with its own token: the same
// model list as coding agents, the admin's key never in its hands, and none
// of its owner's memories.
func TestAppWithModelAccessCallsTheModel(t *testing.T) {
	f := newAppModelFixture(t, appModelSetup{})
	w := f.call("GET", agentproxy.Route+"/models", "")
	wantCode(t, "list the models", w, http.StatusOK)
	if !strings.Contains(w.Body.String(), `"m"`) || !strings.Contains(w.Body.String(), `"m2"`) {
		t.Fatalf("models: %s", w.Body)
	}
	w = f.call("POST", agentproxy.Route+"/chat/completions", appModelChat)
	wantCode(t, "call the model", w, http.StatusOK)
	if !strings.Contains(w.Body.String(), "approved") || strings.Contains(w.Body.String(), "sk-admin") {
		t.Fatalf("answer: %s", w.Body)
	}
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("the provider was called %d times, want once", n)
	}
	if got := f.spy.searched(); len(got) != 0 {
		t.Fatalf("the owner's memories were searched for an app's call: %v", got)
	}
}

// Turning the app's switch off stops the token it already holds at once,
// without a restart.
func TestTurningModelAccessOffStopsTheAppAtOnce(t *testing.T) {
	f := newAppModelFixture(t, appModelSetup{})
	wantCode(t, "before", f.call("POST", agentproxy.Route+"/chat/completions", appModelChat), http.StatusOK)
	if _, err := f.Db.Apps().UpdateSpec(context.Background(), model.Actor{Person: apitest.LocalAlice()}, f.app.ID, f.app.Version, func(a *model.App) error {
		a.ModelAccess = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "after", f.call("POST", agentproxy.Route+"/chat/completions", appModelChat), http.StatusForbidden)
}

// An app calls the model whatever its API access: with none, with a token
// for the model alone, and with Read, whose token can change nothing else.
func TestAppModelAccessNeedsNoAPIAccess(t *testing.T) {
	for _, access := range []string{model.APIAccessNone, model.APIAccessRead} {
		t.Run(access, func(t *testing.T) {
			f := newAppModelFixture(t, appModelSetup{access: access})
			wantCode(t, "list the models", f.call("GET", agentproxy.Route+"/models", ""), http.StatusOK)
			wantCode(t, "call the model", f.call("POST", agentproxy.Route+"/chat/completions", appModelChat), http.StatusOK)
			wantCode(t, "change the app", f.call("POST", "/api/workspaces/approvals/stop", ""), http.StatusForbidden)
		})
	}
}

// A token for the model alone is refused on every other route of the API,
// one added later included, and on the code route
// (TestAModelTokenIsRefusedOnMCP for the MCP endpoint).
func TestAModelTokenIsRefusedOnEveryOtherRoute(t *testing.T) {
	f := newAppModelFixture(t, appModelSetup{access: model.APIAccessNone})
	wantCode(t, "the model", f.call("GET", agentproxy.Route+"/models", ""), http.StatusOK)
	refused, open := 0, 0
	fill := strings.NewReplacer("{name}", "approvals", "{owner}", "alice", "{", "", "}", "")
	try := func(method, path string) {
		if w := f.Bearer(method, path, "{}", "", nil); w.Code != http.StatusUnauthorized {
			open++ // anyone may call it: signing in, its options
			return
		}
		if w := f.call(method, path, "{}"); w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		refused++
	}
	for path, item := range f.Srv.API.OpenAPI().Paths {
		for method, op := range map[string]bool{
			"GET": item.Get != nil, "POST": item.Post != nil, "PUT": item.Put != nil, "PATCH": item.Patch != nil, "DELETE": item.Delete != nil,
		} {
			if op {
				try(method, fill.Replace(path))
			}
		}
	}
	if refused < 100 || open > 10 {
		t.Errorf("%d refused and %d open to anyone", refused, open)
	}
	for _, at := range []string{"GET /api/open/approvals/", "POST /api/open/approvals/", "GET /api/ai/openai/v1x", "GET /api/no-such-route",
		"GET /api/code/alice/approvals.git/info/refs?service=git-upload-pack"} {
		method, path, _ := strings.Cut(at, " ")
		before := refused
		if try(method, path); refused != before+1 {
			t.Errorf("%s is open to anyone", at)
		}
	}
	if w := f.call("GET", "/api/me", ""); !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgTokenModelOnly)) {
		t.Errorf("the refusal says %s", w.Body)
	}
}

// One app may make a burst of model calls and then one every while, whoever
// uses it, so a visitor or a loop cannot empty its owner's budget. It is
// told when to try again. Another app has a limit of its own.
func TestAnAppsModelCallsAreLimited(t *testing.T) {
	f := newAppModelFixture(t, appModelSetup{access: model.APIAccessNone})
	const burst = 30
	for i := range burst {
		wantCode(t, fmt.Sprintf("call %d", i), f.call("POST", agentproxy.Route+"/chat/completions", appModelChat), http.StatusOK)
	}
	w := f.call("POST", agentproxy.Route+"/chat/completions", appModelChat)
	wantCode(t, "one more", w, http.StatusTooManyRequests)
	if !strings.Contains(w.Body.String(), "This app is calling the model too often. Try again in") || w.Header().Get("Retry-After") == "" {
		t.Fatalf("refused with %v %s", w.Header(), w.Body)
	}
	if n := f.calls.Load(); n != burst {
		t.Fatalf("the provider was called %d times, want %d", n, burst)
	}
	wantCode(t, "the list of models", f.call("GET", agentproxy.Route+"/models", ""), http.StatusOK)

	other := gatewaytest.Workspace("other", apitest.LocalAlice(), "Other")
	other.Template, other.ModelAccess = "forms", true
	made, err := f.Db.Apps().Create(t.Context(), model.Actor{Person: apitest.LocalAlice()}, other)
	if err != nil {
		t.Fatal(err)
	}
	text, _, err := f.Tokens.Create(t.Context(), model.Actor{System: model.SystemController}, token.Token{
		Name: "other", Owner: apitest.LocalAlice(), Scope: token.ScopeReadWrite, App: &token.App{Namespace: made.Namespace, Name: made.ObjectName(), Short: "other"}})
	if err != nil {
		t.Fatal(err)
	}
	wantCode(t, "another app", f.Bearer("POST", agentproxy.Route+"/chat/completions", appModelChat, text, nil), http.StatusOK)
}

// Each switch is needed: the platform's, the template's and the owner's.
func TestAppModelAccessNeedsEverySwitch(t *testing.T) {
	for name, s := range map[string]appModelSetup{
		"the platform switch off":              {platformOff: true},
		"a template without it":                {templateOff: true},
		"the owner's switch off":               {appOff: true},
		"the owner's switch off, a read token": {appOff: true, access: model.APIAccessRead},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAppModelFixture(t, s)
			wantCode(t, name, f.call("POST", agentproxy.Route+"/chat/completions", appModelChat), http.StatusForbidden)
			if n := f.calls.Load(); n != 0 {
				t.Fatalf("the provider was called %d times", n)
			}
		})
	}
}

// An owner who may no longer use the template loses the app's model access
// with it.
func TestLosingTheTemplateStopsTheAppsModelAccess(t *testing.T) {
	// alice is a plain member here: a platform admin may use every template.
	f := newAppModelFixture(t, appModelSetup{plainMember: true})
	wantCode(t, "before", f.call("POST", agentproxy.Route+"/chat/completions", appModelChat), http.StatusOK)
	forms, err := f.Db.Templates().Get(context.Background(), "forms")
	if err != nil {
		t.Fatal(err)
	}
	forms.Spec.AllowedUsers = []string{"someone-else"}
	if _, err := f.Db.Templates().Put(context.Background(), model.Actor{System: model.SystemController}, forms, forms.Version); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "after", f.call("POST", agentproxy.Route+"/chat/completions", appModelChat), http.StatusForbidden)
}

// modelAccessOf is the app's modelAccess and modelAccessAvailable in a
// workspace answer.
func modelAccessOf(t *testing.T, w *httptest.ResponseRecorder) (on, available bool) {
	t.Helper()
	var v struct {
		ModelAccess          *bool `json:"modelAccess"`
		ModelAccessAvailable *bool `json:"modelAccessAvailable"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.ModelAccess == nil || v.ModelAccessAvailable == nil {
		t.Fatalf("workspace %s: %v", w.Body, err)
	}
	return *v.ModelAccess, *v.ModelAccessAvailable
}

// The owner turns model access on and off in the browser; the app's token
// follows at once.
func TestOwnerTurnsModelAccessOnAndOff(t *testing.T) {
	f := newAppModelFixture(t, appModelSetup{appOff: true, access: model.APIAccessNone})
	w := f.Do("GET", "/api/workspaces/approvals", "", f.alice)
	if on, available := modelAccessOf(t, w); on || !available {
		t.Fatalf("before: modelAccess %v, available %v", on, available)
	}
	w = f.Do("PUT", "/api/workspaces/approvals/model-access", `{"modelAccess":true}`, f.alice)
	wantCode(t, "turn it on", w, http.StatusOK)
	if on, _ := modelAccessOf(t, w); !on {
		t.Fatalf("after turning on: %s", w.Body)
	}
	wantCode(t, "the app's call", f.call("POST", agentproxy.Route+"/chat/completions", appModelChat), http.StatusOK)
	wantCode(t, "turn it off", f.Do("PUT", "/api/workspaces/approvals/model-access", `{"modelAccess":false}`, f.alice), http.StatusOK)
	wantCode(t, "the app's call after", f.call("POST", agentproxy.Route+"/chat/completions", appModelChat), http.StatusUnauthorized)
}

// Turning model access on is refused, naming the field, where it could not
// work: the platform or the template does not allow it.
func TestTurningModelAccessOnIsRefusedWhereItCannotWork(t *testing.T) {
	for name, s := range map[string]appModelSetup{
		"the platform switch off": {appOff: true, platformOff: true},
		"a template without it":   {appOff: true, templateOff: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAppModelFixture(t, s)
			w := f.Do("PUT", "/api/workspaces/approvals/model-access", `{"modelAccess":true}`, f.alice)
			wantCode(t, name, w, http.StatusUnprocessableEntity)
			if !strings.Contains(w.Body.String(), "modelAccess") {
				t.Fatalf("the refusal names no field: %s", w.Body)
			}
			if on, _ := modelAccessOf(t, f.Do("GET", "/api/workspaces/approvals", "", f.alice)); on {
				t.Fatal("model access was turned on")
			}
		})
	}
}

// Only the owner turns model access on, and never with the app's own token:
// the calls spend as them. Someone else who may manage the app (an admin)
// may turn it off.
func TestOnlyTheOwnerTurnsModelAccessOn(t *testing.T) {
	f := newAppModelFixture(t, appModelSetup{appOff: true})
	wantCode(t, "the app's own token", f.call("PUT", "/api/workspaces/approvals/model-access", `{"modelAccess":true}`), http.StatusForbidden)
	wantCode(t, "admin alice turns on bob's", f.Do("PUT", "/api/workspaces/bobs-form/model-access?owner=bob-0000", `{"modelAccess":true}`, f.alice), http.StatusForbidden)
	_, err := f.Db.Apps().UpdateSpec(context.Background(), model.Actor{Person: "bob-0000"}, f.GetWorkspace("bob-0000", "bobs-form").ID, f.GetWorkspace("bob-0000", "bobs-form").Version, func(a *model.App) error {
		a.ModelAccess = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	w := f.Do("PUT", "/api/workspaces/bobs-form/model-access?owner=bob-0000", `{"modelAccess":false}`, f.alice)
	wantCode(t, "admin alice turns bob's off", w, http.StatusOK)
	if on, _ := modelAccessOf(t, w); on {
		t.Fatalf("bob's app: %s", w.Body)
	}
}

// Not even a coding agent its owner trusts turns model access on: a
// prompt-injected agent could otherwise let everyone an app is shared with
// spend as the owner.
func TestTrustedAgentCannotTurnModelAccessOn(t *testing.T) {
	f := newTrustFixture(t, apitest.Options{AppModels: true})
	f.trust(f.alice, 8)
	wantCode(t, "trusted agent", f.agent("PUT", "/api/workspaces/plain/model-access", `{"modelAccess":true}`), http.StatusForbidden)
}

// Nor does a trusted agent share an app whose model access is on with more
// people: everyone it reaches could make it spend as the owner. The owner,
// in person, still may.
func TestTrustedAgentCannotWidenSharingOfAnAppWithModelAccess(t *testing.T) {
	f := newTrustFixture(t, apitest.Options{AppModels: true, AllowOneHost: true})
	ctx := context.Background()
	streamlit, err := f.Db.Templates().Get(ctx, "streamlit")
	if err != nil {
		t.Fatal(err)
	}
	streamlit.Spec.MaxSharing = model.AccessRestricted
	if _, err := f.Db.Templates().Put(ctx, model.Actor{System: model.SystemController}, streamlit, streamlit.Version); err != nil {
		t.Fatal(err)
	}
	plain := f.GetWorkspace(apitest.LocalAlice(), "plain")
	if _, err := f.Db.Apps().UpdateSpec(ctx, model.Actor{Person: apitest.LocalAlice()}, plain.ID, plain.Version, func(a *model.App) error {
		a.ModelAccess = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.trust(f.alice, 8)
	wider := `{"access":"Restricted","users":[],"groups":["team"]}`
	wantCode(t, "trusted agent widens", f.agent("PUT", "/api/workspaces/plain/sharing", wider), http.StatusForbidden)
	if app := f.GetWorkspace(apitest.LocalAlice(), "plain"); app.Sharing.Access != model.AccessPrivate {
		t.Fatalf("sharing after the refusal: %+v", app.Sharing)
	}
	wantCode(t, "alice widens", f.Do("PUT", "/api/workspaces/plain/sharing", wider, f.alice), http.StatusOK)
	wantCode(t, "trusted agent narrows", f.agent("PUT", "/api/workspaces/plain/sharing", `{"access":"Private","users":[],"groups":[]}`), http.StatusOK)
}

// A public app, which anyone with the link may open signed in or not, never
// calls the model: it would hand the platform's model to the whole internet.
// Sharing an app publicly after its switch was turned on stops it too.
func TestPublicAppsHaveNoModelAccess(t *testing.T) {
	f := newAppModelFixture(t, appModelSetup{})
	wantCode(t, "shared with bob", f.call("POST", agentproxy.Route+"/chat/completions", appModelChat), http.StatusOK)
	if _, err := f.Db.Apps().UpdateSpec(context.Background(), model.Actor{Person: apitest.LocalAlice()}, f.app.ID, f.app.Version, func(a *model.App) error {
		a.Sharing = model.Sharing{Access: model.AccessPublic}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "public", f.call("POST", agentproxy.Route+"/chat/completions", appModelChat), http.StatusForbidden)
	w := f.Do("GET", "/api/workspaces/approvals", "", f.alice)
	if on, available := modelAccessOf(t, w); !on || available {
		t.Fatalf("public app: modelAccess %v, available %v; want on but not available", on, available)
	}
	wantCode(t, "turn off while public", f.Do("PUT", "/api/workspaces/approvals/model-access", `{"modelAccess":false}`, f.alice), http.StatusOK)
	w = f.Do("PUT", "/api/workspaces/approvals/model-access", `{"modelAccess":true}`, f.alice)
	wantCode(t, "turn on while public", w, http.StatusUnprocessableEntity)
}

// Whether an app may call the model is asked only when a request needs to
// know, once per request: a failing read refuses the app's model calls (fail
// closed) and leaves its other API calls alone.
func TestAppModelCheckIsAskedOnlyForTheModel(t *testing.T) {
	f := newAppModelFixture(t, appModelSetup{})
	asked := 0
	a := &authn.Authenticator{
		People: f.People, Sessions: f.Store, Tokens: f.Tokens, Revalidator: f.Revalidator,
		Apps: apps.AppTokenWanted(f.Db), GroupsMaxAge: 7 * 24 * time.Hour,
		AppModels: func(context.Context, token.App) (bool, error) {
			asked++
			return false, errors.New("the store is down")
		},
	}
	serve := func(fn func(ctx context.Context)) int {
		r := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
		r.Header.Set("Authorization", "Bearer "+f.token)
		w := httptest.NewRecorder()
		a.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fn(r.Context()) })).ServeHTTP(w, r)
		return w.Code
	}
	if code := serve(func(context.Context) {}); code != http.StatusOK || asked != 0 {
		t.Fatalf("a call that is not the model's: %d, asked %d times; want 200 and never asked", code, asked)
	}
	serve(func(ctx context.Context) {
		if authn.ViaAppModelToken(ctx) || authn.ViaAppModelToken(ctx) {
			t.Error("a failed check let the app call the model")
		}
	})
	if asked != 1 {
		t.Fatalf("asked %d times for one request, want once", asked)
	}
}

// modelAccessRefusalOf is the app's modelAccessRefusal in a workspace answer.
func modelAccessRefusalOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var v struct {
		ModelAccessRefusal string `json:"modelAccessRefusal"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("workspace %s: %v", w.Body, err)
	}
	return v.ModelAccessRefusal
}

// The app page says which condition keeps model access from being turned on,
// worded with who can change it, the admin's conditions first; turning it on
// is refused with the same words.
func TestTheAppSaysWhyModelAccessCannotBeTurnedOn(t *testing.T) {
	for name, tc := range map[string]struct {
		s      appModelSetup
		change func(*model.App)
		want   reasons.MessageCode
	}{
		"the platform switch off": {s: appModelSetup{appOff: true, platformOff: true}, want: reasons.MsgModelAccessPlatformOff},
		"the platform switch off before the template": {s: appModelSetup{platformOff: true, templateOff: true},
			want: reasons.MsgModelAccessPlatformOff},
		"a template without it": {s: appModelSetup{templateOff: true}, want: reasons.MsgModelAccessTemplate},
		"its code is kept for editors": {s: appModelSetup{appOff: true}, want: reasons.MsgModelAccessOthersCode,
			change: func(a *model.App) { a.Source = &model.Source{Managed: true} }},
		"a public app": {s: appModelSetup{appOff: true, access: model.APIAccessRead}, want: reasons.MsgModelAccessPublic,
			change: func(a *model.App) { a.Sharing = model.Sharing{Access: model.AccessPublic} }},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAppModelFixture(t, tc.s)
			if tc.change != nil {
				if _, err := f.Db.Apps().UpdateSpec(context.Background(), model.Actor{Person: apitest.LocalAlice()}, f.app.ID, f.app.Version, func(a *model.App) error {
					tc.change(a)
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			want := reasons.Msg(tc.want)
			if got := modelAccessRefusalOf(t, f.Do("GET", "/api/workspaces/approvals", "", f.alice)); got != want {
				t.Fatalf("refusal %q, want %q", got, want)
			}
			if tc.s.appOff {
				w := f.Do("PUT", "/api/workspaces/approvals/model-access", `{"modelAccess":true}`, f.alice)
				wantCode(t, "turn it on", w, http.StatusUnprocessableEntity)
				if !strings.Contains(w.Body.String(), want) {
					t.Fatalf("turning it on was refused with %s, want %q", w.Body, want)
				}
			}
		})
	}
}

// Nothing is said where nothing is missing, nor where the app's template does
// not offer model access and it is off; to anyone but the owner it says that
// only the owner turns it on.
func TestTheAppSaysNothingWhereModelAccessIsNotOffered(t *testing.T) {
	f := newAppModelFixture(t, appModelSetup{appOff: true})
	if got := modelAccessRefusalOf(t, f.Do("GET", "/api/workspaces/approvals", "", f.alice)); got != "" {
		t.Fatalf("all conditions hold, refusal %q", got)
	}
	if got := modelAccessRefusalOf(t, f.Do("GET", "/api/workspaces/bobs-form?owner=bob-0000", "", f.alice)); got != reasons.Msg(reasons.MsgModelAccessOwnerOnly) {
		t.Fatalf("admin alice on bob's app: refusal %q", got)
	}
	f = newAppModelFixture(t, appModelSetup{appOff: true, templateOff: true})
	if got := modelAccessRefusalOf(t, f.Do("GET", "/api/workspaces/approvals", "", f.alice)); got != "" {
		t.Fatalf("a template without it, switch off: refusal %q", got)
	}
}

// The audit line of a model call names the app that made it beside the
// owner who pays, also when the call is refused for coming too often.
func TestAnAppsModelCallIsLoggedWithTheApp(t *testing.T) {
	f := newAppModelFixture(t, appModelSetup{access: model.APIAccessNone})
	logs, before := &bytes.Buffer{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	lines := func() (out []string) {
		for l := range strings.Lines(logs.String()) {
			if strings.Contains(l, "msg=ai.call ") {
				out = append(out, l)
			}
		}
		return out
	}
	for range 31 {
		f.call("POST", agentproxy.Route+"/chat/completions", appModelChat)
	}
	got := lines()
	if len(got) != 31 {
		t.Fatalf("%d lines for 31 calls", len(got))
	}
	app := "app=" + f.app.Namespace + "/" + f.app.ObjectName()
	for i, outcome := range map[int]string{0: "outcome=ok", 30: "outcome=rate_limit"} {
		for _, want := range []string{"user=" + apitest.LocalAlice(), app, outcome} {
			if !strings.Contains(got[i], want) {
				t.Errorf("call %d: %q lacks %s", i, got[i], want)
			}
		}
	}
}

// An app that may call the model holds a token of its owner's, so a coding
// agent that changes what it runs asks them first.
func TestAnAppWithModelAccessHoldsACredential(t *testing.T) {
	for off, want := range map[bool]bool{true: true, false: false} {
		f := newAppModelFixture(t, appModelSetup{access: model.APIAccessNone, appOff: off})
		if got := envvars.HoldsNone(t.Context(), f.Db, f.app); got != want {
			t.Errorf("model access off %v: holds none %v, want %v", off, got, want)
		}
	}
}

// Sharing an app that only calls the model says that whoever opens it can
// spend as its owner.
func TestSharingAnAppWithModelAccessSaysItSpendsAsItsOwner(t *testing.T) {
	for off, want := range map[bool]string{false: reasons.Msg(reasons.MsgModelAccessActsAsOwner), true: ""} {
		f := newAppModelFixture(t, appModelSetup{access: model.APIAccessNone, appOff: off})
		got := apitest.Decode[struct{ ActsAsOwner string }](t, f.Do("GET", "/api/workspaces/approvals/sharing", "", f.alice)).ActsAsOwner
		if got != want {
			t.Errorf("model access off %v: %q, want %q", off, got, want)
		}
	}
}
