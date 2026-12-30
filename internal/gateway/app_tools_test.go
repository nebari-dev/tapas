//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
)

// toolsOf is the app's tools path and whether the platform lets it offer
// tools, from a workspace answer.
func toolsOf(t *testing.T, w *httptest.ResponseRecorder) (path string, available bool) {
	t.Helper()
	var v struct {
		ToolsPath      string `json:"toolsPath"`
		ToolsAvailable bool   `json:"toolsAvailable"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", w.Body, err)
	}
	return v.ToolsPath, v.ToolsAvailable
}

// The owner turns an app's tools on at a path of its own, in the browser,
// and off again; the app's answer says so.
func TestOwnerTurnsAppToolsOnAndOff(t *testing.T) {
	f := newAgentFixtureWith(t, true, apitest.Options{Mcp: true, Connectors: true, AppTools: true})
	if path, available := toolsOf(t, f.Do("GET", "/api/workspaces/plain", "", f.alice)); path != "" || !available {
		t.Fatalf("before: path %q, available %v", path, available)
	}
	w := f.Do("PUT", "/api/workspaces/plain/tools", `{"path":"/mcp"}`, f.alice)
	wantCode(t, "turn on", w, http.StatusOK)
	if path, _ := toolsOf(t, w); path != "/mcp" {
		t.Fatalf("after turning on: %s", w.Body)
	}
	w = f.Do("PUT", "/api/workspaces/plain/tools", `{"path":""}`, f.alice)
	wantCode(t, "turn off", w, http.StatusOK)
	if path, _ := toolsOf(t, w); path != "" {
		t.Fatalf("after turning off: %s", w.Body)
	}
}

// With the platform switch off (the default), no app offers tools: turning
// them on is refused, naming the field, and the app says it is not
// available.
func TestAppToolsAreOffUnlessThePlatformTurnsThemOn(t *testing.T) {
	f := newAgentFixtureWith(t, true, apitest.Options{Mcp: true, Connectors: true})
	if _, available := toolsOf(t, f.Do("GET", "/api/workspaces/plain", "", f.alice)); available {
		t.Fatal("available with the platform switch off")
	}
	w := f.Do("PUT", "/api/workspaces/plain/tools", `{"path":"/mcp"}`, f.alice)
	wantCode(t, "turn on", w, http.StatusUnprocessableEntity)
	if !strings.Contains(w.Body.String(), "path") {
		t.Fatalf("the refusal names no field: %s", w.Body)
	}
	if path, _ := toolsOf(t, f.Do("GET", "/api/workspaces/plain", "", f.alice)); path != "" {
		t.Fatalf("turned on: %q", path)
	}
}

// Only the owner, in the browser or with a personal token, turns an app's
// tools on or moves them: never the app's own token, a coding agent its
// owner trusts, or an admin on someone else's app. Whoever may manage the
// app may turn them off.
func TestOnlyTheOwnerTurnsAppToolsOn(t *testing.T) {
	f := newTrustFixture(t, apitest.Options{Mcp: true, Connectors: true, AppTools: true})
	on := `{"path":"/mcp"}`
	wantCode(t, "the app's own token", f.Bearer("PUT", "/api/workspaces/plain/tools", on, readWriteAppToken(t, f.Fixture, "plain"), nil), http.StatusForbidden)
	f.trust(f.alice, 8)
	wantCode(t, "a trusted coding agent", f.agent("PUT", "/api/workspaces/plain/tools", on), http.StatusForbidden)
	wantCode(t, "admin alice on bob's", f.Do("PUT", "/api/workspaces/bobs/tools?owner=bob-0000", on, f.alice), http.StatusForbidden)
	personal := f.NewToken(f.alice, `{"name":"laptop","scope":"read-write"}`).Token
	wantCode(t, "alice's personal token", f.Bearer("PUT", "/api/workspaces/plain/tools", on, personal, nil), http.StatusOK)

	bobs := f.GetWorkspace("bob-0000", "bobs")
	if _, err := f.Db.Apps().UpdateSpec(context.Background(), model.Actor{Person: "bob-0000"}, bobs.ID, bobs.Version, func(a *model.App) error {
		a.ToolsPath = "/mcp"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := f.Do("PUT", "/api/workspaces/bobs/tools?owner=bob-0000", `{"path":""}`, f.alice)
	wantCode(t, "admin alice turns bob's off", w, http.StatusOK)
	if path, _ := toolsOf(t, w); path != "" {
		t.Fatalf("bob's app: %s", w.Body)
	}
}

// readWriteAppToken is the read-write API token of alice's app name, whose
// template is made to give its apps one.
func readWriteAppToken(t *testing.T, f *apitest.Fixture, name string) string {
	t.Helper()
	ctx := context.Background()
	app := f.GetWorkspace(apitest.LocalAlice(), name)
	tpl, err := f.Db.Templates().Get(ctx, app.Template)
	if err != nil {
		t.Fatal(err)
	}
	tpl.Spec.APIToken = true
	if _, err := f.Db.Templates().Put(ctx, model.Actor{System: model.SystemController}, tpl, tpl.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Db.Apps().UpdateSpec(ctx, model.Actor{Person: app.Owner}, app.ID, app.Version, func(a *model.App) error {
		a.APIAccess = model.APIAccessReadWrite
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return f.AppToken(f.GetWorkspace(apitest.LocalAlice(), name), token.ScopeReadWrite)
}

// The path is a path of the app's own address and nothing else: no other
// host, no way out of the app's prefix, no query or fragment.
func TestAppToolsPathStaysInsideTheApp(t *testing.T) {
	f := newAgentFixtureWith(t, true, apitest.Options{Mcp: true, Connectors: true, AppTools: true})
	for _, bad := range []string{
		"mcp", "//evil.example/mcp", "/../mcp", "/a/../../b", "/a/./b", "/mcp?x=1", "/mcp#x", "http://evil.example/mcp",
		`/a\b`, "/a b", "/a%2f..%2fb", "/\u00e9", "/a\x00", "/" + strings.Repeat("a", 300),
	} {
		body, _ := json.Marshal(map[string]string{"path": bad})
		w := f.Do("PUT", "/api/workspaces/plain/tools", string(body), f.alice)
		wantCode(t, "path "+bad, w, http.StatusUnprocessableEntity)
	}
	if path, _ := toolsOf(t, f.Do("GET", "/api/workspaces/plain", "", f.alice)); path != "" {
		t.Fatalf("stored %q", path)
	}
}

// A coding agent proposes offering an app's tools; nothing changes until
// the owner approves the plan in the browser.
func TestAgentProposesAppToolsTheOwnerApproves(t *testing.T) {
	f := newAgentFixtureWith(t, true, apitest.Options{Mcp: true, Connectors: true, AppTools: true})
	w := f.agent("POST", "/api/plans", `{"source":"mcp:agent","proposal":{"action":"app-tools","target":"plain","params":{"path":"/mcp"}}}`)
	wantCode(t, "propose", w, http.StatusCreated)
	p := apitest.Decode[apitest.PlanJSON](t, w)
	if !strings.Contains(p.Planned.Summary, "Plain") {
		t.Errorf("summary %q names no app", p.Planned.Summary)
	}
	if path, _ := toolsOf(t, f.Do("GET", "/api/workspaces/plain", "", f.alice)); path != "" {
		t.Fatal("proposing turned the tools on")
	}
	wantCode(t, "the agent approves", f.agent("POST", "/api/plans/"+p.ID+"/approve", ""), http.StatusForbidden)
	wantCode(t, "alice approves", f.Do("POST", "/api/plans/"+p.ID+"/approve", "", f.alice), http.StatusOK)
	if path, _ := toolsOf(t, f.Do("GET", "/api/workspaces/plain", "", f.alice)); path != "/mcp" {
		t.Fatalf("after approval: %q", path)
	}
}
