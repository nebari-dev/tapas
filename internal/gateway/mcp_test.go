//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"github.com/nebari-dev/javo/internal/config"
	"io"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/branding"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/jobs/status"
	"github.com/nebari-dev/javo/internal/mcp"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

func TestMCPNeedsABearerToken(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	body := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	r, _ := http.NewRequest("POST", f.url+"/mcp", body)
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(f.alice) // a browser session alone is not enough
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(resp.Header.Get("WWW-Authenticate"), `resource_metadata="/.well-known/oauth-protected-resource"`) {
		t.Fatalf("no token: %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
	meta, err := http.Get(f.url + "/.well-known/oauth-protected-resource")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(meta.Body)
	meta.Body.Close()
	if !strings.Contains(string(b), "workloads:write") || !strings.Contains(string(b), `"resource":"/mcp"`) {
		t.Fatalf("metadata %s", b)
	}
}

// A token for the model alone is nobody on /mcp; the same app's read and
// write token is its owner there.
func TestAModelTokenIsRefusedOnMCP(t *testing.T) {
	for access, refused := range map[string]bool{model.APIAccessNone: true, model.APIAccessReadWrite: false} {
		f := newAppModelFixture(t, appModelSetup{access: access, mcp: true})
		if w := f.call("POST", "/mcp", "{}"); (w.Code == http.StatusUnauthorized) != refused {
			t.Errorf("%s API access: %d %s, want refused %v", access, w.Code, w.Body, refused)
		}
	}
}

func TestMCPRefusesOtherOrigins(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	tok := f.NewToken(f.alice, `{"name":"agent","scope":"read-write"}`).Token
	r, _ := http.NewRequest("POST", f.url+"/mcp", strings.NewReader(`{}`))
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Origin", "https://evil.example")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin: %d", resp.StatusCode)
	}
}

func TestToolsComeFromTheAPIDocument(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	cs := f.connect(t, f.NewToken(f.alice, `{"name":"agent","scope":"read-write"}`).Token)
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]*sdk.Tool{}
	for _, tl := range list.Tools {
		by[tl.Name] = tl
	}
	for _, name := range []string{"list_workspaces", "get_workspace", "get_diagnosis", "get_plan", "stop_workspace", "restart_workspace"} {
		if by[name] == nil {
			t.Errorf("tool %s missing", name)
		}
	}
	doc := f.Srv.API.OpenAPI()
	if by["list_workspaces"].Description != doc.Paths["/api/workspaces"].Get.Summary {
		t.Errorf("description %q is not the operation's summary", by["list_workspaces"].Description)
	}
	for _, name := range []string{"apply_plan", "approve_plan", "list_tokens", "stream_workspace_logs"} {
		if by[name] != nil {
			t.Errorf("tool %s must not exist", name)
		}
	}
}

// A read operation is a tool only when it answers JSON: streams (job run
// logs that follow a running job, step logs, raw files) would be held in
// the gateway's memory for as long as they run.
func TestOnlyOperationsThatAnswerJSONAreTools(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	cs := f.connect(t, f.NewToken(f.alice, `{"name":"agent","scope":"read"}`).Token)
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]bool{}
	for _, tl := range list.Tools {
		tools[tl.Name] = true
	}
	for _, name := range []string{"get_job_run_log", "stream_workspace_step_log", "get_raw_file"} {
		if tools[name] {
			t.Errorf("tool %s streams and must not exist", name)
		}
	}
	for _, item := range f.Srv.API.OpenAPI().Paths {
		op := item.Get
		if op == nil {
			continue
		}
		var json bool
		if r := op.Responses["200"]; r != nil {
			_, json = r.Content["application/json"]
		}
		if name := mcpToolName(op.OperationID); !json && tools[name] {
			t.Errorf("tool %s answers %v, not JSON", name, op.Responses["200"])
		}
	}
}

// mcpToolName is the tool name for an operation id: getJob is get_job.
func mcpToolName(id string) string {
	var b strings.Builder
	for _, r := range id {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('_')
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func TestMutatingToolNeverApplies(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	cs := f.connect(t, f.NewToken(f.alice, `{"name":"agent","scope":"read-write"}`).Token)
	res, text := callTool(t, cs, "stop_workspace", map[string]any{"name": "sales"})
	var plan struct {
		PlanID, State, ApproveURL string
	}
	if err := json.Unmarshal([]byte(text), &plan); err != nil || res.IsError || plan.State != "awaiting_approval" || !strings.HasSuffix(plan.ApproveURL, "/approvals/"+plan.PlanID) {
		t.Fatalf("stop_workspace: %s", text)
	}
	if f.GetWorkspace(apitest.LocalAlice(), "sales").Paused {
		t.Fatal("the agent stopped the app")
	}
	// Every tool, with the plan id wherever it fits, changes nothing.
	list, _ := cs.ListTools(context.Background(), nil)
	for _, tl := range list.Tools {
		_, _ = cs.CallTool(context.Background(), &sdk.CallToolParams{Name: tl.Name, Arguments: map[string]any{"name": "sales", "id": plan.PlanID}})
	}
	if f.GetWorkspace(apitest.LocalAlice(), "sales").Paused {
		t.Fatal("a tool applied the plan")
	}
	// The person approves it in the browser.
	if w := f.Do("POST", "/api/plans/"+plan.PlanID+"/approve", "", f.alice); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if !f.GetWorkspace(apitest.LocalAlice(), "sales").Paused {
		t.Fatal("approving did not stop the app")
	}
	evs, _ := f.Db.Audit().List(context.Background(), 50)
	found := false
	for _, e := range evs {
		found = found || e.Action == "ActionApplied" && strings.Contains(string(e.Detail), `"source":"mcp:claude-code"`)
	}
	if !found {
		t.Fatal("the applied change is not audited with the agent as its source")
	}
}

func TestAnotherPersonsTokenSeesNothingOfAlices(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	aliceCS := f.connect(t, f.NewToken(f.alice, `{"name":"agent","scope":"read-write"}`).Token)
	_, text := callTool(t, aliceCS, "stop_workspace", map[string]any{"name": "sales"})
	var plan struct{ PlanID string }
	_ = json.Unmarshal([]byte(text), &plan)

	bob := f.Session(apitest.PersonID("bob"))
	bobCS := f.connect(t, f.NewToken(bob, `{"name":"agent","scope":"read-write"}`).Token)
	if res, text := callTool(t, bobCS, "get_workspace", map[string]any{"name": "sales"}); !res.IsError || text != reasons.Msg(reasons.MsgAppNotFound) {
		t.Fatalf("bob get_workspace: %s", text)
	}
	if res, text := callTool(t, bobCS, "get_plan", map[string]any{"id": plan.PlanID}); !res.IsError || text != reasons.Msg(reasons.MsgPlanNotFound) {
		t.Fatalf("bob get_plan: %s", text)
	}
}

func TestReadTokenCannotPropose(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	cs := f.connect(t, f.NewToken(f.alice, `{"name":"agent","scope":"read"}`).Token)
	if res, text := callTool(t, cs, "stop_workspace", map[string]any{"name": "sales"}); !res.IsError || text != reasons.Msg(reasons.MsgTokenReadOnly) {
		t.Fatalf("read token: %s", text)
	}
}

// propose_plan takes the proposal POST /api/plans takes and answers with
// the plan as the propose tools do, as structured content too, which the
// chat shows as a card. It applies nothing, and the plan waits with the
// person's other pending plans.
func TestProposePlanStoresAPlanAndAppliesNothing(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	cs := f.connect(t, f.NewToken(f.alice, `{"name":"agent","scope":"read-write"}`).Token)
	res, text := callTool(t, cs, "propose_plan", map[string]any{"action": "stop", "target": "sales"})
	var plan struct {
		PlanID, State, ApproveURL string
	}
	if err := json.Unmarshal([]byte(text), &plan); err != nil || res.IsError || plan.State != "awaiting_approval" || !strings.HasSuffix(plan.ApproveURL, "/approvals/"+plan.PlanID) {
		t.Fatalf("propose_plan: %s", text)
	}
	if s, ok := res.StructuredContent.(map[string]any); !ok || s["planId"] != plan.PlanID || s["state"] != "awaiting_approval" {
		t.Fatalf("structured content %#v", res.StructuredContent)
	}
	if f.GetWorkspace(apitest.LocalAlice(), "sales").Paused {
		t.Fatal("the agent stopped the app")
	}
	if list := apitest.Decode[[]apitest.PlanJSON](t, f.Do("GET", "/api/plans", "", f.alice)); len(list) != 1 || list[0].Planned.Action != "stop" || list[0].Planned.Target != "sales" {
		t.Fatalf("pending plans %+v", list)
	}
}

// propose_plan proposes a new app (create-app), which has no propose tool
// of its own: the person approves it and the app is created as theirs.
func TestProposePlanProposesANewApp(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	cs := f.connect(t, f.NewToken(f.alice, `{"name":"agent","scope":"propose"}`).Token)
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range list.Tools {
		if tl.Name == "create-app_workspace" {
			t.Fatal("create-app has a propose tool of its own")
		}
	}
	res, text := callTool(t, cs, "propose_plan", map[string]any{"action": "create-app", "target": "Sales report", "params": map[string]any{"template": "streamlit", "file": "reports/app.py"}})
	var plan struct{ PlanID, State, Summary string }
	if err := json.Unmarshal([]byte(text), &plan); err != nil || res.IsError || plan.State != "awaiting_approval" || plan.Summary != reasons.Msg(reasons.MsgActionCreateApp, "Sales report", "streamlit") {
		t.Fatalf("propose_plan: %s", text)
	}
	if w := f.Do("POST", "/api/plans/"+plan.PlanID+"/approve", "", f.alice); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if app := f.GetWorkspace(apitest.LocalAlice(), "sales-report"); app.Template != "streamlit" || app.File != "reports/app.py" {
		t.Fatalf("created %+v", app)
	}
}

// propose_plan proposes a new app with its files, as a client that cannot
// write to the home (claude.ai) sends them: nothing is written until the
// person approves, and then the app is created on the files written.
func TestProposePlanProposesANewAppWithItsFiles(t *testing.T) {
	t.Parallel()
	homes := apitest.NewMemHomes(nil)
	site := gatewaytest.Template("static-site", "static")
	site.Spec.FileExtensions = []string{".html"}
	f := apitest.New(t, apitest.Options{Mcp: true, Homes: homes}, site)
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	m := &mcpFixture{Fixture: f, url: s.URL, alice: f.LoginAlice()}
	cs := m.connect(t, f.NewToken(m.alice, `{"name":"agent","scope":"propose"}`).Token)
	const page = "<!doctype html><title>Sales</title><h1>Sales</h1>"
	files, _ := json.Marshal(map[string]string{"index.html": page})
	res, text := callTool(t, cs, "propose_plan", map[string]any{"action": "create-app", "target": "Sales site", "params": map[string]any{
		"template": "static-site", "files": string(files),
	}})
	var plan struct {
		PlanID, State string
		Changes       []struct{ Field, To string }
	}
	if err := json.Unmarshal([]byte(text), &plan); err != nil || res.IsError || plan.State != "awaiting_approval" {
		t.Fatalf("propose_plan: %s", text)
	}
	if !slices.ContainsFunc(plan.Changes, func(c struct{ Field, To string }) bool { return c.Field == "files" && c.To == "index.html (49 bytes)" }) {
		t.Fatalf("changes %+v", plan.Changes)
	}
	if got := homes.Under(apitest.LocalAlice(), "deploys"); len(got) != 0 {
		t.Fatalf("proposing wrote %v", got)
	}
	if w := f.Do("POST", "/api/plans/"+plan.PlanID+"/approve", "", m.alice); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if got, _ := homes.Get(apitest.LocalAlice(), "deploys/sales-site/index.html"); got != page {
		t.Fatalf("written %q", got)
	}
	if app := f.GetWorkspace(apitest.LocalAlice(), "sales-site"); app == nil || app.Template != "static-site" || app.File != "deploys/sales-site/index.html" {
		t.Fatalf("created %+v", app)
	}
}

// A page made mostly of markup fits as it is: propose_plan does not send
// each <, > and & on as six characters, which would take it past the
// route's body limit.
func TestProposePlanSendsMarkupAsItIs(t *testing.T) {
	t.Parallel()
	site := gatewaytest.Template("static-site", "static")
	site.Spec.FileExtensions = []string{".html"}
	f := apitest.New(t, apitest.Options{Mcp: true, Homes: apitest.NewMemHomes(nil)}, site)
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	m := &mcpFixture{Fixture: f, url: s.URL, alice: f.LoginAlice()}
	cs := m.connect(t, f.NewToken(m.alice, `{"name":"agent","scope":"propose"}`).Token)
	page := strings.Repeat("<p></p>", 40_000) // 280 kB, of which 160 kB are < and >
	var files strings.Builder
	enc := json.NewEncoder(&files)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]string{"index.html": page})
	res, text := callTool(t, cs, "propose_plan", map[string]any{"action": "create-app", "target": "Long page", "params": map[string]any{
		"template": "static-site", "files": files.String(),
	}})
	if res.IsError {
		t.Fatalf("propose_plan: %.300s", text)
	}
}

// Over MCP too, a new app's files are bound by the upload limits alone:
// a page larger than any other request may be (the MCP endpoint's own 4 MiB)
// is proposed, one past api.limits.uploadBytes is refused in words that say
// so, and any other tool keeps the endpoint's limit.
func TestProposePlanTakesFilesUpToTheUploadLimits(t *testing.T) {
	t.Parallel()
	site := gatewaytest.Template("static-site", "static")
	site.Spec.FileExtensions = []string{".html"}
	f := apitest.New(t, apitest.Options{Mcp: true, Homes: apitest.NewMemHomes(nil), APILimits: config.APILimitsCfg{UploadBytes: 8 << 20}}, site,
		apitest.RunningSalesOf(apitest.LocalAlice()))
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	m := &mcpFixture{Fixture: f, url: s.URL, alice: f.LoginAlice()}
	cs := m.connect(t, f.NewToken(m.alice, `{"name":"agent","scope":"propose"}`).Token)
	propose := func(target string, n int) (*sdk.CallToolResult, string) {
		files, _ := json.Marshal(map[string]string{"index.html": "<p>" + strings.Repeat("x", n) + "</p>"})
		return callTool(t, cs, "propose_plan", map[string]any{"action": "create-app", "target": target, "params": map[string]any{
			"template": "static-site", "files": string(files),
		}})
	}
	if res, text := propose("Big page", 5<<20); res.IsError {
		t.Fatalf("a 5 MiB page: %.300s", text)
	}
	if res, text := propose("Huge page", 8<<20); !res.IsError || text != reasons.Msg(reasons.MsgUploadTooLarge, "8 MiB") {
		t.Fatalf("a page past the limit: %v %.300s", res.IsError, text)
	}
	_, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "stop_workspace", Arguments: map[string]any{"name": strings.Repeat("x", 5<<20)}})
	if err == nil {
		t.Fatal("a 5 MiB call of another tool was taken")
	}
}

// propose_plan refuses what it does not offer, a connector's call among
// them (the connector's own tool proposes that), and what the plans route
// refuses, in the route's words. No plan is stored.
func TestProposePlanRefusals(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		scope string
		args  map[string]any
		want  string
	}{
		{"a connector's call", "read-write", map[string]any{"action": "connector-call", "target": "fake__post"}, reasons.Msg(reasons.MsgActionNotAllowed)},
		{"an action that does not exist", "read-write", map[string]any{"action": "explode", "target": "sales"}, reasons.Msg(reasons.MsgActionNotAllowed)},
		{"no target", "read-write", map[string]any{"action": "stop"}, "Give what the change acts on as target."},
		{"a read token", "read", map[string]any{"action": "stop", "target": "sales"}, reasons.Msg(reasons.MsgTokenReadOnly)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newMCPFixture(t)
			cs := f.connect(t, f.NewToken(f.alice, `{"name":"agent","scope":"`+tc.scope+`"}`).Token)
			if res, text := callTool(t, cs, "propose_plan", tc.args); !res.IsError || text != tc.want {
				t.Fatalf("propose_plan: %s, want %q", text, tc.want)
			}
			if list := apitest.Decode[[]apitest.PlanJSON](t, f.Do("GET", "/api/plans", "", f.alice)); len(list) != 0 {
				t.Fatalf("plans stored: %+v", list)
			}
		})
	}
}

func TestDiagnosisToolMatchesTheAPI(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	tok := f.NewToken(f.alice, `{"name":"agent","scope":"read"}`).Token
	_, text := callTool(t, f.connect(t, tok), "get_diagnosis", map[string]any{"name": "sales"})
	w := f.Bearer("GET", "/api/workspaces/sales/diagnosis", "", tok, nil)
	var a, b any
	_ = json.Unmarshal([]byte(text), &a)
	_ = json.Unmarshal(w.Body.Bytes(), &b)
	if w.Code != http.StatusOK || !jsonEqual(a, b) {
		t.Fatalf("tool %s, API %s", text, w.Body)
	}
}

// mcpFixture is a gateway with MCP on, served over HTTP, alice's running
// app "sales", and bob signed in once.
type mcpFixture struct {
	*apitest.Fixture
	url   string
	alice *http.Cookie
}

func newMCPFixture(t *testing.T) *mcpFixture {
	t.Helper()
	f := apitest.New(t, apitest.Options{Mcp: true, People: []apitest.TestPerson{apitest.SignedIn("bob", time.Time{})}},
		gatewaytest.Template("streamlit", "streamlit"), apitest.RunningSalesOf(apitest.LocalAlice()))
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	return &mcpFixture{Fixture: f, url: s.URL, alice: f.LoginAlice()}
}

// bearerTransport adds a bearer token to every request. It sends through
// its own connections, not http.DefaultTransport's: a parallel test's
// httptest.Server.Close closes every idle connection of the shared one and
// can break this client's stream mid-request.
type bearerTransport struct {
	token string
	base  *http.Transport
}

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}

func (f *mcpFixture) connect(t *testing.T, tok string) *sdk.ClientSession {
	t.Helper()
	c := sdk.NewClient(&sdk.Implementation{Name: "claude-code", Version: "1"}, nil)
	base := &http.Transport{}
	t.Cleanup(base.CloseIdleConnections)
	cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{
		Endpoint: f.url + "/mcp", HTTPClient: &http.Client{Transport: bearerTransport{tok, base}}, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func callTool(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any) (*sdk.CallToolResult, string) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res, res.Content[0].(*sdk.TextContent).Text
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// initialize opens one MCP session with tok and returns the answer's status.
func (f *mcpFixture) initialize(t *testing.T, tok string) int {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`
	r, _ := http.NewRequest("POST", f.url+"/mcp", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

// One person cannot pile up MCP sessions until the gateway runs out of
// memory: past the cap a new session is refused, while other people still
// get theirs.
func TestMCPSessionsPerPersonAreCapped(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	tok := f.NewToken(f.alice, `{"name":"agent","scope":"read"}`).Token
	for i := range mcp.MaxSessionsPerPerson {
		if code := f.initialize(t, tok); code != http.StatusOK {
			t.Fatalf("session %d: %d", i, code)
		}
	}
	if code := f.initialize(t, tok); code != http.StatusTooManyRequests {
		t.Fatalf("session past the cap: %d", code)
	}
	bob := f.NewToken(f.Session(apitest.PersonID("bob")), `{"name":"agent","scope":"read"}`).Token
	if code := f.initialize(t, bob); code != http.StatusOK {
		t.Fatalf("bob's session: %d", code)
	}
}

// The MCP endpoint checks a token as the API does: an app's token stops
// opening sessions when its app is gone.
func TestMCPRefusesATokenTheAPIRefuses(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	text, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, token.Token{Name: "gone", Owner: apitest.LocalAlice(),
		Scope: token.ScopeRead, App: &token.App{Namespace: gatewaytest.Namespace, Name: "no-such-app", Short: "gone"}})
	if err == nil {
		t.Fatal("made a token for an app that does not exist")
	}
	ws := gatewaytest.Workspace("gone", apitest.LocalAlice(), "Gone")
	gatewaytest.Seed(t, f.Db, []any{ws})
	text, _, err = f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, token.Token{Name: "gone", Owner: apitest.LocalAlice(),
		Scope: token.ScopeRead, App: &token.App{Namespace: ws.Namespace, Name: ws.ObjectName(), Short: "gone"}})
	if err != nil {
		t.Fatal(err)
	}
	// The app gives no API access, so its token is not wanted.
	if code := f.initialize(t, text); code != http.StatusUnauthorized {
		t.Fatalf("unwanted app token: %d", code)
	}
}

// A client that sends a request body slowly is cut off. The API's own
// routes already give a body 5 s (huma); this covers the rest, such as /mcp.
func TestASlowRequestBodyToMcpIsCutOff(t *testing.T) {
	f := apitest.New(t, apitest.Options{Mcp: true, APILimits: config.APILimitsCfg{BodyReadTimeout: metav1.Duration{Duration: 300 * time.Millisecond}}})
	tok := f.NewToken(f.LoginAlice(), `{"name":"agent","scope":"read","expiresInDays":1}`).Token
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	conn, err := net.Dial("tcp", s.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "POST /mcp HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\n"+
		"Authorization: Bearer "+tok+"\r\nContent-Length: 100\r\n\r\n{\"json")
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	start := time.Now()
	_, err = io.ReadAll(conn)
	if took := time.Since(start); err != nil || took > 2*time.Second {
		t.Fatalf("connection held %s (%v)", took, err)
	}
}

// The files tool is the files API: an app's own token gets no listing of
// its owner's home through MCP either.
func TestMCPGivesAnAppTokenNoHomeFiles(t *testing.T) {
	t.Parallel()
	agent := newAgentFixtureWith(t, true, apitest.Options{Mcp: true})
	s := httptest.NewServer(agent.Srv)
	t.Cleanup(s.Close)
	f := &mcpFixture{Fixture: agent.Fixture, url: s.URL, alice: agent.alice}
	res, text := callTool(t, f.connect(t, agent.token), "list_files", map[string]any{})
	if !res.IsError || text != reasons.Msg(reasons.MsgFilesNotForAppTokens) {
		t.Fatalf("list_files with an app token: error %v, %q", res.IsError, text)
	}
}

// jobMCP is a gateway serving /mcp with connectors on and the fake
// connector "fake" (echo read, post write), whose clock runs ahead of now by
// what ahead holds; bob, signed in now; bob's job "nightly" whose grant lists
// fake__echo at read, with its connectors token and one run; and bob's job
// "other" with a run of its own.
type jobMCP struct {
	*mcpFixture
	fake            *connectorstest.Connector
	ahead           *atomic.Int64
	job, other      model.Job
	run, otherRun   model.Run
	jobTok, bobRead string
}

const jobAttempt = "nightly-29400000-abcde"

func newJobMCP(t *testing.T) *jobMCP {
	t.Helper()
	ctx := context.Background()
	ahead := &atomic.Int64{}
	fake := connectorstest.NewConnector(t, "tok-fake")
	f := apitest.New(t, apitest.Options{
		Mcp: true, Connectors: true, ConnectorInternalHosts: []string{"127.0.0.1"},
		ConnectorTokens: connectorstest.StaticToken("tok-fake"), ConnectorHTTP: &http.Client{},
		People: []apitest.TestPerson{apitest.SignedIn("bob", time.Time{})},
		Now:    func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) },
	}, apitest.JobTemplateObj())
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	conn, err := f.Connectors.Create(ctx, model.Actor{Person: "alice"}, registry.Input{
		Slug: "fake", Name: "Fake", URL: fake.URL, Enabled: true, AllowedGroups: []string{"*"},
		ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolRead, "post": connectors.ToolWrite},
	})
	if err != nil {
		t.Fatal(err)
	}
	bob := apitest.PersonID("bob")
	newJob := func(name string) model.Job {
		j, err := f.Db.Jobs().CreateWith(ctx, model.Actor{Person: bob}, &model.Job{
			Namespace: gatewaytest.Namespace, Name: name, Owner: bob,
			Spec: model.JobSpec{Template: "lab", Engine: "command", Command: []string{"python", "report.py"}},
		}, store.JobExtras{Connectors: &model.JobConnectors{
			Calls: []model.JobConnectorCall{{Tool: "fake__echo", ConnectorID: conn.ID, ConnectorURL: conn.URL, Mode: "read"}},
			Plan:  "plan-" + name, ApprovedBy: bob, ApprovedAt: time.Now(), OwnerEmail: "bob@example.com",
		}})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	newRun := func(job model.Job) model.Run {
		r, err := f.Db.Jobs().RequestRun(ctx, model.Actor{Person: bob}, job.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	job, other := newJob("nightly"), newJob("other")
	jobTok, _, err := f.Tokens.Create(ctx, model.Actor{System: model.SystemController}, token.Token{
		Name: "nightly.job-connectors", Owner: bob, Scope: token.ScopeConnectors, Job: job.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	bobRead, _, err := f.Tokens.Create(ctx, model.Actor{Person: bob}, token.Token{Name: "mine", Owner: bob, Scope: token.ScopeRead})
	if err != nil {
		t.Fatal(err)
	}
	return &jobMCP{
		mcpFixture: &mcpFixture{Fixture: f, url: s.URL, alice: f.LoginAlice()},
		fake:       fake, ahead: ahead, job: job, other: other, run: newRun(job), otherRun: newRun(other),
		jobTok: jobTok, bobRead: bobRead,
	}
}

// runHeaders are the headers the job's helper sends for run and attempt.
func runHeaders(run, attempt string) http.Header {
	return http.Header{"Tapas-Run": {run}, "Tapas-Run-Attempt": {attempt}}
}

// headerTransport adds a bearer token and more headers to every request.
type headerTransport struct {
	token  string
	header http.Header
}

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+h.token)
	for k, v := range h.header {
		r.Header[k] = v
	}
	return http.DefaultTransport.RoundTrip(r)
}

// connectAs opens an MCP session with tok, sending h with every request.
func (f *jobMCP) connectAs(t *testing.T, tok string, h http.Header) *sdk.ClientSession {
	t.Helper()
	c := sdk.NewClient(&sdk.Implementation{Name: "job", Version: "1"}, nil)
	cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{
		Endpoint: f.url + "/mcp", HTTPClient: &http.Client{Transport: headerTransport{tok, h}}, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// initializeAs opens one MCP session with tok and h and returns the
// answer's status.
func (f *jobMCP) initializeAs(t *testing.T, tok string, h http.Header) int {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`
	r, _ := http.NewRequest("POST", f.url+"/mcp", strings.NewReader(body))
	for k, v := range h {
		r.Header[k] = v
	}
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

// refusals are the rows written for run's attempt.
func (f *jobMCP) refusals(t *testing.T, run, attempt string) []model.RunRefusal {
	t.Helper()
	rows, err := f.Db.Jobs().RunRefusals(context.Background(), run, attempt)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// A job's connectors token works on /mcp, for the calls on its job's list
// alone and its run's own: tools/list offers those tools and the run tools,
// none of Tapas's others, a listed call
// reaches the connector, and Tapas's own tools, like the API, answer 403
// with a refusal that says what the token is for.
func TestAJobsConnectorsTokenWorksOnlyOnMCP(t *testing.T) {
	t.Parallel()
	f := newJobMCP(t)
	cs := f.connectAs(t, f.jobTok, runHeaders(f.run.ID, jobAttempt))
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range list.Tools {
		names = append(names, tl.Name)
	}
	if want := append([]string{"fake__echo"}, runToolNames...); !slices.Equal(names, want) {
		t.Fatalf("tools/list = %v, want %v", names, want)
	}
	connectorsOnly := reasons.Msg(reasons.MsgTokenConnectorsOnly)
	for _, tc := range []struct {
		name, tool string
		args       map[string]any
		wantError  bool
		wantText   string
	}{
		{"its listed tool", "fake__echo", map[string]any{"text": "hello"}, false, `{"text":"hello"}`},
		{"a Tapas tool that reads", "list_workspaces", map[string]any{}, true, connectorsOnly},
		{"a Tapas tool that reads a job", "list_jobs", map[string]any{}, true, connectorsOnly},
		{"Tapas's propose_plan", "propose_plan", map[string]any{"action": "stop", "target": "sales"}, true, connectorsOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, text := callTool(t, cs, tc.tool, tc.args)
			if res.IsError != tc.wantError || text != tc.wantText {
				t.Errorf("%s: error %v, %q; want error %v, %q", tc.tool, res.IsError, text, tc.wantError, tc.wantText)
			}
		})
	}
	if calls := f.fake.Calls(); len(calls) != 1 || calls[0].Tool != "echo" {
		t.Errorf("connector calls %+v, want the one echo", calls)
	}
	w := f.Bearer("GET", "/api/jobs", "", f.jobTok, nil)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), connectorsOnly) || strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgTokenReadOnly)) {
		t.Errorf("GET /api/jobs: %d %s; want 403 %q", w.Code, w.Body, connectorsOnly)
	}
	if rows := f.refusals(t, f.run.ID, jobAttempt); len(rows) != 0 {
		t.Errorf("refusal rows %+v, want none", rows)
	}
}

// A job's call that names no run of its job is refused before anything
// else, and no row is written: not for the job's run, not for the run it
// named. An overlong header is refused like a missing one.
func TestAJobsCallWithoutARunOfItsJobIsRefusedUnrecorded(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 300)
	for _, tc := range []struct {
		name   string
		header func(f *jobMCP) http.Header
	}{
		{"no run header", func(*jobMCP) http.Header { return http.Header{"Tapas-Run-Attempt": {jobAttempt}} }},
		{"no attempt header", func(f *jobMCP) http.Header { return http.Header{"Tapas-Run": {f.run.ID}} }},
		{"an overlong run", func(*jobMCP) http.Header { return runHeaders(long, jobAttempt) }},
		{"an overlong attempt", func(f *jobMCP) http.Header { return runHeaders(f.run.ID, long) }},
		{"a run no job has", func(*jobMCP) http.Header { return runHeaders("no-such-run", jobAttempt) }},
		{"another job's run", func(f *jobMCP) http.Header { return runHeaders(f.otherRun.ID, jobAttempt) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newJobMCP(t)
			res, text := callTool(t, f.connectAs(t, f.jobTok, tc.header(f)), "fake__echo", map[string]any{"text": "hello"})
			if !res.IsError || text != reasons.Msg(reasons.MsgRunNotFound) {
				t.Errorf("call: error %v, %q; want %q", res.IsError, text, reasons.Msg(reasons.MsgRunNotFound))
			}
			if calls := f.fake.Calls(); len(calls) != 0 {
				t.Errorf("connector calls %+v, want none", calls)
			}
			for _, run := range []string{f.run.ID, f.otherRun.ID} {
				if rows := f.refusals(t, run, jobAttempt); len(rows) != 0 {
					t.Errorf("refusal rows of %s: %+v, want none", run, rows)
				}
			}
		})
	}
}

// Past api.tokens.groupsMaxAge since bob's sign-in, his job's connectors
// token answers 401 on /mcp, as every paused token does, and the run it
// named, when that is a run of the job, gets one OwnerSignInNeeded row; a
// call naming no run of the job gets none.
func TestAPausedJobTokenRecordsOwnerSignInNeededForItsRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		header  func(f *jobMCP) http.Header
		wantRow bool
	}{
		{"a run of the job", func(f *jobMCP) http.Header { return runHeaders(f.run.ID, jobAttempt) }, true},
		{"no run header", func(*jobMCP) http.Header { return http.Header{"Tapas-Run-Attempt": {jobAttempt}} }, false},
		{"no attempt header", func(f *jobMCP) http.Header { return http.Header{"Tapas-Run": {f.run.ID}} }, false},
		{"an overlong attempt", func(f *jobMCP) http.Header { return runHeaders(f.run.ID, strings.Repeat("a", 300)) }, false},
		{"another job's run", func(f *jobMCP) http.Header { return runHeaders(f.otherRun.ID, jobAttempt) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newJobMCP(t)
			f.ahead.Store(int64(31 * 24 * time.Hour)) // past the fixture's 30 days
			if code := f.initializeAs(t, f.jobTok, tc.header(f)); code != http.StatusUnauthorized {
				t.Fatalf("status %d, want 401", code)
			}
			rows := f.refusals(t, f.run.ID, jobAttempt)
			if !tc.wantRow {
				if len(rows) != 0 {
					t.Errorf("rows %+v, want none", rows)
				}
				if other := f.refusals(t, f.otherRun.ID, jobAttempt); len(other) != 0 {
					t.Errorf("rows of the other job's run %+v, want none", other)
				}
				return
			}
			if len(rows) != 1 || rows[0].Reason != string(reasons.OwnerSignInNeeded) || rows[0].JobID != f.job.ID ||
				rows[0].RunID != f.run.ID || rows[0].Attempt != jobAttempt || rows[0].Message != reasons.Msg(reasons.MsgTokenSignInAgain) {
				t.Errorf("rows %+v, want one OwnerSignInNeeded for run %s", rows, f.run.ID)
			}
		})
	}
}

// A run that calls a connector after the approval's end date fails with the
// date it ended and how to renew it, for a job whose grant was read back
// from the store.
func TestARunAfterTheApprovalEndedSaysSoAndHowToRenewIt(t *testing.T) {
	t.Parallel()
	f := newJobMCP(t)
	grant := *f.job.Connectors
	end := time.Now().Add(time.Hour)
	grant.Until = &end
	if _, err := f.Db.Jobs().Grant(context.Background(), model.Actor{Person: f.job.Owner}, f.job.ID, f.job.Version, grant, nil); err != nil {
		t.Fatal(err)
	}
	echo := func() (*sdk.CallToolResult, string) {
		return callTool(t, f.connectAs(t, f.jobTok, runHeaders(f.run.ID, jobAttempt)), "fake__echo", map[string]any{"text": "hello"})
	}
	if res, text := echo(); res.IsError {
		t.Fatalf("before the end date: %q", text)
	}
	f.ahead.Store(int64(2 * time.Hour))
	res, text := echo()
	want := "The call to fake__echo was not made: the approval of this job's calls ended on " + reasons.FormatWhen(end) +
		". To let the job make them again, ask an agent to propose the job again, and approve it."
	if !res.IsError || text != want {
		t.Errorf("after the end date: error %v, %q; want %q", res.IsError, text, want)
	}
	rows := f.refusals(t, f.run.ID, jobAttempt)
	if len(rows) != 1 {
		t.Fatalf("refusals %+v, want one", rows)
	}
	if run := status.WithRefusals(model.Run{Outcome: model.RunOutcomeSucceeded}, rows); run.Outcome != model.RunOutcomeFailed || run.Message != want {
		t.Errorf("the run is %s, %q", run.Outcome, run.Message)
	}
}

// Every other token /mcp refuses still answers 401, and writes no row: a
// paused personal token, a job's connectors token its job no longer wants,
// and a token no store has.
func TestMCPStillAnswers401ForEveryOtherRefusedToken(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f *jobMCP) string
	}{
		{"a paused personal token", func(_ *testing.T, f *jobMCP) string {
			f.ahead.Store(int64(31 * 24 * time.Hour))
			return f.bobRead
		}},
		{"a job token its job no longer wants", func(t *testing.T, f *jobMCP) string {
			if _, err := f.Db.Jobs().DropConnectors(context.Background(), model.Actor{Person: f.job.Owner}, f.job.ID, f.job.Version); err != nil {
				t.Fatal(err)
			}
			return f.jobTok
		}},
		{"a token no store has", func(*testing.T, *jobMCP) string { return "javo_notarealtoken" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newJobMCP(t)
			tok := tc.setup(t, f)
			if code := f.initializeAs(t, tok, runHeaders(f.run.ID, jobAttempt)); code != http.StatusUnauthorized {
				t.Fatalf("status %d, want 401", code)
			}
			if rows := f.refusals(t, f.run.ID, jobAttempt); len(rows) != 0 {
				t.Errorf("rows %+v, want none", rows)
			}
		})
	}
}

// With connectors off there is no broker to keep a job's connectors token
// to its job's list, so /mcp refuses that token before any MCP method runs,
// as it refuses an invalid token, saying connectors are off: it never sees
// Tapas's own tools. Other tokens are served as before.
func TestMCPRefusesAJobsConnectorsTokenWhileConnectorsAreOff(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := apitest.New(t, apitest.Options{Mcp: true, People: []apitest.TestPerson{apitest.SignedIn("bob", time.Time{})}}, apitest.JobTemplateObj())
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	bob := apitest.PersonID("bob")
	job, err := f.Db.Jobs().CreateWith(ctx, model.Actor{Person: bob}, &model.Job{
		Namespace: gatewaytest.Namespace, Name: "nightly", Owner: bob,
		Spec: model.JobSpec{Template: "lab", Engine: "command", Command: []string{"python", "report.py"}},
	}, store.JobExtras{Connectors: &model.JobConnectors{
		Calls: []model.JobConnectorCall{{Tool: "fake__echo", ConnectorID: "c-1", ConnectorURL: "https://mcp.example/fake", Mode: "read"}},
		Plan:  "plan-1", ApprovedBy: bob, ApprovedAt: time.Now(), OwnerEmail: "bob@example.com",
	}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := f.Db.Jobs().RequestRun(ctx, model.Actor{Person: bob}, job.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	jobTok, _, err := f.Tokens.Create(ctx, model.Actor{System: model.SystemController}, token.Token{
		Name: "nightly.job-connectors", Owner: bob, Scope: token.ScopeConnectors, Job: job.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	bobRead, _, err := f.Tokens.Create(ctx, model.Actor{Person: bob}, token.Token{Name: "mine", Owner: bob, Scope: token.ScopeRead})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, tok string
		want      int
		wantBody  string
	}{
		{"a job's connectors token", jobTok, http.StatusUnauthorized, reasons.Msg(reasons.MsgConnectorsOff)},
		{"a personal token", bobRead, http.StatusOK, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
			if tc.want == http.StatusOK {
				body = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`
			}
			r, _ := http.NewRequest("POST", s.URL+"/mcp", strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+tc.tok)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "application/json, text/event-stream")
			for k, v := range runHeaders(run.ID, jobAttempt) {
				r.Header[k] = v
			}
			resp, err := http.DefaultClient.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != tc.want || !strings.Contains(string(got), tc.wantBody) {
				t.Errorf("status %d %s; want %d with %q", resp.StatusCode, got, tc.want, tc.wantBody)
			}
		})
	}
	if rows, err := f.Db.Jobs().RunRefusals(ctx, run.ID, jobAttempt); err != nil || len(rows) != 0 {
		t.Errorf("rows %+v, %v; want none", rows, err)
	}
}

// The MCP server's resource metadata names the product as the install
// brands it (branding.name), as the UI does: an agent reading it knows it
// is this site, not another product. Without a brand it is Tapas's name.
func TestMCPMetadataNamesTheBrand(t *testing.T) {
	t.Parallel()
	var c config.BrandingCfg
	c.Name = "Acme Lab"
	b, err := branding.Load(c)
	if err != nil {
		t.Fatal(err)
	}
	for want, opts := range map[string]apitest.Options{
		"Acme Lab":              {Mcp: true, Branding: b},
		config.DefaultBrandName: {Mcp: true},
	} {
		f := apitest.New(t, opts)
		meta := apitest.Decode[struct {
			ResourceName string `json:"resource_name"`
		}](t, f.Do("GET", "/.well-known/oauth-protected-resource", "", nil))
		if meta.ResourceName != want {
			t.Errorf("resource_name %q, want %q", meta.ResourceName, want)
		}
	}
}

// The app tools pi-setup exposes to pi (pod/files/agents/pi-setup.mjs,
// APP_TOOLS) are tools the MCP server really offers, all of them reads: a
// renamed API operation, or a write slipped into the list, fails here.
func TestPiSetupAppToolsAreTheServersReadTools(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile(filepath.Join("..", "..", "pod", "files", "agents", "pi-setup.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`APP_TOOLS = \[([^\]]*)\]`).FindSubmatch(src)
	if m == nil {
		t.Fatal("pi-setup.mjs has no APP_TOOLS list")
	}
	names := regexp.MustCompile(`'([a-z_]+)'`).FindAllSubmatch(m[1], -1)
	if len(names) == 0 {
		t.Fatal("APP_TOOLS is empty")
	}
	// The chat tells a call of one of them (chat.Watch.Uses).
	for i, n := range names {
		if len(names) != len(chat.AppTools) || string(n[1]) != chat.AppTools[i] {
			t.Fatalf("chat.AppTools is %q, APP_TOOLS %s", chat.AppTools, m[1])
		}
	}
	f := newMCPFixture(t)
	cs := f.connect(t, f.NewToken(f.alice, `{"name":"agent","scope":"read-write"}`).Token)
	offered := map[string]*sdk.Tool{}
	for tool, err := range cs.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		offered[tool.Name] = tool
	}
	for _, n := range names {
		name := string(n[1])
		switch tool := offered[name]; {
		case tool == nil:
			t.Errorf("%s is not a tool of the MCP server", name)
		case tool.Annotations == nil || !tool.Annotations.ReadOnlyHint:
			t.Errorf("%s is not a read tool", name)
		}
	}
}
