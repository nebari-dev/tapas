package broker_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

var (
	ctx   = context.Background()
	admin = model.Actor{Person: "admin"}
)

const bearer = "tok-1"

type fixture struct {
	db    *store.Store
	plans *plans.Service
	reg   *registry.Registry
	fake  *connectorstest.Connector
	b     *broker.Broker
	conn  connectors.Connector
	// vault holds the connections when options.vault was set.
	vault *vault.Vault
}

type options struct {
	// vault keeps the connections in a real vault over the fixture's
	// database (fixture.vault) instead of tokens.
	vault     bool
	tokens    connectors.TokenSource
	policy    policy.Checker
	forwarder client.Forwarder
	audit     broker.Auditor
	now       func() time.Time
	// wrap, when set, puts its own connectors, token source and forwarder
	// around the fixture's, as app tools do (internal/appmcp).
	wrap func(broker.Connectors, connectors.TokenSource, client.Forwarder) (broker.Connectors, connectors.TokenSource, client.Forwarder)
}

func newFixture(t *testing.T, o options) *fixture {
	t.Helper()
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	db := storetest.New(t)
	reg := registry.New(registry.Config{DB: db, Seal: key, InternalHosts: []string{"127.0.0.1"}})
	fake := connectorstest.NewConnector(t, bearer)
	conn, err := reg.Create(ctx, admin, registry.Input{
		Slug: "fake", Name: "Fake", URL: fake.URL, Enabled: true,
		AllowedGroups: []string{"sales"}, ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolRead},
	})
	if err != nil {
		t.Fatal(err)
	}
	var v *vault.Vault
	if o.vault {
		v = vault.New(vault.Config{DB: db, Seal: key})
		o.tokens = v
	}
	if o.tokens == nil {
		o.tokens = connectorstest.StaticToken(bearer)
	}
	if o.forwarder == nil {
		o.forwarder = &client.Client{HTTP: &http.Client{}}
	}
	if o.audit == nil {
		o.audit = db.Audit()
	}
	if o.policy == nil {
		o.policy = allowAll{}
	}
	ps := &plans.Service{DB: db}
	var conns broker.Connectors = reg
	if o.wrap != nil {
		conns, o.tokens, o.forwarder = o.wrap(conns, o.tokens, o.forwarder)
	}
	b := broker.New(broker.Config{
		Connectors: conns, Forwarder: o.forwarder, Tokens: o.tokens, Policy: o.policy, Audit: o.audit,
		PublicURL: "https://tapas.example.org", Now: o.now,
		Plans: ps, HoldPoll: 5 * time.Millisecond, HoldPing: 20 * time.Millisecond,
	})
	return &fixture{db: db, plans: ps, reg: reg, fake: fake, b: b, conn: conn.Connector, vault: v}
}

func alice() connectors.Caller {
	return connectors.Caller{
		Principal: authz.Principal{ID: "alice", Groups: []string{"sales"}}, Roles: []authz.Role{authz.RoleMember},
		Token: token.Token{ID: "t-1", Owner: "alice"}, Client: "claude-code",
	}
}

func names(tools []*sdk.Tool) map[string]*sdk.Tool {
	out := map[string]*sdk.Tool{}
	for _, t := range tools {
		out[t.Name] = t
	}
	return out
}

func text(t *testing.T, res *sdk.CallToolResult) string {
	t.Helper()
	if res == nil || len(res.Content) != 1 {
		t.Fatalf("result %+v", res)
	}
	return res.Content[0].(*sdk.TextContent).Text
}

func call(t *testing.T, f *fixture, c connectors.Caller, name, args string) *sdk.CallToolResult {
	t.Helper()
	res, ok := f.b.Call(ctx, c, name, json.RawMessage(args))
	if !ok {
		t.Fatalf("%s was not taken as a connector tool", name)
	}
	return res
}

func TestToolsAreNamespacedAndMarkedByTheAdminsModes(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	tools := names(f.b.Tools(ctx, alice()))
	echo, post := tools["fake__echo"], tools["fake__post"]
	if len(tools) != 2 || echo == nil || post == nil {
		t.Fatalf("tools %v", tools)
	}
	if !strings.HasPrefix(echo.Description, "Fake: ") || echo.Annotations == nil || !echo.Annotations.ReadOnlyHint {
		t.Errorf("echo %+v %+v", echo, echo.Annotations)
	}
	// post has no mode, so it is a write, whatever the connector claims.
	if post.Annotations == nil || post.Annotations.ReadOnlyHint || !strings.Contains(post.Description, "Proposes the change only") {
		t.Errorf("post %+v %+v", post, post.Annotations)
	}
	in := registry.Input{
		Slug: "fake", Name: "Fake", URL: f.fake.URL, Enabled: true, Rev: f.conn.Rev,
		AllowedGroups: []string{"sales"}, ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolRead, "post": connectors.ToolOff},
	}
	if _, err := f.reg.Update(ctx, admin, f.conn.ID, in); err != nil {
		t.Fatal(err)
	}
	if tools := names(f.b.Tools(ctx, alice())); len(tools) != 1 || tools["fake__echo"] == nil {
		t.Fatalf("with post off: %v", tools)
	}
	res := call(t, f, alice(), "fake__post", `{}`)
	if !res.IsError || text(t, res) != reasons.Msg(reasons.MsgConnectorToolNotFound) || len(f.fake.Calls()) != 0 {
		t.Fatalf("calling an off tool: %+v", res)
	}
}

// The upstream list is cached per connector revision and subject: a second
// tools/list does not reach the connector, a saved change does.
func TestTheUpstreamListIsCachedPerRevision(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	f.b.Tools(ctx, alice())
	f.b.Tools(ctx, alice())
	if n := f.fake.Lists(); n != 1 {
		t.Fatalf("listed %d times", n)
	}
	// A call lists the tools in its own session, so the SDK knows which
	// arguments to send as headers; that is not the cached list.
	call(t, f, alice(), "fake__echo", `{}`)
	before := f.fake.Lists()
	in := registry.Input{
		Slug: "fake", Name: "Renamed", URL: f.fake.URL, Enabled: true, Rev: f.conn.Rev,
		AllowedGroups: []string{"sales"}, ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolRead},
	}
	if _, err := f.reg.Update(ctx, admin, f.conn.ID, in); err != nil {
		t.Fatal(err)
	}
	f.b.Tools(ctx, alice())
	if n := f.fake.Lists(); n != before+1 {
		t.Fatalf("after a change listed %d times", n-before)
	}
}

func TestAReadIsForwardedWithTheConnectionsToken(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	res := call(t, f, alice(), "fake__echo", `{"text":"hello"}`)
	if res.IsError || text(t, res) != `{"text":"hello"}` {
		t.Fatalf("echo %+v", res)
	}
	calls := f.fake.Calls()
	if len(calls) != 1 || calls[0].Tool != "echo" || calls[0].Bearer != bearer {
		t.Fatalf("calls %+v", calls)
	}
}

// A write becomes a plan, checked by the connector-call action as the
// caller, and never reaches the connector.
func TestAWriteBecomesAPlan(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	var planned actions.Planned
	c := writer()
	c.Propose = func(ctx context.Context, p actions.Proposal) (connectors.Proposed, error) {
		pl, err := as(f, c).Plan(ctx, p)
		if err != nil {
			return connectors.Proposed{}, &connectors.ProposalRefused{Text: err.Error()}
		}
		planned = pl
		return connectors.Proposed{ID: "h-1", ApproveURL: "https://tapas.example.org/approvals/h-1"}, nil
	}
	res := call(t, f, c, "fake__post", `{"text": "hello"}`)
	if res.IsError || text(t, res) != `{"approveUrl":"https://tapas.example.org/approvals/h-1","planId":"h-1","state":"awaiting_approval"}` {
		t.Fatalf("post %+v", res)
	}
	if planned.Target != "fake__post" || planned.Params["arguments"] != `{"text":"hello"}` || len(f.fake.Calls()) != 0 {
		t.Fatalf("planned %+v, calls %v", planned, f.fake.Calls())
	}
}

// The agent is asked to say what a write does for the person approving it;
// its words go to the plan, and neither the policy nor the connector gets
// them. What it leaves out is left out of nothing else.
func TestAWriteIsPutInWordsByItsAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	tools := names(f.b.Tools(ctx, alice()))
	asks := func(name string) bool {
		raw, _ := json.Marshal(tools[name].InputSchema)
		var s struct {
			Properties map[string]any
			Required   []string
		}
		_ = json.Unmarshal(raw, &s)
		return s.Properties["approval_text"] != nil && slices.Contains(s.Required, "approval_text")
	}
	if !asks("fake__post") || asks("fake__echo") {
		t.Fatalf("post asks %v, echo asks %v", asks("fake__post"), asks("fake__echo"))
	}
	for args, want := range map[string][2]string{
		`{"text": "a <b>", "approval_text": "Post \"a\" to all", "n": 12345678901234567890}`: {`{"text":"a <b>","n":12345678901234567890}`, `Post "a" to all`},
		`{"text":"a"}`:          {`{"text":"a"}`, ""},
		`{"approval_text":"x"}`: {`{}`, "x"},
	} {
		var got actions.Proposal
		c := writer()
		c.Propose = func(ctx context.Context, p actions.Proposal) (connectors.Proposed, error) {
			pl, err := as(f, c).Plan(ctx, p)
			got = pl.Proposal
			return connectors.Proposed{ID: "h-1"}, err
		}
		if res := call(t, f, c, "fake__post", args); res.IsError || got.Params["arguments"] != want[0] || got.Params[actions.WordsParam] != want[1] {
			t.Errorf("%s became %+v", args, got.Params)
		}
	}
}

// A read the policy wants approved becomes a plan too.
func TestAReadThePolicyWantsApprovedBecomesAPlan(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{policy: &phased{ask: policy.PhaseRead}})
	c := proposing(writer())
	c.Propose = planWith(f)
	if res := call(t, f, c, "fake__echo", `{}`); res.IsError || !strings.Contains(text(t, res), "awaiting_approval") || len(f.fake.Calls()) != 0 {
		t.Fatalf("echo %+v, calls %v", res, f.fake.Calls())
	}
}

// proposing is c with a way to propose; planWith replaces it in a test.
func proposing(c connectors.Caller) connectors.Caller {
	c.Propose = func(context.Context, actions.Proposal) (connectors.Proposed, error) {
		return connectors.Proposed{}, errors.New("unset")
	}
	return c
}

// planWith proposes by planning with f's action as the proposal's caller
// would, answering the plan handle h-1.
func planWith(f *fixture) func(context.Context, actions.Proposal) (connectors.Proposed, error) {
	return func(ctx context.Context, p actions.Proposal) (connectors.Proposed, error) {
		if _, err := as(f, writer()).Plan(ctx, p); err != nil {
			return connectors.Proposed{}, &connectors.ProposalRefused{Text: err.Error()}
		}
		return connectors.Proposed{ID: "h-1", ApproveURL: "https://tapas.example.org/approvals/h-1"}, nil
	}
}

func TestOnlyConnectorNamesAreTaken(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	if res, ok := f.b.Call(ctx, alice(), "list_workspaces", nil); ok || res != nil {
		t.Fatalf("took a Tapas tool: %v", res)
	}
}

// A disabled connector, one the caller's groups may not use, an unknown
// connector and an unknown tool all answer the same, so a caller cannot
// tell which connectors exist.
func TestUnusableConnectorsLookLikeUnknownTools(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	bob := alice()
	bob.Principal = authz.Principal{ID: "bob", Groups: []string{"support"}}
	if tools := f.b.Tools(ctx, bob); len(tools) != 0 {
		t.Fatalf("bob sees %v", names(tools))
	}
	notFound := reasons.Msg(reasons.MsgConnectorToolNotFound)
	for _, c := range []struct {
		caller connectors.Caller
		name   string
	}{{bob, "fake__echo"}, {alice(), "nope__echo"}, {alice(), "fake__nope"}, {alice(), "Fake__echo"}} {
		if res := call(t, f, c.caller, c.name, `{}`); !res.IsError || text(t, res) != notFound {
			t.Errorf("%s as %s: %+v", c.name, c.caller.Principal.ID, res)
		}
	}
	in := registry.Input{
		Slug: "fake", Name: "Fake", URL: f.fake.URL, Enabled: false, Rev: f.conn.Rev,
		AllowedGroups: []string{"sales"}, ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolRead},
	}
	if _, err := f.reg.Update(ctx, admin, f.conn.ID, in); err != nil {
		t.Fatal(err)
	}
	if tools := f.b.Tools(ctx, alice()); len(tools) != 0 {
		t.Fatalf("disabled connector lists %v", names(tools))
	}
	if res := call(t, f, alice(), "fake__echo", `{}`); text(t, res) != notFound {
		t.Fatalf("disabled connector: %+v", res)
	}
	if len(f.fake.Calls()) != 0 {
		t.Fatalf("calls %v", f.fake.Calls())
	}
}

// A plain app's token sees no connector tools and is told why on a call;
// a coding agent's app token may use them.
func TestOnlyPersonalAndAgentTokens(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	app := alice()
	app.Token.App = &token.App{Namespace: "ns", Name: "helper-1", Short: "helper"}
	if tools := f.b.Tools(ctx, app); len(tools) != 0 {
		t.Fatalf("app token sees %v", names(tools))
	}
	if res := call(t, f, app, "fake__echo", `{}`); text(t, res) != reasons.Msg(reasons.MsgConnectorNotForAppTokens) {
		t.Fatalf("app token: %+v", res)
	}
	app.AgentApp, app.Agent = true, "helper"
	if res := call(t, f, app, "fake__echo", `{}`); res.IsError {
		t.Fatalf("agent token: %+v", res)
	}
}

// A caller with no token is a browser session: connector tools are made
// by agents, and the refusal says so rather than blaming an app's token.
func TestABrowserSessionIsToldConnectorToolsAreForAgents(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	session := alice()
	session.Token = token.Token{}
	if res := call(t, f, session, "fake__echo", `{}`); text(t, res) != reasons.Msg(reasons.MsgConnectorForAgents) || len(f.fake.Calls()) != 0 {
		t.Fatalf("session: %+v", res)
	}
}

func TestNotConnectedShowsNoToolsAndSaysWhereToConnect(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{tokens: connectorstest.StaticToken("")})
	if tools := f.b.Tools(ctx, alice()); len(tools) != 0 {
		t.Fatalf("tools %v", names(tools))
	}
	res := call(t, f, alice(), "fake__echo", `{}`)
	if want := reasons.Msg(reasons.MsgConnectorNotConnected, "Fake", "https://tapas.example.org/settings/connections"); text(t, res) != want {
		t.Fatalf("got %q", text(t, res))
	}
}

// allowAll allows every call: the fixture's policy unless a test sets one.
type allowAll struct{}

func (allowAll) Check(context.Context, policy.Input) (policy.Decision, error) {
	return policy.Decision{Effect: policy.Allow}, nil
}

// A broker given no policy denies every call: there is no allow-all
// default.
func TestNoPolicyDeniesEveryCall(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	b := broker.New(broker.Config{
		Connectors: f.reg, Forwarder: &client.Client{HTTP: &http.Client{}}, Tokens: connectorstest.StaticToken(bearer), Audit: f.db.Audit(),
	})
	res, _ := b.Call(ctx, alice(), "fake__echo", json.RawMessage(`{}`))
	if !res.IsError || !strings.Contains(text(t, res), "policy") || len(f.fake.Calls()) != 0 {
		t.Fatalf("no policy: %+v, calls %v", res, f.fake.Calls())
	}
}

type denyAll struct{ seen *policy.Input }

func (d denyAll) Check(_ context.Context, in policy.Input) (policy.Decision, error) {
	*d.seen = in
	return policy.Decision{Effect: policy.Deny, Reason: "Reads of fake are off today."}, nil
}

type failing struct{}

func (failing) Check(context.Context, policy.Input) (policy.Decision, error) {
	return policy.Decision{}, errors.New("policy server down")
}

func TestPolicyIsAskedBeforeARead(t *testing.T) {
	t.Parallel()
	var seen policy.Input
	f := newFixture(t, options{policy: denyAll{&seen}})
	res := call(t, f, alice(), "fake__echo", `{"text":"hello"}`)
	if !res.IsError || !strings.Contains(text(t, res), "Reads of fake are off today") || len(f.fake.Calls()) != 0 {
		t.Fatalf("denied read %+v", res)
	}
	// Marked, so a client tells it from a failure without reading the text.
	if m, ok := res.StructuredContent.(map[string]any); !ok || m["outcome"] != broker.DeniedOutcome || m["message"] != text(t, res) {
		t.Fatalf("denied read's structured content %#v", res.StructuredContent)
	}
	want := policy.Input{
		Checkpoint: policy.CheckpointToolCall, Phase: policy.PhaseRead,
		Who:   policy.Who{Person: "alice", Groups: []string{"sales"}},
		Agent: policy.Agent{Token: "t-1"}, // not the client's own name for itself: it chooses it
		Where: policy.Where{Connector: "fake", Tool: "echo", Mode: "read"},
		What:  policy.What{Arguments: json.RawMessage(`{"text":"hello"}`)},
	}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("policy saw\n %+v\nwant %+v", seen, want)
	}
	f = newFixture(t, options{policy: failing{}})
	if res := call(t, f, alice(), "fake__echo", `{}`); !res.IsError || len(f.fake.Calls()) != 0 {
		t.Fatalf("failing policy %+v", res)
	}
}

func TestArgumentsMustBeASmallJSONObject(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	big := `{"text":"` + strings.Repeat("x", broker.MaxArguments) + `"}`
	// A name given twice, at any depth, is refused: the policy and the
	// connector could each read a different one of the two values. So is a
	// pair of names that differ only by case or a case-folding look-alike
	// (a decoder that folds case reads them as one), and a name holding an
	// invisible, control or direction character, which a person approving
	// could not see.
	for _, args := range []string{
		`[1]`, `"x"`, `null`, `{`, big,
		`{"text":"a","text":"b"}`, `{"q":{"a":1,"a":2}}`, `{"l":[{"a":1,"a":2}]}`,
		`{"to":"a","To":"b"}`, `{"scope":1,"\u017fcope":2}`, `{"k":1,"\u212a":2}`, `{"q":{"ab":1,"AB":2}}`,
		`{"amount\u200b":5}`, `{"a\u202e":1}`, `{"a\u0007":1}`, `{"a\u2028":1}`,
	} {
		if res := call(t, f, alice(), "fake__echo", args); !res.IsError {
			t.Errorf("%.20s: %+v", args, res)
		}
	}
	if res := call(t, f, alice(), "fake__echo", ``); res.IsError {
		t.Fatalf("no arguments: %+v", res)
	}
	if len(f.fake.Calls()) != 1 {
		t.Fatalf("calls %d", len(f.fake.Calls()))
	}
}

// A connector that fails to list is left out; the others still are listed.
func TestAFailingConnectorIsLeftOutOfTheList(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	broken := connectorstest.NewConnector(t, "other-token")
	if _, err := f.reg.Create(ctx, admin, registry.Input{
		Slug: "broken", Name: "Broken", URL: broken.URL, Enabled: true, AllowedGroups: []string{"*"},
	}); err != nil {
		t.Fatal(err)
	}
	if tools := names(f.b.Tools(ctx, alice())); len(tools) != 2 || tools["fake__echo"] == nil {
		t.Fatalf("tools %v", tools)
	}
}

func TestATimeoutIsAToolError(t *testing.T) {
	t.Parallel()
	key, _ := secrets.NewKey()
	db := storetest.New(t)
	reg := registry.New(registry.Config{DB: db, Seal: key, InternalHosts: []string{"127.0.0.1"}})
	fake := connectorstest.NewConnector(t, bearer)
	if _, err := reg.Create(ctx, admin, registry.Input{
		Slug: "fake", Name: "Fake", URL: fake.URL, Enabled: true, AllowedGroups: []string{"sales"},
		ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolRead},
	}); err != nil {
		t.Fatal(err)
	}
	b := broker.New(broker.Config{
		Connectors: reg, Forwarder: &client.Client{HTTP: &http.Client{}, CallTimeout: 100e6}, Tokens: connectorstest.StaticToken(bearer),
		Audit: db.Audit(), Policy: allowAll{},
	})
	fake.Hang(true)
	res, _ := b.Call(ctx, alice(), "fake__echo", json.RawMessage(`{}`))
	if !res.IsError || !strings.Contains(text(t, res), "in time") {
		t.Fatalf("hang %+v", res)
	}
}

// rotating is a token source whose token a connector may have stopped
// taking; Invalidate puts the good one back.
type rotating struct {
	current     string
	invalidated []string
}

func (r *rotating) Token(context.Context, connectors.Connector, string) (string, error) {
	return r.current, nil
}

func (r *rotating) Invalidate(_ context.Context, _ connectors.Connector, _, refused string) error {
	r.invalidated = append(r.invalidated, refused)
	r.current = bearer
	return nil
}

// A connector that refuses the token gets one fresh token and one retry.
func TestA401RefreshesTheTokenAndRetriesOnce(t *testing.T) {
	t.Parallel()
	src := &rotating{current: bearer}
	f := newFixture(t, options{tokens: src})
	if tools := f.b.Tools(ctx, alice()); len(tools) == 0 {
		t.Fatal("no tools")
	}
	src.current = "tok-revoked"
	res := call(t, f, alice(), "fake__echo", `{"n":1}`)
	if res.IsError || text(t, res) != `{"n":1}` {
		t.Fatalf("echo %+v", res)
	}
	if len(src.invalidated) != 1 || src.invalidated[0] != "tok-revoked" {
		t.Fatalf("invalidated %v", src.invalidated)
	}
	if calls := f.fake.Calls(); len(calls) != 1 || calls[0].Bearer != bearer {
		t.Fatalf("calls %+v", calls)
	}

	// Still refused after the retry: not connected, after one more
	// invalidation and no more.
	f.fake.Unauthorized(true)
	res = call(t, f, alice(), "fake__echo", `{}`)
	if want := reasons.Msg(reasons.MsgConnectorNotConnected, "Fake", "https://tapas.example.org/settings/connections"); !res.IsError || text(t, res) != want {
		t.Fatalf("got %+v", res)
	}
	if len(src.invalidated) != 2 {
		t.Fatalf("invalidated %v", src.invalidated)
	}
}

// A token the connector refuses while the tool list is not cached yet is
// replaced as on a call: the list is tried once more with the new token,
// which the call then uses.
func TestARefusedTokenOnAColdListIsReplaced(t *testing.T) {
	t.Parallel()
	src := &rotating{current: "tok-revoked"}
	f := newFixture(t, options{tokens: src})
	res := call(t, f, alice(), "fake__echo", `{"n":1}`)
	if res.IsError || text(t, res) != `{"n":1}` {
		t.Fatalf("echo %+v", res)
	}
	if len(src.invalidated) != 1 || src.invalidated[0] != "tok-revoked" {
		t.Fatalf("invalidated %v", src.invalidated)
	}
	if calls := f.fake.Calls(); len(calls) != 1 || calls[0].Bearer != bearer {
		t.Fatalf("calls %+v", calls)
	}

	src = &rotating{current: "tok-revoked"}
	f = newFixture(t, options{tokens: src})
	if tools := names(f.b.Tools(ctx, alice())); len(tools) != 2 || len(src.invalidated) != 1 {
		t.Fatalf("tools %v, invalidated %v", tools, src.invalidated)
	}
}

// Still refused after the retry, the list answers not connected with
// where to connect again, not that the connector could not be reached.
func TestARefusedTokenOnAColdListSaysToConnect(t *testing.T) {
	t.Parallel()
	src := &rotating{current: bearer}
	f := newFixture(t, options{tokens: src})
	f.fake.Unauthorized(true)
	res := call(t, f, alice(), "fake__echo", `{}`)
	if want := reasons.Msg(reasons.MsgConnectorNotConnected, "Fake", "https://tapas.example.org/settings/connections"); !res.IsError || text(t, res) != want {
		t.Fatalf("got %+v", res)
	}
	if len(src.invalidated) != 1 {
		t.Fatalf("invalidated %v", src.invalidated)
	}
}

// perPerson is a token source with a token for some subjects only; it
// records whose token was asked for.
type perPerson struct {
	mu     sync.Mutex
	tokens map[string]string
	asked  []string
}

func (p *perPerson) Token(_ context.Context, _ connectors.Connector, subject string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, subject)
	if t, ok := p.tokens[subject]; ok {
		return t, nil
	}
	return "", connectors.ErrNotConnected
}

// A call always uses the caller's own connection: one with no person, left
// from before, is never asked for, so someone who did not connect is not
// connected.
func TestACallUsesTheCallersOwnConnection(t *testing.T) {
	t.Parallel()
	tokens := &perPerson{tokens: map[string]string{"alice": bearer, "": bearer}}
	f := newFixture(t, options{tokens: tokens})
	bob := alice()
	bob.Principal.ID, bob.Token = "bob", token.Token{ID: "t-2", Owner: "bob"}
	if tools := names(f.b.Tools(ctx, bob)); len(tools) != 0 {
		t.Fatalf("bob, not connected, sees tools %v", tools)
	}
	if res := call(t, f, bob, "fake__echo", `{"text":"hi"}`); !res.IsError || !strings.Contains(text(t, res), "connect") {
		t.Fatalf("bob's call = %+v, want not connected", res)
	}
	if res := call(t, f, alice(), "fake__echo", `{"text":"hi"}`); res.IsError {
		t.Fatalf("alice's call = %+v", res)
	}
	tokens.mu.Lock()
	defer tokens.mu.Unlock()
	for _, s := range tokens.asked {
		if s != "alice" && s != "bob" {
			t.Fatalf("asked for the token of %q; want only the caller's own (%v)", s, tokens.asked)
		}
	}
}

// A tool the admin never set runs at once for an agent when the connector
// says it only reads, as GitHub's get_me on a connector enabled before the
// catalogue named it (openteams-ai/powershift#12). One the admin set to
// write still becomes a plan.
func TestAnUnsetToolThatOnlyReadsRunsAtOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	f.fake.AddTool("get_me", false)
	f.fake.AddTool("whoami", false)
	in := registry.Input{
		Slug: "fake", Name: "Fake", URL: f.fake.URL, Enabled: true, Rev: f.conn.Rev,
		AllowedGroups: []string{"sales"}, ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolRead, "whoami": connectors.ToolWrite},
	}
	if _, err := f.reg.Update(ctx, admin, f.conn.ID, in); err != nil {
		t.Fatal(err)
	}
	tools := names(f.b.Tools(ctx, alice()))
	if me := tools["fake__get_me"]; me == nil || !me.Annotations.ReadOnlyHint || strings.Contains(me.Description, "Proposes the change only") {
		t.Fatalf("get_me offered as %+v", me)
	}
	if who := tools["fake__whoami"]; who == nil || who.Annotations.ReadOnlyHint {
		t.Fatalf("whoami offered as %+v", who)
	}
	if res := call(t, f, alice(), "fake__get_me", `{"x":1}`); res.IsError || text(t, res) != `{"x":1}` {
		t.Fatalf("get_me %+v", res)
	}
	c := proposing(writer())
	c.Propose = planWith(f)
	if res := call(t, f, c, "fake__whoami", `{}`); res.IsError || !strings.Contains(text(t, res), "awaiting_approval") {
		t.Fatalf("whoami %+v", res)
	}
	if calls := f.fake.Calls(); len(calls) != 1 || calls[0].Tool != "get_me" {
		t.Fatalf("calls %+v", calls)
	}
}
