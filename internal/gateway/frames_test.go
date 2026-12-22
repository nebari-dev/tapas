//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/gateway"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// fakeFramesServer stands in for Frames: a go-sdk server over httptest with
// Frames' four tools, recording the Authorization header of every request
// and each tool call with the Authorization header and the arguments it
// came with. Each tool answers "frames:<tool>", or what answer set for it.
// While refuse is set it answers every request 401, as Frames does to a
// token it does not accept.
type fakeFramesServer struct {
	*httptest.Server
	mu       sync.Mutex
	auth     []string
	calls    []string
	callAuth []string
	callArgs []string
	refuse   bool
	answers  map[string]*sdk.CallToolResult
	// frames answers get_frame per name; a name not in it falls back to answers.
	frames map[string]*sdk.CallToolResult
}

func newFakeFramesServer(t *testing.T) *fakeFramesServer {
	t.Helper()
	f := &fakeFramesServer{}
	server := sdk.NewServer(&sdk.Implementation{Name: "fake-frames", Version: "0"}, nil)
	for _, name := range []string{"list_frames", "get_frame", "create_frame", "update_frame"} {
		server.AddTool(&sdk.Tool{Name: name, InputSchema: json.RawMessage(`{"type":"object"}`)},
			func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				f.mu.Lock()
				f.calls = append(f.calls, req.Params.Name)
				f.callAuth = append(f.callAuth, req.Extra.Header.Get("Authorization"))
				f.callArgs = append(f.callArgs, string(req.Params.Arguments))
				res, ok := f.answers[req.Params.Name]
				if req.Params.Name == "get_frame" {
					var in struct{ Name string }
					_ = json.Unmarshal(req.Params.Arguments, &in)
					if r, found := f.frames[in.Name]; found {
						res, ok = r, true
					}
				}
				f.mu.Unlock()
				if ok {
					return res, nil
				}
				return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "frames:" + req.Params.Name}}}, nil
			})
	}
	h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil)
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		refuse := f.refuse
		f.mu.Unlock()
		if refuse {
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

// seen is the Authorization headers of every request and the tool calls
// Frames received so far. A session's closing DELETE comes after its call
// returned (Q49), so only calls are counted between two points of a test.
func (f *fakeFramesServer) seen() (auth, calls []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.auth), slices.Clone(f.calls)
}

// callAuths is the Authorization header of each tool call so far.
func (f *fakeFramesServer) callAuths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.callAuth)
}

// callArguments is the arguments of each tool call so far, as JSON.
func (f *fakeFramesServer) callArguments() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.callArgs)
}

// answer makes tool answer text from now on, as a tool error when isError.
func (f *fakeFramesServer) answer(tool, text string, isError bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.answers == nil {
		f.answers = map[string]*sdk.CallToolResult{}
	}
	f.answers[tool] = &sdk.CallToolResult{IsError: isError, Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}

// frame makes get_frame for name answer text from now on, as a tool error
// when isError.
func (f *fakeFramesServer) frame(name, text string, isError bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.frames == nil {
		f.frames = map[string]*sdk.CallToolResult{}
	}
	f.frames[name] = &sdk.CallToolResult{IsError: isError, Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}

// refuseTokens makes Frames answer 401 from now on.
func (f *fakeFramesServer) refuseTokens() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refuse = true
}

// framesMinter is the identity provider as the broker sees it: Mint gives
// "frames-token-<offline>" for the audience asked, or err; it counts calls.
type framesMinter struct {
	mu    sync.Mutex
	err   error
	mints int
}

func (m *framesMinter) Mint(_ context.Context, offline, audience, _ string) (authprovider.Minted, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mints++
	if m.err != nil {
		return authprovider.Minted{}, m.err
	}
	return authprovider.Minted{Token: "frames-token-" + offline, Expires: time.Now().Add(time.Hour), Audience: []string{audience}}, nil
}

func (*framesMinter) RevokeOffline(context.Context, string) error { return nil }

func (m *framesMinter) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mints
}

// framesGroupsMaxAge is api.tokens.groupsMaxAge in the Frames fixture.
const framesGroupsMaxAge = 24 * time.Hour

// framesFixture is a gateway with Frames on, with /mcp and connectors (so
// agents reach Frames as the built-in connector frames), over a fake Frames
// and an agent token broker whose minter is framesMinter. Its apps:
//   - framer, framer-read: alice's private apps of a template with only
//     agentFrames, with read-write and read API access;
//   - modeller, deployer, trustee: alice's private agent apps with only
//     agentModel, only agentDeploy, and only her trust;
//   - plain: alice's app of a template with an API token and no agent cap;
//   - shared: alice's agentFrames app shared with everyone signed in;
//   - bobframer: bob's agentFrames app;
//   - daveframer: the agentFrames app of dave, who kept no offline token;
//   - carolframer: the agentFrames app of carol, whose last sign-in is older
//     than api.tokens.groupsMaxAge (a paused token).
//
// alice and bob have kept offline tokens "off-alice" and "off-bob".
type framesFixture struct {
	*apitest.Fixture
	fake   *fakeFramesServer
	minter *framesMinter
	url    string
	apps   map[string]*model.App
}

func newFramesFixture(t *testing.T, change func(*apitest.Options)) *framesFixture {
	t.Helper()
	fake := newFakeFramesServer(t)
	minter := &framesMinter{}
	tpl := func(name string, set func(*model.TemplateSpec)) *model.Template {
		x := apitest.CodingAgentTemplate()
		x.Name, x.Spec.DisplayName, x.Spec.AgentDeploy, x.Spec.AgentModel = name, name, false, false
		set(&x.Spec)
		return x
	}
	app := func(owner, short, template string) *model.App {
		a := gatewaytest.Workspace(short, owner, short)
		a.Template = template
		return a
	}
	list := map[string]*model.App{
		"framer":      app(apitest.LocalAlice(), "framer", "frames-only"),
		"framer-read": app(apitest.LocalAlice(), "framer-read", "frames-only"),
		"modeller":    app(apitest.LocalAlice(), "modeller", "model-only"),
		"deployer":    app(apitest.LocalAlice(), "deployer", "deploy-only"),
		"trustee":     app(apitest.LocalAlice(), "trustee", "trust-only"),
		"plain":       app(apitest.LocalAlice(), "plain", "agent"),
		"shared":      app(apitest.LocalAlice(), "shared", "frames-only"),
		"bobframer":   app(apitest.PersonID("bob"), "bobframer", "frames-only"),
		"daveframer":  app(apitest.PersonID("dave"), "daveframer", "frames-only"),
		"carolframer": app(apitest.PersonID("carol"), "carolframer", "frames-only"),
	}
	list["framer-read"].APIAccess = model.APIAccessRead
	list["shared"].Sharing = model.Sharing{Access: model.AccessSignedIn}
	jobTpl := apitest.JobTemplateObj()
	jobTpl.Spec.APIToken = true
	objs := []any{
		tpl("frames-only", func(s *model.TemplateSpec) { s.AgentFrames = true }),
		tpl("model-only", func(s *model.TemplateSpec) { s.AgentModel = true }),
		tpl("deploy-only", func(s *model.TemplateSpec) { s.AgentDeploy = true }),
		tpl("trust-only", func(*model.TemplateSpec) {}),
		apitest.AgentTemplate(), jobTpl, apitest.JobObj(apitest.LocalAlice(), "nightly"),
	}
	for _, a := range list {
		objs = append(objs, a)
	}
	o := apitest.Options{
		Engines: apitest.TestEngines(), GroupsMaxAge: framesGroupsMaxAge, AgentTokens: minter,
		People: []apitest.TestPerson{{Username: "bob"}, {Username: "dave"}, apitest.SignedIn("carol", time.Now().Add(-2*framesGroupsMaxAge))},
		Frames: config.FramesCfg{Enabled: true, URL: fake.URL, Timeout: metav1.Duration{Duration: 5 * time.Second}, Service: "frames"},
		Mcp:    true, Connectors: true, PublicURL: "https://tapas.example.org",
	}
	if change != nil {
		change(&o)
	}
	f := apitest.New(t, o, objs...)
	f.LoginAlice() // her person record, which her tokens name
	for _, a := range list {
		*a = *f.GetWorkspace(a.Owner, a.Name)
	}
	ctx := context.Background()
	if _, err := f.Db.Apps().SetTrust(ctx, model.Actor{Person: apitest.LocalAlice()}, list["trustee"].ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if f.AgentTokens != nil {
		for person, offline := range map[string]string{apitest.LocalAlice(): "off-alice", apitest.PersonID("bob"): "off-bob"} {
			if err := f.AgentTokens.Keep(ctx, person, offline); err != nil {
				t.Fatal(err)
			}
		}
	}
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	return &framesFixture{Fixture: f, fake: fake, minter: minter, url: s.URL, apps: list}
}

func (f *framesFixture) personal(scope token.Scope) string {
	f.T.Helper()
	text, _, err := f.Tokens.Create(context.Background(), model.Actor{Person: apitest.LocalAlice()}, token.Token{Name: "laptop", Owner: apitest.LocalAlice(), Scope: scope})
	if err != nil {
		f.T.Fatal(err)
	}
	return text
}

func (f *framesFixture) jobToken() string {
	f.T.Helper()
	job, err := f.Db.Jobs().GetByOwnerName(context.Background(), apitest.LocalAlice(), "nightly")
	if err != nil {
		f.T.Fatal(err)
	}
	text, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, token.Token{
		Name: "job nightly", Owner: job.Owner, Scope: token.ScopeReadWrite, Job: job.ID,
	})
	if err != nil {
		f.T.Fatal(err)
	}
	return text
}

// mcp is f as an MCP fixture, signed in as alice in her browser.
func (f *framesFixture) mcp() *mcpFixture {
	return &mcpFixture{Fixture: f.Fixture, url: f.url, alice: f.LoginAlice()}
}

// withRules loads rules (file name to source) as the connector policy.
func withRules(t *testing.T, rules map[string]string) func(*apitest.Options) {
	t.Helper()
	dir := t.TempDir()
	for name, src := range rules {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return func(o *apitest.Options) { o.ConnectorRules = dir }
}

// exampleFramesRules is the shipped example rule: Frames changes need
// approval.
func exampleFramesRules(t *testing.T) map[string]string {
	t.Helper()
	src, err := os.ReadFile("../../deploy/policy/examples/frames.rego")
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{"frames.rego": string(src)}
}

// decidePlan approves or rejects plan id as alice in her browser.
func decidePlan(t *testing.T, m *mcpFixture, id, verb string, want int) apitest.PlanJSON {
	t.Helper()
	w := m.Do("POST", "/api/plans/"+id+"/"+verb, "", m.alice)
	if w.Code != want {
		t.Fatalf("%s: %d %s, want %d", verb, w.Code, w.Body, want)
	}
	return apitest.Decode[apitest.PlanJSON](t, w)
}

// framesCalls is how many tool calls Frames received.
func framesCalls(f *framesFixture) int {
	_, calls := f.fake.seen()
	return len(calls)
}

// framesTools are the frames__ tools tok sees on /mcp.
func framesTools(t *testing.T, m *mcpFixture, tok string) []string {
	t.Helper()
	var out []string
	for name := range toolNames(t, m, tok) {
		if strings.HasPrefix(name, gateway.FramesConnectorSlug+"__") {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// An agent with the Frames cap sees all four of Frames' tools on /mcp:
// the reads marked read only, the writes as proposals.
func TestFramesToolsOnMCP(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	m := f.mcp()
	got := framesTools(t, m, f.AppToken(f.apps["framer"], token.ScopeReadWrite))
	want := []string{"frames__create_frame", "frames__get_frame", "frames__list_frames", "frames__update_frame"}
	if !slices.Equal(got, want) {
		t.Fatalf("tools %v, want %v", got, want)
	}
}

// A read runs at once, with the Frames token of the person whose agent
// asks, and nothing else is needed (Journey 3).
func TestFramesReadsRunAsEachPerson(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	m := f.mcp()
	for app, want := range map[string]string{"framer": "Bearer frames-token-off-alice", "bobframer": "Bearer frames-token-off-bob"} {
		before := len(f.fake.callAuths())
		res, text := callTool(t, m.connect(t, f.AppToken(f.apps[app], token.ScopeReadWrite)), "frames__get_frame", map[string]any{"name": "style"})
		if res.IsError || text != "frames:get_frame" {
			t.Fatalf("%s: get_frame = %v %q", app, res.IsError, text)
		}
		got := f.fake.callAuths()[before:]
		if len(got) != 1 || got[0] != want {
			t.Fatalf("%s: Frames' call came with %q, want %q", app, got, want)
		}
	}
}

// A read-only agent token reads Frames too: Frames' entry in agentTokens
// asks for read (Q77).
func TestAReadOnlyAgentReadsFrames(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	res, text := callTool(t, f.mcp().connect(t, f.AppToken(f.apps["framer-read"], token.ScopeRead)), "frames__list_frames", map[string]any{})
	if res.IsError || text != "frames:list_frames" {
		t.Fatalf("list_frames = %v %q", res.IsError, text)
	}
}

// Only an agent whose private app has the Frames cap reaches Frames: not a
// personal token, a job's, an app without agent caps, an agent with another
// cap, or a shared app. None of them sees a Frames tool, and neither the
// broker nor Frames is asked. A call is answered as any connector's would
// be: an unknown tool for a caller who may use connectors, and for the
// others that their token cannot use connectors. None is told to sign in.
func TestOnlyFramesAgentsReachFrames(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	m := f.mcp()
	mints := f.minter.count()
	noTool, noConnectors := reasons.Msg(reasons.MsgConnectorToolNotFound), reasons.Msg(reasons.MsgConnectorNotForAppTokens)
	for name, c := range map[string]struct{ tok, want string }{
		"a personal token":          {f.personal(token.ScopeReadWrite), noTool},
		"a job's token":             {f.jobToken(), noConnectors},
		"an app without agent caps": {f.AppToken(f.apps["plain"], token.ScopeReadWrite), noConnectors},
		"agentModel only":           {f.AppToken(f.apps["modeller"], token.ScopeReadWrite), noTool},
		"agentDeploy only":          {f.AppToken(f.apps["deployer"], token.ScopeReadWrite), noTool},
		"trusted only":              {f.AppToken(f.apps["trustee"], token.ScopeReadWrite), noTool},
		"a shared agentFrames app":  {f.AppToken(f.apps["shared"], token.ScopeReadWrite), noConnectors},
	} {
		if got := framesTools(t, m, c.tok); len(got) != 0 {
			t.Fatalf("%s sees %v", name, got)
		}
		cs := m.connect(t, c.tok)
		for _, tool := range []string{"frames__get_frame", "frames__update_frame"} {
			if res, text := callTool(t, cs, tool, map[string]any{"name": "style"}); !res.IsError || text != c.want {
				t.Fatalf("%s: %s = %v %q, want %q", name, tool, res.IsError, text, c.want)
			}
		}
	}
	if n := f.minter.count(); n != mints {
		t.Fatalf("the broker minted %d times for refused callers", n-mints)
	}
	if n := framesCalls(f); n != 0 {
		t.Fatalf("Frames was called %d times for refused callers", n)
	}
}

// A person whose last sign-in is older than api.tokens.groupsMaxAge has a
// paused token: Tapas's MCP endpoint refuses it before any connector is
// reached, so nothing is minted and Frames is never called.
func TestAPausedTokenReachesNoFrames(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	mints := f.minter.count()
	req, err := http.NewRequest("POST", f.url+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.AppToken(f.apps["carolframer"], token.ScopeReadWrite))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("carol's paused token got %d, want 401", res.StatusCode)
	}
	if n := f.minter.count(); n != mints {
		t.Fatalf("the broker minted %d times for a paused token", n-mints)
	}
	if auth, _ := f.fake.seen(); len(auth) != 0 {
		t.Fatalf("Frames got %d requests for a paused token", len(auth))
	}
}

// When Frames refuses the token Tapas minted (the usual cause is the
// audience of its agentTokens entry), the agent is told the connector
// failed, not that the person must sign in: signing in would not help.
func TestFramesRefusingTheTokenIsAConnectorFailure(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	f.fake.refuseTokens()
	cs := f.mcp().connect(t, f.AppToken(f.apps["framer"], token.ScopeReadWrite))
	res, text := callTool(t, cs, "frames__get_frame", map[string]any{"name": "style"})
	if !res.IsError || text != "The connector could not be reached or failed. Try again later." {
		t.Fatalf("get_frame = %v %q", res.IsError, text)
	}
}

// A person with no stored agent token sees no Frames tools, and a call
// tells the agent they must sign in to Tapas again (Journey 18).
func TestFramesWithoutAnAgentTokenSaysSignInAgain(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	m := f.mcp()
	tok := f.AppToken(f.apps["daveframer"], token.ScopeReadWrite)
	if got := framesTools(t, m, tok); len(got) != 0 {
		t.Fatalf("dave sees %v", got)
	}
	res, text := callTool(t, m.connect(t, tok), "frames__get_frame", map[string]any{"name": "style"})
	if !res.IsError || text != reasons.Msg(reasons.MsgFramesSignInAgain) {
		t.Fatalf("get_frame = %v %q", res.IsError, text)
	}
	if n := framesCalls(f); n != 0 {
		t.Fatalf("Frames was called %d times", n)
	}
}

// A Frame change waits as a plan and never reaches Frames until its owner
// approves it in the browser. Then Frames gets it once, as the person, and
// a second approval sends nothing.
func TestAFramesChangeIsSentOnceAfterApproval(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, withRules(t, exampleFramesRules(t)))
	m := f.mcp()
	cs := m.connect(t, f.AppToken(f.apps["framer"], token.ScopeReadWrite))
	res, text := callTool(t, cs, "frames__update_frame", map[string]any{"name": "style", "content": "Use the Oxford comma."})
	var held struct{ PlanID, State string }
	if res.IsError || json.Unmarshal([]byte(text), &held) != nil || held.State != "awaiting_approval" {
		t.Fatalf("update_frame: %v %q", res.IsError, text)
	}
	if n := framesCalls(f); n != 0 {
		t.Fatalf("proposing reached Frames %d times", n)
	}
	if p := decidePlan(t, m, held.PlanID, "approve", http.StatusOK); p.State != plans.Applied {
		t.Fatalf("approved: %+v", p)
	}
	_, calls := f.fake.seen()
	auths := f.fake.callAuths()
	if !slices.Equal(calls, []string{"update_frame"}) || auths[len(auths)-1] != "Bearer frames-token-off-alice" {
		t.Fatalf("Frames got %v with %v", calls, auths)
	}
	if args := f.fake.callArguments(); len(args) != 1 || !jsonEqual(json.RawMessage(args[0]), map[string]any{"content": "Use the Oxford comma.", "name": "style"}) {
		t.Fatalf("Frames got the arguments %v, want the ones the person approved", args)
	}
	decidePlan(t, m, held.PlanID, "approve", http.StatusConflict)
	if n := framesCalls(f); n != 1 {
		t.Fatalf("a second approval made %d calls", n)
	}
}

// A change its owner rejects never reaches Frames, and cannot be approved
// afterwards.
func TestARejectedFramesChangeIsNeverSent(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, withRules(t, exampleFramesRules(t)))
	m := f.mcp()
	cs := m.connect(t, f.AppToken(f.apps["framer"], token.ScopeReadWrite))
	res, text := callTool(t, cs, "frames__create_frame", map[string]any{"name": "new"})
	var held struct{ PlanID, State string }
	if res.IsError || json.Unmarshal([]byte(text), &held) != nil || held.State != "awaiting_approval" {
		t.Fatalf("create_frame: %v %q", res.IsError, text)
	}
	if p := decidePlan(t, m, held.PlanID, "reject", http.StatusOK); p.State != plans.Rejected {
		t.Fatalf("rejected: %+v", p)
	}
	decidePlan(t, m, held.PlanID, "approve", http.StatusConflict)
	if n := framesCalls(f); n != 0 {
		t.Fatalf("a rejected change reached Frames %d times", n)
	}
}

// A rule can deny Frames changes outright, while reads go on: the agent is
// told why and Frames is never called for the change.
func TestARuleCanDenyFramesChanges(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, withRules(t, map[string]string{"deny.rego": `package tapas.rules.noframes

# METADATA
# title: No Frames changes
# description: Frames are changed in the Frames app only.
deny contains rego.metadata.rule() if {
	input.where.connector == "frames"
	input.where.mode == "write"
}
`}))
	cs := f.mcp().connect(t, f.AppToken(f.apps["framer"], token.ScopeReadWrite))
	res, text := callTool(t, cs, "frames__create_frame", map[string]any{"name": "new"})
	if !res.IsError || text != reasons.Msg(reasons.MsgConnectorDeniedByPolicy, "Frames are changed in the Frames app only") {
		t.Fatalf("create_frame: %v %q", res.IsError, text)
	}
	if n := framesCalls(f); n != 0 {
		t.Fatalf("a denied change reached Frames %d times", n)
	}
	if res, text := callTool(t, cs, "frames__list_frames", map[string]any{}); res.IsError || text != "frames:list_frames" {
		t.Fatalf("list_frames: %v %q", res.IsError, text)
	}
}
