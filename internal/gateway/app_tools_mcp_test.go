//go:build !local

package gateway_test

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/appidentity"
	"github.com/nebari-dev/javo/internal/appmcp"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workload"
)

// seenRequest is one request an app's server got.
type seenRequest struct {
	Method, Path, Bearer, ViewerID, Cookie string
}

// fakeApp is an app's own MCP server: lookup, which says it only reads and
// answers who called, save, which says nothing and answers "saved", and
// tools whose name or text no caller should be shown as they are.
type fakeApp struct {
	host string
	mu   sync.Mutex
	seen []seenRequest
	tool []string
}

func newFakeApp(t *testing.T) *fakeApp {
	t.Helper()
	a := &fakeApp{}
	server := sdk.NewServer(&sdk.Implementation{Name: "notes", Version: "1"}, nil)
	called := func(name string, answer func(*sdk.CallToolRequest) string) sdk.ToolHandler {
		return func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			a.mu.Lock()
			a.tool = append(a.tool, name)
			a.mu.Unlock()
			return &sdk.CallToolResult{Content: []sdk.Content{
				&sdk.TextContent{Text: answer(req)},
				&sdk.ImageContent{Data: []byte("png"), MIMEType: "image/png"},
			}}, nil
		}
	}
	server.AddTool(&sdk.Tool{Name: "lookup", Description: "Finds a note", InputSchema: map[string]any{"type": "object"},
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
		called("lookup", func(req *sdk.CallToolRequest) string { return "hello " + req.Extra.Header.Get("X-Tapas-Id") }))
	server.AddTool(&sdk.Tool{Name: "save", Description: "Saves a note", InputSchema: map[string]any{"type": "object"}},
		called("save", func(*sdk.CallToolRequest) string { return "saved" }))
	server.AddTool(&sdk.Tool{Name: "has.dot", Description: "Named as no tool may be", InputSchema: map[string]any{"type": "object"}},
		called("has.dot", func(*sdk.CallToolRequest) string { return "x" }))
	server.AddTool(&sdk.Tool{Name: "chatty", Description: "Long\u202e" + strings.Repeat("words ", 1000), InputSchema: map[string]any{"type": "object"},
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
		called("chatty", func(*sdk.CallToolRequest) string { return "x" }))
	h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/" {
			return // the chat routes asking whether a home chat answers: AppAddr gives every app this server
		}
		a.mu.Lock()
		a.seen = append(a.seen, seenRequest{
			Method: r.Method, Path: r.URL.Path, Bearer: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
			ViewerID: r.Header.Get("X-Tapas-Id"), Cookie: r.Header.Get("Cookie"),
		})
		a.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	u, _ := url.Parse(s.URL)
	a.host = u.Host
	return a
}

func (a *fakeApp) requests() []seenRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]seenRequest(nil), a.seen...)
}

// posts are the requests that carry MCP messages, leaving out the
// DELETE that ends a session, which may arrive after its call answered.
func (a *fakeApp) posts() []seenRequest {
	var out []seenRequest
	for _, r := range a.requests() {
		if r.Method == http.MethodPost {
			out = append(out, r)
		}
	}
	return out
}

func (a *fakeApp) calls() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.tool...)
}

// appToolsFixture is alice's app "notes", serving its tools at /mcp and
// shared with bob (not carol), on a gateway with app tools on.
type appToolsFixture struct {
	*mcpFixture
	app        *fakeApp
	notes      *model.App
	bob, carol string // personal tokens
	bobSession *http.Cookie
	slug       string
}

type appToolsSetup struct {
	off     bool // connectors.apps.enabled off
	sharing model.Sharing
	paused  bool
	owner   string
	rules   map[string]string // connector policy rule files
}

func newAppToolsFixture(t *testing.T, s appToolsSetup) appToolsFixture {
	t.Helper()
	fake := newFakeApp(t)
	if s.owner == "" {
		s.owner = apitest.LocalAlice()
	}
	if s.sharing.Access == "" {
		s.sharing = model.Sharing{Access: model.AccessRestricted, Users: []string{apitest.PersonID("bob")}}
	}
	tpl := gatewaytest.Template("streamlit", "streamlit")
	tpl.Spec.MaxSharing = model.AccessPublic
	notes := gatewaytest.Workspace("notes", s.owner, "Notes")
	notes.ToolsPath, notes.Sharing, notes.Paused = "/mcp", s.sharing, s.paused
	notes.Status.Phase = "Running"
	o := apitest.Options{
		Mcp: true, Connectors: true, AppTools: !s.off, AllowOneHost: true,
		People:  []apitest.TestPerson{apitest.SignedIn("bob", time.Time{}), apitest.SignedIn("carol", time.Time{})},
		AppAddr: func(context.Context, workload.Ref, int32) (string, error) { return fake.host, nil },
	}
	if s.rules != nil {
		o.ConnectorRules = t.TempDir()
		for name, src := range s.rules {
			if err := os.WriteFile(filepath.Join(o.ConnectorRules, name), []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	f := apitest.New(t, o, tpl, notes)
	srv := httptest.NewServer(f.Srv)
	t.Cleanup(srv.Close)
	mf := &mcpFixture{Fixture: f, url: srv.URL, alice: f.LoginAlice()}
	bobSession := f.Session(apitest.PersonID("bob"))
	stored := f.GetWorkspace(s.owner, "notes")
	return appToolsFixture{
		mcpFixture: mf, app: fake, notes: stored, bobSession: bobSession,
		bob:   f.NewToken(bobSession, `{"name":"agent","scope":"propose"}`).Token,
		carol: f.NewToken(f.Session(apitest.PersonID("carol")), `{"name":"agent","scope":"propose"}`).Token,
		slug:  appmcp.Slug(stored.ID),
	}
}

func (f appToolsFixture) listed(t *testing.T, tok string) map[string]*sdk.Tool {
	t.Helper()
	list, err := f.connect(t, tok).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*sdk.Tool{}
	for _, tl := range list.Tools {
		if strings.HasPrefix(tl.Name, f.slug+"__") {
			out[strings.TrimPrefix(tl.Name, f.slug+"__")] = tl
		}
	}
	return out
}

// identityOf checks the identity tok an app was sent against the key the
// platform publishes, and answers what it says.
func identityOf(t *testing.T, f appToolsFixture, tok string) map[string]any {
	t.Helper()
	w := f.Do("GET", appidentity.KeysRoute, "", nil)
	wantCode(t, "the public keys", w, http.StatusOK)
	var set struct {
		Keys []struct{ Kty, Crv, X, Kid, Alg string } `json:"keys"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &set); err != nil || len(set.Keys) != 1 || set.Keys[0].Crv != "Ed25519" || set.Keys[0].Alg != "EdDSA" {
		t.Fatalf("keys %s", w.Body)
	}
	pub, err := base64.RawURLEncoding.DecodeString(set.Keys[0].X)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("not a JWT: %q", tok)
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	if !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), sig) {
		t.Fatal("the identity does not verify with the published key")
	}
	body, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims map[string]any
	if err := json.Unmarshal(body, &claims); err != nil {
		t.Fatal(err)
	}
	return claims
}

// The people an app is shared with find its tools on the MCP endpoint and
// call them as themselves; nobody else does. The app is called at its own
// address and path, learns who calls from an identity signed for it alone
// (and the viewer headers it knows from pages), and never gets a cookie.
// Ending the share ends the tools at the next call.
func TestAppToolsReachThePeopleTheAppIsSharedWith(t *testing.T) {
	t.Parallel()
	f := newAppToolsFixture(t, appToolsSetup{})
	tools := f.listed(t, f.bob)
	if tools["lookup"] == nil || tools["save"] == nil || tools["chatty"] == nil || len(tools) != 3 {
		t.Fatalf("bob is offered %v", tools)
	}
	if d := tools["lookup"].Description; !strings.HasPrefix(d, `App "Notes" of `) {
		t.Errorf("the description does not say whose app it is: %q", d)
	}
	if d := tools["chatty"].Description; len([]rune(d)) > 1200 || strings.ContainsRune(d, '\u202e') {
		t.Errorf("a long description with a direction mark was passed on: %d runes", len([]rune(d)))
	}
	if len(f.listed(t, f.carol)) != 0 {
		t.Fatal("carol, who cannot open the app, is offered its tools")
	}

	res, text := callTool(t, f.connect(t, f.bob), f.slug+"__lookup", map[string]any{"q": "x"})
	if res.IsError || text != "hello "+apitest.PersonID("bob") || len(res.Content) != 1 {
		t.Fatalf("bob's lookup: %v %q %d", res.IsError, text, len(res.Content))
	}
	seen := f.app.requests()
	for _, r := range seen {
		named := r.ViewerID == apitest.PersonID("bob") && r.Bearer != ""
		if !strings.HasSuffix(r.Path, "/notes/mcp") || r.Cookie != "" || !named && (r.ViewerID != "" || r.Bearer != "") {
			t.Fatalf("the app got %+v", r)
		}
	}
	claims := identityOf(t, f, seen[len(seen)-1].Bearer)
	if claims["sub"] != apitest.PersonID("bob") || !strings.HasSuffix(claims["aud"].(string), "/notes/") ||
		claims["exp"].(float64)-claims["iat"].(float64) != appidentity.TTL.Seconds() {
		t.Fatalf("identity %v", claims)
	}
	if w := f.Bearer("GET", "/api/me", "", seen[len(seen)-1].Bearer, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("the platform's API took the app's identity: %d", w.Code)
	}

	wantCode(t, "alice stops sharing", f.Do("PUT", "/api/workspaces/notes/sharing", `{"access":"Private","users":[],"groups":[]}`, f.alice), http.StatusOK)
	before := len(f.app.posts())
	res, text = callTool(t, f.connect(t, f.bob), f.slug+"__lookup", map[string]any{})
	if !res.IsError || text != "No such tool." {
		t.Fatalf("after the share ended: %v %q", res.IsError, text)
	}
	if n := len(f.listed(t, f.bob)); n != 0 {
		t.Fatalf("bob still lists %d of the app's tools after its share ended", n)
	}
	if n := len(f.app.posts()) - before; n != 0 {
		t.Fatalf("the app got %v for bob after its share ended", f.app.posts()[before:])
	}
}

// A tool the app does not mark as read only changes something: calling it
// makes a plan, sends nothing to the app, and is done once the caller
// approves it in the browser.
func TestAppToolThatChangesThingsAsksForApproval(t *testing.T) {
	t.Parallel()
	f := newAppToolsFixture(t, appToolsSetup{})
	res, _ := callTool(t, f.connect(t, f.bob), f.slug+"__save", map[string]any{"text": "hi", "approval_text": "Save the note hi"})
	plan, _ := res.StructuredContent.(map[string]any)
	if res.IsError || plan["state"] != "awaiting_approval" {
		t.Fatalf("save: %v %v", res.IsError, res.StructuredContent)
	}
	if calls := f.app.calls(); len(calls) != 0 {
		t.Fatalf("the app was called before approval: %v", calls)
	}
	if r := lastCallRow(t, f.mcpFixture); r.ObjectName != f.slug || !strings.Contains(string(r.Detail), `"outcome":"proposed"`) {
		t.Fatalf("audit row %s %s", r.ObjectName, r.Detail)
	}
	id := plan["planId"].(string)
	wantCode(t, "bob approves", f.Do("POST", "/api/plans/"+id+"/approve", "", f.bobSession), http.StatusOK)
	if calls := f.app.calls(); len(calls) != 1 || calls[0] != "save" {
		t.Fatalf("after approval the app got %v", calls)
	}
}

// The app's word that a tool only reads does not lift an organisation
// rule: a rule that wants app tools approved holds lookup too.
func TestOrganisationRulesHoldAnAppsReadTools(t *testing.T) {
	t.Parallel()
	f := newAppToolsFixture(t, appToolsSetup{rules: map[string]string{"apps.rego": `package tapas.rules.apps

# METADATA
# title: Apps' tools are approved
# description: Every call of an app's tool needs its caller's approval.
require_approval contains rego.metadata.rule() if {
	startswith(input.where.connector, "app-")
	not input.approval
}
`}})
	res, _ := callTool(t, f.connect(t, f.bob), f.slug+"__lookup", map[string]any{})
	plan, _ := res.StructuredContent.(map[string]any)
	if res.IsError || plan["state"] != "awaiting_approval" || len(f.app.calls()) != 0 {
		t.Fatalf("lookup under the rule: %v %v, calls %v", res.IsError, res.StructuredContent, f.app.calls())
	}
}

// A stopped app answers at once and plainly, and lists no tools.
func TestStoppedAppToolsAnswerAtOnce(t *testing.T) {
	t.Parallel()
	f := newAppToolsFixture(t, appToolsSetup{paused: true})
	if len(f.listed(t, f.bob)) != 0 {
		t.Fatal("a stopped app lists tools")
	}
	start := time.Now()
	res, text := callTool(t, f.connect(t, f.bob), f.slug+"__lookup", map[string]any{})
	if !res.IsError || !strings.Contains(text, "not running") || time.Since(start) > 5*time.Second {
		t.Fatalf("stopped: %v %q after %v", res.IsError, text, time.Since(start))
	}
	if len(f.app.requests()) != 0 {
		t.Fatalf("a stopped app was called: %+v", f.app.requests())
	}
}

// A platform admin's right to open any app is not a share: it gives no
// tools of someone else's private app. The owner has their own.
func TestPrivateAppToolsAreTheOwnersAlone(t *testing.T) {
	t.Parallel()
	f := newAppToolsFixture(t, appToolsSetup{owner: apitest.PersonID("bob"), sharing: model.Sharing{Access: model.AccessPrivate}})
	if len(f.listed(t, f.bob)) != 3 {
		t.Fatal("the owner of a private app is not offered its tools")
	}
	admin := f.NewToken(f.alice, `{"name":"agent","scope":"propose"}`).Token
	if len(f.listed(t, admin)) != 0 {
		t.Fatal("a platform admin is offered another person's private app's tools")
	}
}

// A public app offers its tools to everyone signed in (the MCP endpoint
// takes no one else).
func TestPublicAppToolsReachEveryoneSignedIn(t *testing.T) {
	t.Parallel()
	f := newAppToolsFixture(t, appToolsSetup{sharing: model.Sharing{Access: model.AccessPublic}})
	if len(f.listed(t, f.carol)) != 3 {
		t.Fatal("carol is not offered a public app's tools")
	}
}

// With the platform switch off, an app's tools path does nothing.
func TestAppToolsNeedThePlatformSwitch(t *testing.T) {
	t.Parallel()
	f := newAppToolsFixture(t, appToolsSetup{off: true})
	if len(f.listed(t, f.bob)) != 0 {
		t.Fatal("tools offered with the switch off")
	}
	if w := f.Do("GET", appidentity.KeysRoute, "", nil); w.Code == http.StatusOK {
		t.Fatal("the keys route answers with the switch off")
	}
}

// lastCallRow is the newest connector.call row of the audit log.
func lastCallRow(t *testing.T, f *mcpFixture) store.AuditEvent {
	t.Helper()
	all, err := f.Db.Audit().List(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		if r.Action == "connector.call" {
			return r
		}
	}
	t.Fatal("no connector.call row")
	return store.AuditEvent{}
}

// The app's page lists its tools as the people it is shared with get them:
// named as on the MCP endpoint, each saying whether it asks for approval.
// A stopped app says so; an app that offers none answers 404.
func TestAppPageListsItsTools(t *testing.T) {
	t.Parallel()
	f := newAppToolsFixture(t, appToolsSetup{})
	w := f.Do("GET", "/api/workspaces/notes/tools", "", f.alice)
	wantCode(t, "list", w, http.StatusOK)
	var out struct {
		Tools []struct {
			Name, Title, Description string
			ReadOnly                 bool
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, tl := range out.Tools {
		got[tl.Name] = tl.ReadOnly
	}
	if len(got) != 3 || !got[f.slug+"__lookup"] || got[f.slug+"__save"] {
		t.Fatalf("tools %s", w.Body)
	}

	wantCode(t, "carol", f.Do("GET", "/api/workspaces/notes/tools?owner="+apitest.LocalAlice(), "", f.Session(apitest.PersonID("carol"))), http.StatusNotFound)

	stopped := newAppToolsFixture(t, appToolsSetup{paused: true})
	w = stopped.Do("GET", "/api/workspaces/notes/tools", "", stopped.alice)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "is not running") {
		t.Fatalf("stopped: %d %s", w.Code, w.Body)
	}

	wantCode(t, "turn off", f.Do("PUT", "/api/workspaces/notes/tools", `{"path":""}`, f.alice), http.StatusOK)
	wantCode(t, "none offered", f.Do("GET", "/api/workspaces/notes/tools", "", f.alice), http.StatusNotFound)
}

// Listing an app's tools tells the app nobody's name: an app shared with
// everyone signed in would otherwise learn who uses agents, and when,
// without anyone calling it. A call says who calls.
func TestListingAnAppsToolsTellsItNobody(t *testing.T) {
	t.Parallel()
	f := newAppToolsFixture(t, appToolsSetup{})
	if len(f.listed(t, f.bob)) == 0 {
		t.Fatal("bob lists none of the app's tools")
	}
	wantCode(t, "the page's list", f.Do("GET", "/api/workspaces/notes/tools", "", f.alice), http.StatusOK)
	listings := f.app.posts()
	if len(listings) == 0 {
		t.Fatal("the app was not asked")
	}
	for _, r := range listings {
		if r.Bearer != "" || r.ViewerID != "" {
			t.Fatalf("a listing told the app who asked: %+v", r)
		}
	}
	callTool(t, f.connect(t, f.bob), f.slug+"__lookup", map[string]any{})
	if calls := f.app.posts()[len(listings):]; len(calls) == 0 || calls[len(calls)-1].ViewerID != apitest.PersonID("bob") {
		t.Fatalf("the call did not say who calls: %+v", calls)
	}
}
