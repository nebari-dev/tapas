package authn_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/identity"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// agentRequestPath is a test route under /api/ whose handler calls
// authn.AgentRequest and says what it built.
const agentRequestPath = "/api/test/agent-request"

// agentRequestJSON is what the test route answers: the request built, or
// whether the error was ErrNoAgent and its text.
type agentRequestJSON struct {
	Person, Kind, ID, Service, TokenScope string
	NoAgent                               bool
	Err                                   string
}

// agentRequestFixture is a gateway with the test route and alice's and bob's
// apps:
//   - coder, deployer, modeller, trustee, framer: private apps of
//     coding-agent templates (both caps, agentDeploy only, agentModel only,
//     trusted only, agentFrames only);
//   - reader: a private coder app with read API access;
//   - shared: a coder app shared with everyone signed in;
//   - plain: an app of a template with an API token and no agent caps;
//   - bobcoder: bob's private coder app;
//   - carolcoder: the private coder app of carol, who last signed in
//     longer ago than api.tokens.groupsMaxAge;
//
// and alice's job nightly, whose template gives its runs a token.
type agentRequestFixture struct {
	*apitest.Fixture
	alice *http.Cookie
	apps  map[string]*model.App
	job   model.Job
}

func newAgentRequestFixture(t *testing.T) agentRequestFixture {
	t.Helper()
	tpl := func(name string, deploy, mdl bool) *model.Template {
		x := apitest.CodingAgentTemplate()
		x.Name, x.Spec.DisplayName, x.Spec.AgentDeploy, x.Spec.AgentModel = name, name, deploy, mdl
		return x
	}
	app := func(owner, short, template string) *model.App {
		a := gatewaytest.Workspace(short, owner, short)
		a.Template = template
		return a
	}
	apps := map[string]*model.App{
		"coder":      app(apitest.LocalAlice(), "coder", "coder"),
		"deployer":   app(apitest.LocalAlice(), "deployer", "deploy-only"),
		"modeller":   app(apitest.LocalAlice(), "modeller", "model-only"),
		"trustee":    app(apitest.LocalAlice(), "trustee", "trust-only"),
		"framer":     app(apitest.LocalAlice(), "framer", "frames-only"),
		"reader":     app(apitest.LocalAlice(), "reader", "coder"),
		"shared":     app(apitest.LocalAlice(), "shared", "coder"),
		"plain":      app(apitest.LocalAlice(), "plain", "agent"),
		"bobcoder":   app(apitest.PersonID("bob"), "bobcoder", "coder"),
		"carolcoder": app(apitest.PersonID("carol"), "carolcoder", "coder"),
	}
	apps["reader"].APIAccess = model.APIAccessRead
	apps["shared"].Sharing = model.Sharing{Access: model.AccessSignedIn}
	framesOnly := tpl("frames-only", false, false)
	framesOnly.Spec.AgentFrames = true
	jobTpl := apitest.JobTemplateObj()
	jobTpl.Spec.APIToken = true
	objs := []any{
		apitest.CodingAgentTemplate(), tpl("deploy-only", true, false), tpl("model-only", false, true), tpl("trust-only", false, false), framesOnly,
		apitest.AgentTemplate(), jobTpl, apitest.JobObj(apitest.LocalAlice(), "nightly"),
	}
	for _, a := range apps {
		objs = append(objs, a)
	}
	people := []apitest.TestPerson{{Username: "bob"}, apitest.SignedIn("carol", time.Now().Add(-2*fixtureGroupsMaxAge))}
	f := apitest.New(t, apitest.Options{Engines: apitest.TestEngines(), People: people, GroupsMaxAge: fixtureGroupsMaxAge}, objs...)
	huma.Register(f.Srv.API, huma.Operation{OperationID: "testAgentRequest", Method: http.MethodGet, Path: agentRequestPath},
		func(ctx context.Context, _ *struct{}) (*struct{ Body agentRequestJSON }, error) {
			req, err := authn.AgentRequest(ctx, "frames")
			out := &struct{ Body agentRequestJSON }{Body: agentRequestJSON{
				Person: req.Person, Kind: req.Agent.Kind, ID: req.Agent.ID, Service: req.Service, TokenScope: string(req.TokenScope),
			}}
			if err != nil {
				out.Body.NoAgent, out.Body.Err = errors.Is(err, authn.ErrNoAgent), err.Error()
			}
			return out, nil
		})
	alice := f.LoginAlice()
	for _, a := range apps {
		*a = *f.GetWorkspace(a.Owner, a.Name)
	}
	if _, err := f.Db.Apps().SetTrust(context.Background(), model.Actor{Person: apitest.LocalAlice()}, apps["trustee"].ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	job, err := f.Db.Jobs().GetByOwnerName(context.Background(), apitest.LocalAlice(), "nightly")
	if err != nil {
		t.Fatal(err)
	}
	return agentRequestFixture{Fixture: f, alice: alice, apps: apps, job: job}
}

// ask calls the test route with the bearer token text (none when "") and the
// cookie c (none when nil).
func (f agentRequestFixture) ask(text string, c *http.Cookie) agentRequestJSON {
	f.T.Helper()
	rec := f.Do("GET", agentRequestPath, "", c)
	if text != "" {
		rec = f.Bearer("GET", agentRequestPath, "", text, c)
	}
	if rec.Code != http.StatusOK {
		f.T.Fatalf("the test route: %d %s", rec.Code, rec.Body)
	}
	got := apitest.Decode[agentRequestJSON](f.T, rec)
	if text != "" && strings.Contains(rec.Body.String(), text) {
		f.T.Fatal("the answer carries the token")
	}
	return got
}

func (f agentRequestFixture) personal(owner string, scope token.Scope) string {
	f.T.Helper()
	text, _, err := f.Tokens.Create(context.Background(), model.Actor{Person: owner}, token.Token{Name: "laptop", Owner: owner, Scope: scope})
	if err != nil {
		f.T.Fatal(err)
	}
	return text
}

func (f agentRequestFixture) jobToken() string {
	f.T.Helper()
	text, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, token.Token{
		Name: "job nightly", Owner: f.job.Owner, Scope: token.ScopeReadWrite, Job: f.job.ID,
	})
	if err != nil {
		f.T.Fatal(err)
	}
	return text
}

// agentID is the Agent.ID AgentRequest gives the app's token.
func agentID(a *model.App) string { return a.Namespace + "/" + a.ObjectName() }

// AgentRequest builds a request only for the token of a coding agent's app
// (Q38, Q45, Q57): the person and the agent come from that token, and its
// scope rides along (Q67). Everything else is ErrNoAgent with nothing built.
func TestAgentRequestOnlyForACodingAgentsAppToken(t *testing.T) {
	t.Parallel()
	f := newAgentRequestFixture(t)
	alice, bob := apitest.LocalAlice(), apitest.PersonID("bob")
	built := func(person, app string, scope token.Scope) agentRequestJSON {
		return agentRequestJSON{Person: person, Kind: agenttoken.AgentApp, ID: agentID(f.apps[app]), Service: "frames", TokenScope: string(scope)}
	}
	for _, tc := range []struct {
		name   string
		bearer func() string
		cookie *http.Cookie
		want   agentRequestJSON // zero: ErrNoAgent
	}{
		{name: "a coding agent's app token", bearer: func() string { return f.AppToken(f.apps["coder"], token.ScopeReadWrite) },
			want: built(alice, "coder", token.ScopeReadWrite)},
		{name: "an agent with agentDeploy only", bearer: func() string { return f.AppToken(f.apps["deployer"], token.ScopeReadWrite) },
			want: built(alice, "deployer", token.ScopeReadWrite)},
		{name: "an agent with agentModel only", bearer: func() string { return f.AppToken(f.apps["modeller"], token.ScopeReadWrite) },
			want: built(alice, "modeller", token.ScopeReadWrite)},
		{name: "an agent its owner trusts and nothing else", bearer: func() string { return f.AppToken(f.apps["trustee"], token.ScopeReadWrite) },
			want: built(alice, "trustee", token.ScopeReadWrite)},
		{name: "an agent with agentFrames only", bearer: func() string { return f.AppToken(f.apps["framer"], token.ScopeReadWrite) },
			want: built(alice, "framer", token.ScopeReadWrite)},
		{name: "the token's scope rides along", bearer: func() string { return f.AppToken(f.apps["reader"], token.ScopeRead) },
			want: built(alice, "reader", token.ScopeRead)},
		{name: "bob's agent with alice's cookie is bob's", bearer: func() string { return f.AppToken(f.apps["bobcoder"], token.ScopeReadWrite) }, cookie: f.alice,
			want: built(bob, "bobcoder", token.ScopeReadWrite)},
		{name: "a browser session", cookie: f.alice},
		{name: "a personal API token", bearer: func() string { return f.personal(alice, token.ScopeReadWrite) }},
		{name: "a personal admin token", bearer: func() string { return f.personal(alice, token.ScopeAdmin) }},
		{name: "a shared app's token", bearer: func() string { return f.AppToken(f.apps["shared"], token.ScopeReadWrite) }},
		{name: "a non-agent app's token", bearer: func() string { return f.AppToken(f.apps["plain"], token.ScopeReadWrite) }},
		{name: "a job's token", bearer: func() string { return f.jobToken() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var text string
			if tc.bearer != nil {
				text = tc.bearer()
			}
			got := f.ask(text, tc.cookie)
			if tc.want == (agentRequestJSON{}) {
				if !got.NoAgent || got.Person != "" || got.Kind != "" || got.ID != "" || got.Service != "" || got.TokenScope != "" {
					t.Fatalf("got %+v, want ErrNoAgent and nothing built", got)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// Caps and ownership are read on every request: an agent app shared after
// its token was made is refused on the next request.
func TestAgentRequestStopsOnceTheAppIsShared(t *testing.T) {
	t.Parallel()
	f := newAgentRequestFixture(t)
	app := f.apps["coder"]
	text := f.AppToken(app, token.ScopeReadWrite)
	if got := f.ask(text, nil); got.NoAgent || got.Person != apitest.LocalAlice() {
		t.Fatalf("before sharing: %+v", got)
	}
	if _, err := f.Db.Apps().UpdateSpec(context.Background(), model.Actor{Person: app.Owner}, app.ID, app.Version, func(a *model.App) error {
		a.Sharing = model.Sharing{Access: model.AccessSignedIn}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := f.ask(text, nil); !got.NoAgent || got.Person != "" {
		t.Fatalf("after sharing: %+v, want ErrNoAgent", got)
	}
}

// Without RequireUser there is no caller:
// every call is ErrNoAgent (Q66).
func TestAgentRequestWithoutTheMiddlewareIsNoAgent(t *testing.T) {
	t.Parallel()
	req, err := authn.AgentRequest(context.Background(), "frames")
	if !errors.Is(err, authn.ErrNoAgent) || req != (agenttoken.Request{}) {
		t.Fatalf("got %+v, %v; want ErrNoAgent and nothing built", req, err)
	}
}

// Without a browser session there is no one to apply an approval for:
// ApprovalRequest builds nothing.
func TestApprovalRequestWithoutASessionIsNoSession(t *testing.T) {
	t.Parallel()
	req, err := authn.ApprovalRequest(context.Background(), "frames")
	if !errors.Is(err, authn.ErrNoSession) || req != (agenttoken.Request{}) {
		t.Fatalf("got %+v, %v; want ErrNoSession and nothing built", req, err)
	}
}

// Without a browser session there is no person reading a page:
// PageRequest builds nothing.
func TestPageRequestWithoutASessionIsNoSession(t *testing.T) {
	t.Parallel()
	req, err := authn.PageRequest(context.Background(), "frames")
	if !errors.Is(err, authn.ErrNoSession) || req != (agenttoken.Request{}) {
		t.Fatalf("got %+v, %v; want ErrNoSession and nothing built", req, err)
	}
}

// auditRequestPath is a test route under /api/ whose handler calls
// authn.AuditRequest.
const auditRequestPath = "/api/test/audit-request"

// AuditRequest builds a request only for a person's browser session: kind
// session, no ID, scope read-write. A request with any API token, whatever
// cookie comes with it, is ErrNoSession with nothing built.
func TestAuditRequestOnlyForABrowserSession(t *testing.T) {
	t.Parallel()
	f := newAgentRequestFixture(t)
	alice := apitest.LocalAlice()
	var got agenttoken.Request
	var gotErr error
	huma.Register(f.Srv.API, huma.Operation{OperationID: "testAuditRequest", Method: http.MethodGet, Path: auditRequestPath},
		func(ctx context.Context, _ *struct{}) (*struct{}, error) {
			got, gotErr = authn.AuditRequest(ctx, "audit")
			return nil, nil
		})
	for _, tc := range []struct {
		name   string
		bearer func() string
		cookie *http.Cookie
		built  bool // false: ErrNoSession
	}{
		{name: "a browser session", cookie: f.alice, built: true},
		{name: "an app token", bearer: func() string { return f.AppToken(f.apps["plain"], token.ScopeReadWrite) }},
		{name: "a coding agent's app token", bearer: func() string { return f.AppToken(f.apps["coder"], token.ScopeReadWrite) }},
		{name: "an app token with a session's cookie", bearer: func() string { return f.AppToken(f.apps["coder"], token.ScopeReadWrite) }, cookie: f.alice},
		{name: "a job token", bearer: f.jobToken},
		{name: "a personal token", bearer: func() string { return f.personal(alice, token.ScopeReadWrite) }},
		{name: "a personal admin token", bearer: func() string { return f.personal(alice, token.ScopeAdmin) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, gotErr = agenttoken.Request{}, errors.New("the handler did not run")
			var rec *httptest.ResponseRecorder
			if tc.bearer != nil {
				rec = f.Bearer(http.MethodGet, auditRequestPath, "", tc.bearer(), tc.cookie)
			} else {
				rec = f.Do(http.MethodGet, auditRequestPath, "", tc.cookie)
			}
			if rec.Code >= 300 {
				t.Fatalf("the test route: %d %s", rec.Code, rec.Body)
			}
			if !tc.built {
				if !errors.Is(gotErr, authn.ErrNoSession) || got != (agenttoken.Request{}) {
					t.Fatalf("got %+v, %v; want ErrNoSession and nothing built", got, gotErr)
				}
				return
			}
			want := agenttoken.Request{Person: alice, Agent: agenttoken.Agent{Kind: agenttoken.AgentSession}, Service: "audit", TokenScope: token.ScopeReadWrite}
			if gotErr != nil || got != want {
				t.Fatalf("got %+v, %v; want %+v", got, gotErr, want)
			}
		})
	}
}

// Without RequireUser there is no person: AuditRequest builds nothing.
func TestAuditRequestWithoutAPersonIsNoSession(t *testing.T) {
	t.Parallel()
	req, err := authn.AuditRequest(context.Background(), "audit")
	if !errors.Is(err, authn.ErrNoSession) || req != (agenttoken.Request{}) {
		t.Fatalf("got %+v, %v; want ErrNoSession and nothing built", req, err)
	}
}

// fixtureGroupsMaxAge is api.tokens.groupsMaxAge in the agent request
// fixture.
const fixtureGroupsMaxAge = 30 * 24 * time.Hour

// accessMinter is the identity provider as the broker sees it in the
// agent-access tests: RevokeOffline answers revokeErr and records each
// token it was sent; Mint counts its calls and answers ErrUnavailable, so
// no test ever holds a minted token.
type accessMinter struct {
	mu        sync.Mutex
	revokeErr error
	revoked   []string
	mints     int
}

func (m *accessMinter) Mint(context.Context, string, string, string) (authprovider.Minted, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mints++
	return authprovider.Minted{}, authprovider.ErrUnavailable
}

func (m *accessMinter) RevokeOffline(_ context.Context, offline string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revoked = append(m.revoked, offline)
	return m.revokeErr
}

func (m *accessMinter) sent() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.revoked...)
}

func (m *accessMinter) minted() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mints
}

// agentTokenPath is a test route under /api/ whose handler asks the
// gateway's broker for a token for the service named by ?service= through
// authn.AgentRequest, and says only which error it got.
const agentTokenPath = "/api/test/agent-token"

// agentTokenJSON is what the test route answers. It never carries a token.
type agentTokenJSON struct {
	Issued                                         bool
	NoAgent, ScopeTooLow, SignInAgain, Unavailable bool
	Err                                            string
}

// agentAccessFixture is a gateway whose broker (none when the minter is
// nil: the switch off) mints through m, with:
//   - alice, a platform admin, signed in (admin);
//   - bob and dave, members, each with a browser session and a private
//     coding agent app (bobcoder, davecoder) that they signed in through
//     the catcher provider, whose host the test calls as a sign-in would;
//   - alice's coding agent apps coder (read-write) and reader (read API
//     access);
//   - the test route agentTokenPath.
type agentAccessFixture struct {
	*apitest.Fixture
	m                *accessMinter
	host             authprovider.Mounter
	admin, bob, dave *http.Cookie
	apps             map[string]*model.App
}

func newAgentAccessFixture(t *testing.T, m *accessMinter, services ...agenttoken.Service) agentAccessFixture {
	t.Helper()
	app := func(owner, short string) *model.App {
		a := gatewaytest.Workspace(short, owner, short)
		a.Template = "coder"
		return a
	}
	apps := map[string]*model.App{
		"coder":     app(apitest.LocalAlice(), "coder"),
		"reader":    app(apitest.LocalAlice(), "reader"),
		"bobcoder":  app(apitest.PersonID("bob"), "bobcoder"),
		"davecoder": app(apitest.PersonID("dave"), "davecoder"),
	}
	apps["reader"].APIAccess = model.APIAccessRead
	objs := []any{apitest.CodingAgentTemplate()}
	for _, a := range apps {
		objs = append(objs, a)
	}
	catcher := &hostCatcher{}
	o := apitest.Options{
		Extra:              []authprovider.Provider{catcher},
		People:             []apitest.TestPerson{{Username: "bob"}, {Username: "dave"}},
		AgentTokenServices: services,
	}
	if m != nil {
		o.AgentTokens = m
	}
	f := apitest.New(t, o, objs...)
	huma.Register(f.Srv.API, huma.Operation{OperationID: "testAgentToken", Method: http.MethodGet, Path: agentTokenPath},
		func(ctx context.Context, in *struct {
			Service string `query:"service"`
		}) (*struct{ Body agentTokenJSON }, error) {
			out := &struct{ Body agentTokenJSON }{}
			req, err := authn.AgentRequest(ctx, in.Service)
			if err == nil {
				_, err = f.AgentTokens.Token(ctx, req)
			}
			out.Body = agentTokenJSON{
				Issued: err == nil, NoAgent: errors.Is(err, authn.ErrNoAgent), ScopeTooLow: errors.Is(err, agenttoken.ErrScopeTooLow),
				SignInAgain: errors.Is(err, agenttoken.ErrSignInAgain), Unavailable: errors.Is(err, agenttoken.ErrUnavailable),
			}
			if err != nil {
				out.Body.Err = err.Error()
			}
			return out, nil
		})
	for _, a := range apps {
		*a = *f.GetWorkspace(a.Owner, a.Name)
	}
	return agentAccessFixture{
		Fixture: f, m: m, host: catcher.host, apps: apps,
		admin: f.LoginAlice(), bob: f.Session(apitest.PersonID("bob")), dave: f.Session(apitest.PersonID("dave")),
	}
}

// signIn is username's sign-in through the catcher as far as the agent
// token goes: whether the host wants an offline token, and, when it does,
// what keeping offline answered.
func (f agentAccessFixture) signIn(username, offline string) (wanted bool, kept error) {
	f.T.Helper()
	c := identity.Claims{Issuer: apitest.TestIssuer, Subject: "sub-" + username}
	wanted, err := f.host.WantsOfflineToken(context.Background(), c)
	if err != nil {
		f.T.Fatalf("WantsOfflineToken(%s): %v", username, err)
	}
	if !wanted {
		return false, nil
	}
	return true, f.host.KeepOfflineToken(context.Background(), c, offline)
}

// mustSignIn is a sign-in that stores offline for username.
func (f agentAccessFixture) mustSignIn(username, offline string) {
	f.T.Helper()
	if wanted, err := f.signIn(username, offline); !wanted || err != nil {
		f.T.Fatalf("sign-in of %s: wanted %v, kept %v", username, wanted, err)
	}
}

// secrets are every offline token and sealed value the database holds now.
func (f agentAccessFixture) secrets() []string {
	f.T.Helper()
	ctx := context.Background()
	var out []string
	for _, p := range []string{apitest.LocalAlice(), apitest.PersonID("bob"), apitest.PersonID("dave")} {
		switch row, err := f.Db.OfflineTokens().Get(ctx, p); {
		case err == nil:
			out = append(out, row.Sealed)
		case !errors.Is(err, store.ErrNotFound):
			f.T.Fatal(err)
		}
	}
	waiting, err := f.Db.OfflineTokens().Revoking(ctx)
	if err != nil {
		f.T.Fatal(err)
	}
	for _, w := range waiting {
		out = append(out, w.Sealed)
	}
	return out
}

// call makes one request with the cookie c or the bearer token text, and
// fails the test when the answer carries an offline token ("off-..."), a
// sealed value the database holds, or the bearer token.
func (f agentAccessFixture) call(method, path string, c *http.Cookie, text string) *httptest.ResponseRecorder {
	f.T.Helper()
	var rec *httptest.ResponseRecorder
	if text != "" {
		rec = f.Bearer(method, path, "", text, nil)
	} else {
		rec = f.Do(method, path, "", c)
	}
	body := rec.Body.String()
	leaks := append(f.secrets(), "off-")
	if text != "" {
		leaks = append(leaks, text)
	}
	for _, s := range leaks {
		if strings.Contains(body, s) {
			f.T.Fatalf("%s %s answered %q, which carries a token or sealed value", method, path, body)
		}
	}
	return rec
}

// access is the body of a read that must answer 200.
func (f agentAccessFixture) access(path string, c *http.Cookie) authn.AgentAccess {
	f.T.Helper()
	rec := f.call(http.MethodGet, path, c, "")
	if rec.Code != http.StatusOK {
		f.T.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
	}
	return apitest.Decode[authn.AgentAccess](f.T, rec)
}

// mustDelete is a delete that must answer 204 with no body.
func (f agentAccessFixture) mustDelete(path string, c *http.Cookie) {
	f.T.Helper()
	rec := f.call(http.MethodDelete, path, c, "")
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		f.T.Fatalf("DELETE %s: %d %q, want 204 and no body", path, rec.Code, rec.Body)
	}
}

// agentCall is what the broker answers bob's, dave's or alice's agent app
// for service.
func (f agentAccessFixture) agentCall(app string, scope token.Scope, service string) agentTokenJSON {
	f.T.Helper()
	text := f.AppToken(f.apps[app], scope)
	rec := f.call(http.MethodGet, agentTokenPath+"?service="+service, nil, text)
	if rec.Code != http.StatusOK {
		f.T.Fatalf("the test route: %d %s", rec.Code, rec.Body)
	}
	return apitest.Decode[agentTokenJSON](f.T, rec)
}

// auditOf is the agent_access.* audit rows, oldest first.
func (f agentAccessFixture) auditOf() []store.AuditEvent {
	f.T.Helper()
	events, err := f.Db.Audit().List(context.Background(), 1000)
	if err != nil {
		f.T.Fatal(err)
	}
	var out []store.AuditEvent
	for i := len(events) - 1; i >= 0; i-- {
		if strings.HasPrefix(events[i].Action, "agent_access.") {
			out = append(out, events[i])
		}
	}
	return out
}

// auditRow is the part of an audit row the agent-access tests compare.
type auditRow struct{ Actor, Action, Kind, Name string }

func (f agentAccessFixture) audit() []auditRow {
	f.T.Helper()
	var out []auditRow
	for _, e := range f.auditOf() {
		out = append(out, auditRow{e.Actor, e.Action, e.ObjectKind, e.ObjectName})
	}
	return out
}

// live reports whether person has a live token row.
func (f agentAccessFixture) live(person string) bool {
	f.T.Helper()
	_, err := f.Db.OfflineTokens().Get(context.Background(), person)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		f.T.Fatal(err)
	}
	return err == nil
}

// waiting is how many revocations of person wait for the provider.
func (f agentAccessFixture) waiting(person string) int {
	f.T.Helper()
	rows, err := f.Db.OfflineTokens().Revoking(context.Background())
	if err != nil {
		f.T.Fatal(err)
	}
	n := 0
	for _, r := range rows {
		if r.Person == person {
			n++
		}
	}
	return n
}

// collectedAt is when person's live token was collected.
func (f agentAccessFixture) collectedAt(person string) time.Time {
	f.T.Helper()
	row, err := f.Db.OfflineTokens().Get(context.Background(), person)
	if err != nil {
		f.T.Fatal(err)
	}
	return row.CollectedAt
}

// The agent-access routes' paths.
const ownAccessPath = "/api/auth/agent-access"

func adminAccessPath(name string) string { return "/api/admin/people/" + name + "/agent-access" }

func adminBlockPath(name string) string { return adminAccessPath(name) + "/block" }

// sinceIs compares a read's since with the collection time want (zero:
// absent).
func sinceIs(got *time.Time, want time.Time) bool {
	if want.IsZero() {
		return got == nil
	}
	return got != nil && got.Equal(want)
}

// Both reads answer the person's state from the broker (Q59): bob has a
// stored token, dave is blocked, alice has nothing. The admin's read of a
// person answers what the person's own read does, and since is when the
// live token was collected. An unknown name is 404 and a member gets 403
// on the admin's read. No answer carries a token or a sealed value.
func TestAgentAccessReadsAnswerTheBroker(t *testing.T) {
	t.Parallel()
	f := newAgentAccessFixture(t, &accessMinter{})
	bob, dave := apitest.PersonID("bob"), apitest.PersonID("dave")
	f.mustSignIn("bob", "off-bob-1")
	f.mustSignIn("dave", "off-dave-1")
	if err := f.AgentTokens.Block(context.Background(), model.Actor{Person: apitest.LocalAlice()}, dave); err != nil {
		t.Fatal(err)
	}
	bobSince := f.collectedAt(bob)
	for _, tc := range []struct {
		name      string
		path      string
		cookie    *http.Cookie
		wantCode  int
		want      authn.AgentAccess // Since aside
		wantSince time.Time
	}{
		{name: "own, a stored token", path: ownAccessPath, cookie: f.bob, wantCode: http.StatusOK,
			want: authn.AgentAccess{Enabled: true, Active: true}, wantSince: bobSince},
		{name: "own, nothing stored", path: ownAccessPath, cookie: f.admin, wantCode: http.StatusOK,
			want: authn.AgentAccess{Enabled: true}},
		{name: "own, blocked", path: ownAccessPath, cookie: f.dave, wantCode: http.StatusOK,
			want: authn.AgentAccess{Enabled: true, Blocked: true}},
		{name: "an admin reads bob", path: adminAccessPath(bob), cookie: f.admin, wantCode: http.StatusOK,
			want: authn.AgentAccess{Enabled: true, Active: true}, wantSince: bobSince},
		{name: "an admin reads dave", path: adminAccessPath(dave), cookie: f.admin, wantCode: http.StatusOK,
			want: authn.AgentAccess{Enabled: true, Blocked: true}},
		{name: "an admin reads an unknown name", path: adminAccessPath("nobody-12345678"), cookie: f.admin, wantCode: http.StatusNotFound},
		{name: "a member reads another person", path: adminAccessPath(bob), cookie: f.dave, wantCode: http.StatusForbidden},
		{name: "a member reads themself through the admin route", path: adminAccessPath(bob), cookie: f.bob, wantCode: http.StatusForbidden},
		{name: "no session", path: ownAccessPath, wantCode: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.call(http.MethodGet, tc.path, tc.cookie, "")
			if rec.Code != tc.wantCode {
				t.Fatalf("%d %s, want %d", rec.Code, rec.Body, tc.wantCode)
			}
			if tc.wantCode != http.StatusOK {
				return
			}
			got := apitest.Decode[authn.AgentAccess](t, rec)
			if !sinceIs(got.Since, tc.wantSince) {
				t.Fatalf("since %v, want %v", got.Since, tc.wantSince)
			}
			got.Since = nil
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// With the switch off the routes are still served: both reads answer
// enabled false and nothing else, and the three deletes answer 204 and do
// nothing, even for a name no one has. Rows a gateway left from when the
// switch was on are neither read nor changed.
func TestAgentAccessRoutesWithTheSwitchOff(t *testing.T) {
	t.Parallel()
	f := newAgentAccessFixture(t, nil)
	if f.AgentTokens != nil {
		t.Fatal("the fixture has a broker")
	}
	ctx := context.Background()
	bob, dave := apitest.PersonID("bob"), apitest.PersonID("dave")
	if _, err := f.Db.OfflineTokens().Put(ctx, bob, "v1.left-from-before"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.Db.OfflineTokens().Block(ctx, model.Actor{Person: apitest.LocalAlice()}, dave); err != nil {
		t.Fatal(err)
	}
	before := f.audit()
	for _, tc := range []struct {
		name   string
		path   string
		cookie *http.Cookie
	}{
		{name: "own", path: ownAccessPath, cookie: f.bob},
		{name: "own, blocked", path: ownAccessPath, cookie: f.dave},
		{name: "an admin reads bob", path: adminAccessPath(bob), cookie: f.admin},
		{name: "an admin reads dave", path: adminAccessPath(dave), cookie: f.admin},
		{name: "an admin reads an unknown name", path: adminAccessPath("nobody-12345678"), cookie: f.admin},
	} {
		t.Run("read: "+tc.name, func(t *testing.T) {
			if got := f.access(tc.path, tc.cookie); got != (authn.AgentAccess{}) {
				t.Fatalf("got %+v, want only enabled false", got)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		path   string
		cookie *http.Cookie
	}{
		{name: "own", path: ownAccessPath, cookie: f.bob},
		{name: "an admin revokes bob", path: adminAccessPath(bob), cookie: f.admin},
		{name: "an admin allows dave", path: adminBlockPath(dave), cookie: f.admin},
		{name: "an admin revokes an unknown name", path: adminAccessPath("nobody-12345678"), cookie: f.admin},
	} {
		t.Run("delete: "+tc.name, func(t *testing.T) { f.mustDelete(tc.path, tc.cookie) })
	}
	if !f.live(bob) || f.waiting(bob) != 0 {
		t.Fatalf("bob's row: live %v, waiting %d; want it untouched", f.live(bob), f.waiting(bob))
	}
	if blocked, err := f.Db.OfflineTokens().Blocked(ctx, dave); err != nil || !blocked {
		t.Fatalf("dave blocked %v, %v; want the block untouched", blocked, err)
	}
	if got := f.audit(); !reflect.DeepEqual(got, before) {
		t.Fatalf("audit %+v, want %+v", got, before)
	}
}

// A person's own revoke (Q17, Q42): 204, the provider is sent the token,
// an agent_access.revoke row names the person as actor and object, the
// read answers not active and not blocked, and the agent's next call is
// ErrSignInAgain. A second revoke with nothing stored is 204 and writes
// nothing. It lasts until the next sign-in, which stores a token again.
func TestAgentAccessOwnRevoke(t *testing.T) {
	t.Parallel()
	m := &accessMinter{}
	f := newAgentAccessFixture(t, m)
	bob := apitest.PersonID("bob")
	f.mustSignIn("bob", "off-bob-1")
	if got := f.agentCall("bobcoder", token.ScopeReadWrite, "frames"); got.SignInAgain || !got.Unavailable {
		t.Fatalf("before the revoke the agent got %+v, want the stored token used (Unavailable from the minter)", got)
	}
	f.mustDelete(ownAccessPath, f.bob)
	if got := m.sent(); !reflect.DeepEqual(got, []string{"off-bob-1"}) {
		t.Fatalf("sent to the provider %q, want bob's token", got)
	}
	if f.live(bob) || f.waiting(bob) != 0 {
		t.Fatalf("live %v, waiting %d; want neither once the provider answered", f.live(bob), f.waiting(bob))
	}
	wantAudit := []auditRow{{bob, "agent_access.revoke", "person", bob}}
	if got := f.audit(); !reflect.DeepEqual(got, wantAudit) {
		t.Fatalf("audit %+v, want %+v", got, wantAudit)
	}
	if got := f.access(ownAccessPath, f.bob); got != (authn.AgentAccess{Enabled: true}) {
		t.Fatalf("after the revoke: %+v", got)
	}
	if got := f.agentCall("bobcoder", token.ScopeReadWrite, "frames"); !got.SignInAgain {
		t.Fatalf("after the revoke the agent got %+v, want ErrSignInAgain", got)
	}
	f.mustDelete(ownAccessPath, f.bob)
	if got := f.audit(); !reflect.DeepEqual(got, wantAudit) {
		t.Fatalf("a revoke with nothing stored wrote audit %+v", got)
	}
	f.mustSignIn("bob", "off-bob-2")
	got := f.access(ownAccessPath, f.bob)
	if !got.Active || got.Blocked || !sinceIs(got.Since, f.collectedAt(bob)) {
		t.Fatalf("after signing in again: %+v, want active since the new collection", got)
	}
}

// An admin's revoke leaves a block (Q46): 204, the token is sent to the
// provider, an agent_access.revoke row names the admin as actor and the
// person as object, both reads answer blocked, the agent's next call is
// ErrSignInAgain and a sign-in stores nothing. Allowing the person again
// clears the block with an agent_access.unblock row (Q59), and the next
// sign-in stores a token. Clearing a block that is not there, and revoking
// a person with nothing stored, are 204 too.
func TestAgentAccessAdminRevokeAndAllow(t *testing.T) {
	t.Parallel()
	m := &accessMinter{}
	f := newAgentAccessFixture(t, m)
	alice, bob, dave := apitest.LocalAlice(), apitest.PersonID("bob"), apitest.PersonID("dave")
	f.mustSignIn("dave", "off-dave-1")
	if got := f.access(adminAccessPath(dave), f.admin); !got.Active || got.Blocked {
		t.Fatalf("before the revoke the admin read %+v", got)
	}
	f.mustDelete(adminAccessPath(dave), f.admin)
	if got := m.sent(); !reflect.DeepEqual(got, []string{"off-dave-1"}) {
		t.Fatalf("sent to the provider %q, want dave's token", got)
	}
	if f.live(dave) {
		t.Fatal("dave's token is still live")
	}
	wantAudit := []auditRow{{alice, "agent_access.revoke", "person", dave}}
	if got := f.audit(); !reflect.DeepEqual(got, wantAudit) {
		t.Fatalf("audit %+v, want %+v", got, wantAudit)
	}
	blocked := authn.AgentAccess{Enabled: true, Blocked: true}
	if got := f.access(adminAccessPath(dave), f.admin); got != blocked {
		t.Fatalf("after the revoke the admin read %+v, want %+v", got, blocked)
	}
	if got := f.access(ownAccessPath, f.dave); got != blocked {
		t.Fatalf("after the revoke dave read %+v, want %+v", got, blocked)
	}
	if got := f.agentCall("davecoder", token.ScopeReadWrite, "frames"); !got.SignInAgain {
		t.Fatalf("after the revoke the agent got %+v, want ErrSignInAgain", got)
	}
	if wanted, _ := f.signIn("dave", "off-dave-2"); wanted {
		t.Fatal("a sign-in after an admin's revoke wants a token")
	}
	if f.live(dave) {
		t.Fatal("a sign-in after an admin's revoke stored a token")
	}

	f.mustDelete(adminBlockPath(dave), f.admin)
	wantAudit = append(wantAudit, auditRow{alice, "agent_access.unblock", "person", dave})
	if got := f.audit(); !reflect.DeepEqual(got, wantAudit) {
		t.Fatalf("audit %+v, want %+v", got, wantAudit)
	}
	if got := f.access(adminAccessPath(dave), f.admin); got != (authn.AgentAccess{Enabled: true}) {
		t.Fatalf("after allowing the admin read %+v", got)
	}
	f.mustDelete(adminBlockPath(dave), f.admin)
	if got := f.audit(); !reflect.DeepEqual(got, wantAudit) {
		t.Fatalf("clearing no block wrote audit %+v", got)
	}
	f.mustSignIn("dave", "off-dave-3")
	if got := f.access(adminAccessPath(dave), f.admin); !got.Active || got.Blocked || !sinceIs(got.Since, f.collectedAt(dave)) {
		t.Fatalf("after signing in again the admin read %+v", got)
	}

	f.mustDelete(adminAccessPath(bob), f.admin)
	if got := f.access(adminAccessPath(bob), f.admin); got != blocked {
		t.Fatalf("revoking bob with nothing stored: the admin read %+v, want %+v", got, blocked)
	}
}

// The three admin routes are for platform admins: a member gets 403 and
// nothing changes. An unknown name is 404 on each, and nothing is blocked.
func TestAgentAccessAdminRoutesRefuse(t *testing.T) {
	t.Parallel()
	m := &accessMinter{}
	f := newAgentAccessFixture(t, m)
	dave := apitest.PersonID("dave")
	f.mustSignIn("dave", "off-dave-1")
	for _, tc := range []struct {
		name     string
		method   string
		path     string
		cookie   *http.Cookie
		wantCode int
	}{
		{name: "a member reads", method: http.MethodGet, path: adminAccessPath(dave), cookie: f.bob, wantCode: http.StatusForbidden},
		{name: "a member revokes", method: http.MethodDelete, path: adminAccessPath(dave), cookie: f.bob, wantCode: http.StatusForbidden},
		{name: "a member allows", method: http.MethodDelete, path: adminBlockPath(dave), cookie: f.bob, wantCode: http.StatusForbidden},
		{name: "a member revokes themself", method: http.MethodDelete, path: adminAccessPath(dave), cookie: f.dave, wantCode: http.StatusForbidden},
		{name: "an unknown name is read", method: http.MethodGet, path: adminAccessPath("nobody-12345678"), cookie: f.admin, wantCode: http.StatusNotFound},
		{name: "an unknown name is revoked", method: http.MethodDelete, path: adminAccessPath("nobody-12345678"), cookie: f.admin, wantCode: http.StatusNotFound},
		{name: "an unknown name is allowed", method: http.MethodDelete, path: adminBlockPath("nobody-12345678"), cookie: f.admin, wantCode: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rec := f.call(tc.method, tc.path, tc.cookie, ""); rec.Code != tc.wantCode {
				t.Fatalf("%d %s, want %d", rec.Code, rec.Body, tc.wantCode)
			}
		})
	}
	if !f.live(dave) || len(m.sent()) != 0 || len(f.audit()) != 0 {
		t.Fatalf("dave live %v, sent %q, audit %+v; want nothing changed", f.live(dave), m.sent(), f.audit())
	}
	if blocked, err := f.Db.OfflineTokens().Blocked(context.Background(), "nobody-12345678"); err != nil || blocked {
		t.Fatalf("the unknown name is blocked: %v, %v", blocked, err)
	}
}

// With a provider that cannot be asked (Q87, Q95) both deletes still
// answer 204: the token waits in person_offline_revocations and is not in
// the live table, the read answers not active, and the agent's next call
// is ErrSignInAgain. A sign-in right after stores a new token and the
// waiting one stays.
func TestAgentAccessRevokeWaitsForTheProvider(t *testing.T) {
	t.Parallel()
	m := &accessMinter{revokeErr: authprovider.ErrUnavailable}
	f := newAgentAccessFixture(t, m)
	bob, dave := apitest.PersonID("bob"), apitest.PersonID("dave")
	f.mustSignIn("bob", "off-bob-1")
	f.mustSignIn("dave", "off-dave-1")
	for _, tc := range []struct {
		name         string
		path         string
		cookie       *http.Cookie
		person, user string
		app          string
		own          *http.Cookie // the person's own session, for their own read
		want         authn.AgentAccess
	}{
		{name: "own", path: ownAccessPath, cookie: f.bob, person: bob, user: "bob", app: "bobcoder", own: f.bob,
			want: authn.AgentAccess{Enabled: true}},
		{name: "an admin's", path: adminAccessPath(dave), cookie: f.admin, person: dave, user: "dave", app: "davecoder", own: f.dave,
			want: authn.AgentAccess{Enabled: true, Blocked: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.mustDelete(tc.path, tc.cookie)
			if f.live(tc.person) || f.waiting(tc.person) != 1 {
				t.Fatalf("live %v, waiting %d; want the token waiting and not live", f.live(tc.person), f.waiting(tc.person))
			}
			if got := f.access(adminAccessPath(tc.person), f.admin); got != tc.want {
				t.Fatalf("the admin's read %+v, want %+v", got, tc.want)
			}
			if got := f.access(ownAccessPath, tc.own); got != tc.want {
				t.Fatalf("the person's own read %+v, want %+v", got, tc.want)
			}
			if got := f.agentCall(tc.app, token.ScopeReadWrite, "frames"); !got.SignInAgain {
				t.Fatalf("the agent got %+v, want ErrSignInAgain", got)
			}
		})
	}
	f.mustSignIn("bob", "off-bob-2")
	if !f.live(bob) || f.waiting(bob) != 1 {
		t.Fatalf("after signing in again: live %v, waiting %d; want a new live token and the old one still waiting", f.live(bob), f.waiting(bob))
	}
}

// All five routes are for a browser session only: every API token, of any
// scope and kind, gets 403 with MsgAgentAccessSessionOnly, and nothing is
// read out or changed.
func TestAgentAccessRefusesAPITokens(t *testing.T) {
	t.Parallel()
	m := &accessMinter{}
	f := newAgentAccessFixture(t, m)
	ctx := context.Background()
	alice, bob, dave := apitest.LocalAlice(), apitest.PersonID("bob"), apitest.PersonID("dave")
	f.mustSignIn("bob", "off-bob-1")
	if err := f.AgentTokens.Block(ctx, model.Actor{Person: alice}, dave); err != nil {
		t.Fatal(err)
	}
	before := f.audit()
	personal := func(owner string, scope token.Scope) func() string {
		return func() string {
			text, _, err := f.Tokens.Create(ctx, model.Actor{Person: owner}, token.Token{Name: "laptop", Owner: owner, Scope: scope})
			if err != nil {
				t.Fatal(err)
			}
			return text
		}
	}
	tokens := []struct {
		name string
		text func() string
	}{
		{"alice's admin token", personal(alice, token.ScopeAdmin)},
		{"alice's read-write token", personal(alice, token.ScopeReadWrite)},
		{"bob's read-write token", personal(bob, token.ScopeReadWrite)},
		{"bob's propose token", personal(bob, token.ScopePropose)},
		{"bob's read token", personal(bob, token.ScopeRead)},
		{"bob's coding agent's token", func() string { return f.AppToken(f.apps["bobcoder"], token.ScopeReadWrite) }},
	}
	routes := []struct{ method, path string }{
		{http.MethodGet, ownAccessPath},
		{http.MethodDelete, ownAccessPath},
		{http.MethodGet, adminAccessPath(bob)},
		{http.MethodDelete, adminAccessPath(bob)},
		{http.MethodDelete, adminBlockPath(dave)},
	}
	want := reasons.Msg(reasons.MsgAgentAccessSessionOnly)
	for _, tok := range tokens {
		for _, r := range routes {
			t.Run(tok.name+" "+r.method+" "+r.path, func(t *testing.T) {
				rec := f.call(r.method, r.path, nil, tok.text())
				if rec.Code != http.StatusForbidden || apitest.Decode[apitest.Problem](t, rec).Title != want {
					t.Fatalf("%d %s, want 403 %q", rec.Code, rec.Body, want)
				}
			})
		}
	}
	if !f.live(bob) || len(m.sent()) != 0 {
		t.Fatalf("bob live %v, sent %q; want nothing revoked", f.live(bob), m.sent())
	}
	if blocked, err := f.Db.OfflineTokens().Blocked(ctx, dave); err != nil || !blocked {
		t.Fatalf("dave blocked %v, %v; want the block kept", blocked, err)
	}
	if blocked, err := f.Db.OfflineTokens().Blocked(ctx, bob); err != nil || blocked {
		t.Fatalf("bob blocked %v, %v; want no block", blocked, err)
	}
	if got := f.audit(); !reflect.DeepEqual(got, before) {
		t.Fatalf("audit %+v, want %+v", got, before)
	}
}

// IsAgentAccess names the five routes' paths, as served and as OpenAPI
// templates, cleaned first so no spelling slips past, and nothing else.
func TestIsAgentAccess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"/api/auth/agent-access", true},
		{"/api/auth/agent-access/", true},
		{"/api/auth//agent-access", true},
		{"/api/auth/x/../agent-access", true},
		{"api/auth/agent-access", true},
		{"/api/admin/people/{name}/agent-access", true},
		{"/api/admin/people/{name}/agent-access/block", true},
		{"/api/admin/people/bob-1a2b3c4d/agent-access", true},
		{"/api/admin/people/bob-1a2b3c4d/agent-access/block", true},
		{"/api/admin/people/bob-1a2b3c4d/agent-access/block/", true},
		{"/api/admin//people/bob-1a2b3c4d/./agent-access", true},
		{"/api/admin/people/a/b/agent-access", true}, // a name with an escaped slash, decoded
		{"/api/admin/people/a/b/agent-access/block", true},
		{"/api/auth/agent-accessible", false},
		{"/api/auth/me", false},
		{"/api/auth", false},
		{"/api/admin/people", false},
		{"/api/admin/people/agent-access", false},
		{"/api/admin/people//agent-access", false},
		{"/api/admin/people/bob-1a2b3c4d", false},
		{"/api/admin/people/bob-1a2b3c4d/agent-accessible", false},
		{"/api/admin/agents", false},
		{"/api/workspaces/agent-access", false},
	} {
		if got := authn.IsAgentAccess(tc.path); got != tc.want {
			t.Errorf("IsAgentAccess(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

// Slice 15 review: a token below a service's minTokenScope is refused with
// ErrScopeTooLow before anything is read or the provider asked (Q77). The
// fixture lists frames (from read) and frames-rw (from read-write); alice
// has a stored token, so a request that passes the scope check reaches the
// minter.
func TestAgentTokenBelowTheServicesMinimumScope(t *testing.T) {
	t.Parallel()
	m := &accessMinter{}
	rw := apitest.AgentTokensService
	rw.Name, rw.MinScope = "frames-rw", token.ScopeReadWrite
	f := newAgentAccessFixture(t, m, apitest.AgentTokensService, rw)
	if err := f.AgentTokens.Keep(context.Background(), apitest.LocalAlice(), "off-alice-1"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		app       string
		scope     token.Scope
		service   string
		tooLow    bool
		wantMints int // the minter's calls after this row
	}{
		{name: "a read token for a read-write service", app: "reader", scope: token.ScopeRead, service: "frames-rw", tooLow: true, wantMints: 0},
		{name: "a read-write token for a read-write service", app: "coder", scope: token.ScopeReadWrite, service: "frames-rw", wantMints: 1},
		{name: "a read token for a read service", app: "reader", scope: token.ScopeRead, service: "frames", wantMints: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := f.agentCall(tc.app, tc.scope, tc.service)
			if got.ScopeTooLow != tc.tooLow || got.NoAgent || got.Issued {
				t.Fatalf("got %+v, want ScopeTooLow %v", got, tc.tooLow)
			}
			if !tc.tooLow && !got.Unavailable {
				t.Fatalf("got %+v, want the minter's ErrUnavailable", got)
			}
			if n := m.minted(); n != tc.wantMints {
				t.Fatalf("the minter was asked %d times, want %d", n, tc.wantMints)
			}
		})
	}
}

// modelRequestPath is a test route beside the model proxy's whose handler calls
// authn.ModelRequest and says what it built, for GET and POST alike.
const modelRequestPath = token.ModelRoute + "/test-model-request"

// modelRequestJSON is what the model request test route answers.
type modelRequestJSON struct {
	Person, Kind, ID, Service, TokenScope string
	Surface, Agent, Instance              string
	ViaModelJob                           bool
	NoCaller                              bool
}

// modelRequestFixture is a gateway with the model request test route, in
// person mode (Authenticator.JobModels set) or shared mode (nil), with:
//   - alice's private apps coder (a coding agent, no agent name), pi (kind
//     pi, agent pi), chatter (kind chat, agent pi), reader (coder, read API
//     access), deployer (agentDeploy only), plain (no caps), shared (a
//     coder app shared with everyone signed in) and approvals (a regular
//     app shared with bob whose model access is on; ai.agent.apps is on),
//     and asks and looks, which have it too with no and Read API access;
//   - alice's jobs modelled (template sets agentModel and agent pi), quiet
//     (template sets agentModel, read API access), unmodelled (no
//     agentModel), long and odd (agentModel, and JobModels answers an agent
//     the usage collector would drop), and broken (JobModels fails).
type modelRequestFixture struct {
	*apitest.Fixture
	alice *http.Cookie
	apps  map[string]*model.App
	jobs  map[string]model.Job
}

// oddJobAgents are the agents JobModels answers for jobs by short name in
// place of their template's: one too long and one with a space.
var oddJobAgents = map[string]string{"long": strings.Repeat("a", 129), "odd": "pi agent"}

func newModelRequestFixture(t *testing.T, personMode bool) modelRequestFixture {
	t.Helper()
	appTpl := func(name, kind string, edit func(*model.TemplateSpec)) *model.Template {
		x := gatewaytest.Template(name, kind)
		x.Spec.DisplayName, x.Spec.APIToken, x.Spec.MaxSharing = name, true, model.AccessPrivate
		edit(&x.Spec)
		return x
	}
	jobTpl := func(name string, edit func(*model.TemplateSpec)) *model.Template {
		x := apitest.JobTemplateObj()
		x.Name, x.Spec.DisplayName, x.Spec.APIToken = name, name, true
		edit(&x.Spec)
		return x
	}
	app := func(short, template string) *model.App {
		a := gatewaytest.Workspace(short, apitest.LocalAlice(), short)
		a.Template = template
		return a
	}
	job := func(short, template string) *model.Job {
		j := apitest.JobObj(apitest.LocalAlice(), short)
		j.Spec.Template = template
		return j
	}
	apps := map[string]*model.App{
		"coder":     app("coder", "coder"),
		"pi":        app("pi", "pi-model"),
		"chatter":   app("chatter", "chat-model"),
		"reader":    app("reader", "coder"),
		"deployer":  app("deployer", "deploy-only"),
		"plain":     app("plain", "agent"),
		"shared":    app("shared", "coder"),
		"approvals": app("approvals", "forms"),
		"asks":      app("asks", "forms"),
		"looks":     app("looks", "forms"),
	}
	apps["reader"].APIAccess = model.APIAccessRead
	apps["shared"].Sharing = model.Sharing{Access: model.AccessSignedIn}
	apps["approvals"].ModelAccess, apps["approvals"].APIAccess = true, model.APIAccessReadWrite
	apps["asks"].ModelAccess, apps["asks"].APIAccess = true, model.APIAccessNone
	apps["looks"].ModelAccess, apps["looks"].APIAccess = true, model.APIAccessRead
	apps["approvals"].Sharing = model.Sharing{Access: model.AccessRestricted, Users: []string{"bob-0000"}}
	objs := []any{
		apitest.CodingAgentTemplate(), apitest.AgentTemplate(),
		appTpl("pi-model", "pi", func(s *model.TemplateSpec) { s.AgentModel, s.Agent = true, "pi" }),
		appTpl("chat-model", "chat", func(s *model.TemplateSpec) { s.AgentModel, s.Agent = true, "pi" }),
		appTpl("deploy-only", "pi", func(s *model.TemplateSpec) { s.AgentDeploy, s.Agent = true, "pi" }),
		appTpl("forms", "streamlit", func(s *model.TemplateSpec) { s.ModelAccess, s.MaxSharing = true, model.AccessRestricted }),
		jobTpl("lab-model", func(s *model.TemplateSpec) { s.AgentModel, s.Agent = true, "pi" }),
		jobTpl("lab-model-read", func(s *model.TemplateSpec) { s.AgentModel, s.MaxAPIAccess = true, model.APIAccessRead }),
		jobTpl("lab-plain", func(*model.TemplateSpec) {}),
		job("modelled", "lab-model"), job("quiet", "lab-model-read"), job("unmodelled", "lab-plain"),
		job("long", "lab-model"), job("odd", "lab-model"), job("broken", "lab-model"),
	}
	for _, a := range apps {
		objs = append(objs, a)
	}
	// db is the fixture's store, set before any request is made.
	var db *store.Store
	o := apitest.Options{Engines: apitest.TestEngines(), GroupsMaxAge: fixtureGroupsMaxAge, AppModels: true}
	if personMode {
		// JobModels as wiring fills it: the job's template, read on every
		// request.
		o.JobModels = func(ctx context.Context, id string) (string, bool, error) {
			j, err := db.Jobs().Get(ctx, id)
			if err != nil {
				return "", false, err
			}
			if j.Name == "broken" {
				return "", false, errors.New("job models unavailable")
			}
			tpl, err := db.Templates().Get(ctx, j.Spec.Template)
			if err != nil {
				return "", false, err
			}
			if agent, ok := oddJobAgents[j.Name]; ok {
				return agent, tpl.Spec.AgentModel, nil
			}
			return tpl.Spec.Agent, tpl.Spec.AgentModel, nil
		}
	}
	f := apitest.New(t, o, objs...)
	db = f.Db
	// The route is mounted on the API's mux, under RequireUser but outside
	// huma's middleware, as the model proxy is (server.go): the workload
	// token rules for huma operations do not apply to it.
	answer := func(hctx huma.Context) {
		ctx := hctx.Context()
		req, tags, err := authn.ModelRequest(ctx, "models")
		out := modelRequestJSON{
			Person: req.Person, Kind: req.Agent.Kind, ID: req.Agent.ID, Service: req.Service, TokenScope: string(req.TokenScope),
			Surface: tags.Surface, Agent: tags.Agent, Instance: tags.Instance, ViaModelJob: authn.ViaModelJobToken(ctx),
			NoCaller: errors.Is(err, authn.ErrNoModelCaller),
		}
		if err != nil && !out.NoCaller {
			hctx.SetStatus(http.StatusInternalServerError)
			return
		}
		hctx.SetHeader("Content-Type", "application/json")
		hctx.SetStatus(http.StatusOK)
		_ = json.NewEncoder(hctx.BodyWriter()).Encode(out)
	}
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		f.Srv.API.Adapter().Handle(&huma.Operation{Method: m, Path: modelRequestPath}, answer)
	}
	alice := f.LoginAlice()
	for _, a := range apps {
		*a = *f.GetWorkspace(a.Owner, a.Name)
	}
	jobs := map[string]model.Job{}
	for _, name := range []string{"modelled", "quiet", "unmodelled", "long", "odd", "broken"} {
		j, err := f.Db.Jobs().GetByOwnerName(context.Background(), apitest.LocalAlice(), name)
		if err != nil {
			t.Fatal(err)
		}
		jobs[name] = j
	}
	return modelRequestFixture{Fixture: f, alice: alice, apps: apps, jobs: jobs}
}

// personal is a new personal token of alice's of scope, its text and id.
func (f modelRequestFixture) personal(scope token.Scope) (string, string) {
	f.T.Helper()
	text, tok, err := f.Tokens.Create(context.Background(), model.Actor{Person: apitest.LocalAlice()}, token.Token{Name: "laptop", Owner: apitest.LocalAlice(), Scope: scope})
	if err != nil {
		f.T.Fatal(err)
	}
	return text, tok.ID
}

// jobToken is a new token of the job called name, of scope, made as the
// controller makes it.
func (f modelRequestFixture) jobToken(name string, scope token.Scope) string {
	f.T.Helper()
	j := f.jobs[name]
	text, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, token.Token{
		Name: "job " + name, Owner: j.Owner, Scope: scope, Job: j.ID,
	})
	if err != nil {
		f.T.Fatal(err)
	}
	return text
}

// podTagHeaders are tag headers a pod might send itself; ModelRequest must
// never read them.
var podTagHeaders = map[string]string{
	"x-llm-usage-surface": "platform", "x-llm-usage-agent": "someone-else", "x-llm-usage-instance": "javo-apps/other",
}

// call sends method to the test route with the bearer token text (none when
// "") or the cookie c, and the pod's own tag headers.
func (f modelRequestFixture) call(method, text string, c *http.Cookie) *httptest.ResponseRecorder {
	f.T.Helper()
	r := httptest.NewRequest(method, modelRequestPath, nil)
	r.Header.Set(authn.RequestHeader, "1")
	if text != "" {
		r.Header.Set("Authorization", "Bearer "+text)
	}
	if c != nil {
		r.AddCookie(c)
	}
	for k, v := range podTagHeaders {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	f.Srv.ServeHTTP(w, r)
	if text != "" && strings.Contains(w.Body.String(), text) {
		f.T.Fatal("the answer carries the token")
	}
	return w
}

// ModelRequest (spec T2) builds the request and the tags for each caller
// kind from the verified credential alone: the kind, id and scope per row,
// and tags that the pod's own x-llm-usage-* headers never change. A job is
// admitted only in person mode and only when its template sets agentModel
// (Q44); a token below read-write never reaches it on a POST. A tag value
// the usage collector would drop is left empty and the others kept (Review
// Focus 5). Everything else is ErrNoModelCaller with nothing built.
func TestModelRequestPerCaller(t *testing.T) {
	t.Parallel()
	person, shared := newModelRequestFixture(t, true), newModelRequestFixture(t, false)
	alice := apitest.LocalAlice()
	appID := func(f modelRequestFixture, name string) string { return agentID(f.apps[name]) }
	for _, tc := range []struct {
		name   string
		f      modelRequestFixture
		method string
		// caller is the bearer token text ("" for none) and the cookie, and
		// the request and tags it should build (zero: ErrNoModelCaller).
		caller func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON)
		status int // 0: 200
	}{
		{name: "a browser session", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				return "", f.alice, modelRequestJSON{Person: alice, Kind: agenttoken.AgentSession, Service: "models",
					TokenScope: string(token.ScopeReadWrite), Surface: "platform"}
			}},
		{name: "a browser session reading", f: person, method: http.MethodGet,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				return "", f.alice, modelRequestJSON{Person: alice, Kind: agenttoken.AgentSession, Service: "models",
					TokenScope: string(token.ScopeReadWrite), Surface: "platform"}
			}},
		{name: "a personal read-write token", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				text, id := f.personal(token.ScopeReadWrite)
				return text, nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentToken, ID: id, Service: "models",
					TokenScope: string(token.ScopeReadWrite), Surface: "platform"}
			}},
		{name: "a personal read token reading", f: person, method: http.MethodGet,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				text, id := f.personal(token.ScopeRead)
				return text, nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentToken, ID: id, Service: "models",
					TokenScope: string(token.ScopeRead), Surface: "platform"}
			}},
		{name: "a personal admin token", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				text, id := f.personal(token.ScopeAdmin)
				return text, nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentToken, ID: id, Service: "models",
					TokenScope: string(token.ScopeAdmin), Surface: "platform"}
			}},
		{name: "a personal read token posting is refused first", f: person, method: http.MethodPost, status: http.StatusForbidden,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				text, _ := f.personal(token.ScopeRead)
				return text, nil, modelRequestJSON{}
			}},
		{name: "a coding agent's app token without an agent name", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				id := appID(f, "coder")
				return f.AppToken(f.apps["coder"], token.ScopeReadWrite), nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentApp, ID: id,
					Service: "models", TokenScope: string(token.ScopeReadWrite), Surface: "app", Instance: id}
			}},
		{name: "an app token with Model", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				id := appID(f, "pi")
				return f.AppToken(f.apps["pi"], token.ScopeReadWrite), nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentApp, ID: id,
					Service: "models", TokenScope: string(token.ScopeReadWrite), Surface: "app", Agent: "pi", Instance: id}
			}},
		{name: "an app token with Chat", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				id := appID(f, "chatter")
				return f.AppToken(f.apps["chatter"], token.ScopeReadWrite), nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentApp, ID: id,
					Service: "models", TokenScope: string(token.ScopeReadWrite), Surface: "chat", Agent: "pi", Instance: id}
			}},
		{name: "an app token in shared mode is built the same", f: shared, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				id := appID(f, "pi")
				return f.AppToken(f.apps["pi"], token.ScopeReadWrite), nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentApp, ID: id,
					Service: "models", TokenScope: string(token.ScopeReadWrite), Surface: "app", Agent: "pi", Instance: id}
			}},
		{name: "a read app token reading", f: person, method: http.MethodGet,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				id := appID(f, "reader")
				return f.AppToken(f.apps["reader"], token.ScopeRead), nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentApp, ID: id,
					Service: "models", TokenScope: string(token.ScopeRead), Surface: "app", Instance: id}
			}},
		{name: "a read app token posting is refused first", f: person, method: http.MethodPost, status: http.StatusForbidden,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				return f.AppToken(f.apps["reader"], token.ScopeRead), nil, modelRequestJSON{}
			}},
		{name: "an app token without Model", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				return f.AppToken(f.apps["deployer"], token.ScopeReadWrite), nil, modelRequestJSON{}
			}},
		{name: "a non-agent app's token", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				return f.AppToken(f.apps["plain"], token.ScopeReadWrite), nil, modelRequestJSON{}
			}},
		{name: "a shared app's token", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				return f.AppToken(f.apps["shared"], token.ScopeReadWrite), nil, modelRequestJSON{}
			}},
		{name: "a regular app's token with model access", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				id := appID(f, "approvals")
				return f.AppToken(f.apps["approvals"], token.ScopeReadWrite), nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentApp, ID: id,
					Service: "models", TokenScope: string(token.ScopeReadWrite), Surface: "app", Instance: id}
			}},
		{name: "a regular app's token for the model alone", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				id := appID(f, "asks")
				return f.AppToken(f.apps["asks"], token.ScopeModel), nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentApp, ID: id,
					Service: "models", TokenScope: string(token.ScopeReadWrite), Surface: "app", Instance: id}
			}},
		{name: "a regular app's read token with model access", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				id := appID(f, "looks")
				return f.AppToken(f.apps["looks"], token.ScopeRead), nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentApp, ID: id,
					Service: "models", TokenScope: string(token.ScopeReadWrite), Surface: "app", Instance: id}
			}},
		{name: "a job token with agentModel in person mode", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				id := f.jobs["modelled"].ID
				return f.jobToken("modelled", token.ScopeReadWrite), nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentJob, ID: id,
					Service: "models", TokenScope: string(token.ScopeReadWrite), Surface: "job", Agent: "pi", Instance: id, ViaModelJob: true}
			}},
		{name: "a read job token reading", f: person, method: http.MethodGet,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				id := f.jobs["quiet"].ID
				return f.jobToken("quiet", token.ScopeRead), nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentJob, ID: id,
					Service: "models", TokenScope: string(token.ScopeRead), Surface: "job", Instance: id, ViaModelJob: true}
			}},
		{name: "a read job token posting is refused first", f: person, method: http.MethodPost, status: http.StatusForbidden,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				return f.jobToken("quiet", token.ScopeRead), nil, modelRequestJSON{}
			}},
		{name: "a job token without agentModel", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				return f.jobToken("unmodelled", token.ScopeReadWrite), nil, modelRequestJSON{}
			}},
		{name: "a job token in shared mode", f: shared, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				return f.jobToken("modelled", token.ScopeReadWrite), nil, modelRequestJSON{}
			}},
		{name: "a job whose agent is too long keeps its other tags", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				id := f.jobs["long"].ID
				return f.jobToken("long", token.ScopeReadWrite), nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentJob, ID: id,
					Service: "models", TokenScope: string(token.ScopeReadWrite), Surface: "job", Instance: id, ViaModelJob: true}
			}},
		{name: "a job whose agent has a space keeps its other tags", f: person, method: http.MethodPost,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				id := f.jobs["odd"].ID
				return f.jobToken("odd", token.ScopeReadWrite), nil, modelRequestJSON{Person: alice, Kind: agenttoken.AgentJob, ID: id,
					Service: "models", TokenScope: string(token.ScopeReadWrite), Surface: "job", Instance: id, ViaModelJob: true}
			}},
		{name: "a failing JobModels is a server error", f: person, method: http.MethodPost, status: http.StatusInternalServerError,
			caller: func(f modelRequestFixture) (string, *http.Cookie, modelRequestJSON) {
				return f.jobToken("broken", token.ScopeReadWrite), nil, modelRequestJSON{}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, cookie, want := tc.caller(tc.f)
			rec := tc.f.call(tc.method, text, cookie)
			wantStatus := tc.status
			if wantStatus == 0 {
				wantStatus = http.StatusOK
			}
			if rec.Code != wantStatus {
				t.Fatalf("status %d, want %d: %s", rec.Code, wantStatus, rec.Body)
			}
			if wantStatus != http.StatusOK {
				if strings.Contains(rec.Body.String(), `"Kind"`) {
					t.Fatalf("the handler ran: %s", rec.Body)
				}
				return
			}
			got := apitest.Decode[modelRequestJSON](t, rec)
			if want == (modelRequestJSON{}) {
				want.NoCaller = true
			}
			if got != want {
				t.Fatalf("got %+v\nwant %+v", got, want)
			}
		})
	}
}

// Without RequireUser there is no person: ModelRequest builds nothing.
func TestModelRequestWithoutTheMiddlewareIsNoModelCaller(t *testing.T) {
	t.Parallel()
	req, tags, err := authn.ModelRequest(context.Background(), "models")
	if !errors.Is(err, authn.ErrNoModelCaller) || req != (agenttoken.Request{}) || tags != (authn.ModelTags{}) {
		t.Fatalf("got %+v, %+v, %v; want ErrNoModelCaller and nothing built", req, tags, err)
	}
	if authn.ViaModelJobToken(context.Background()) {
		t.Fatal("ViaModelJobToken without the middleware")
	}
}

// SignInModelRequest (Q63) is the signed-in person's own request: kind
// session, no id, scope read-write, whatever context there is.
func TestSignInModelRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ person, service string }{
		{person: "alice", service: "models"},
		{person: "bob-2", service: "frames"},
	} {
		t.Run(tc.person, func(t *testing.T) {
			got := authn.SignInModelRequest(tc.person, tc.service)
			want := agenttoken.Request{Person: tc.person, Agent: agenttoken.Agent{Kind: agenttoken.AgentSession}, Service: tc.service, TokenScope: token.ScopeReadWrite}
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

// sharedAgentAccessTexts are the five operations' summaries and
// descriptions as they were before person mode: a default install and
// shared mode must still publish exactly these.
var sharedAgentAccessTexts = map[string][2]string{
	"getAgentAccess": {"Whether coding agents can act for you",
		"Never a token. With agent access off on the platform, only enabled false. Needs a browser session."},
	"revokeAgentAccess": {"Turn off coding agents acting for you, until you next sign in",
		"Your agents stop at once. Your next sign-in, which can happen on its own, turns it on again. " +
			"Answers 204 whether or not it was on. Needs a browser session."},
	"adminGetAgentAccess": {"Whether coding agents can act for a person (platform admins)",
		"Never a token. With agent access off on the platform, only enabled false. Needs a browser session."},
	"adminRevokeAgentAccess": {"Stop coding agents acting for a person until allowed again (platform admins)",
		"The person's agents stop at once, and no sign-in turns it on again until an admin allows it. " +
			"Answers 204 whether or not it was on. Each revoke is on the audit log. Needs a browser session."},
	"adminAllowAgentAccess": {"Allow coding agents to act for a person again (platform admins)",
		"Clears an admin's revoke: the person's next sign-in turns agent access on again. " +
			"Answers 204 whether or not there was one. Clearing one is on the audit log. Needs a browser session."},
}

// In person mode both reads say allAI and the five operations say the
// switch covers all AI; shared mode (the flag-off path) answers allAI
// false and publishes the texts it always did (Q57, journey 3d).
func TestAgentAccessCoversAllAIOnlyInPersonMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		person bool
	}{
		{name: "shared mode (a default install)"},
		{name: "person mode", person: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := apitest.Options{People: []apitest.TestPerson{{Username: "bob"}}, AgentTokens: &accessMinter{}}
			if tc.person {
				o.AIConfig = &config.AICfg{Enabled: true, Identity: "person", Person: config.AIPersonCfg{Service: apitest.AgentTokensService.Name}}
				o.PersonPack = fixedPack{}
			}
			f := apitest.New(t, o)
			admin, bob := f.LoginAlice(), f.Session(apitest.PersonID("bob"))
			for _, path := range []string{ownAccessPath, adminAccessPath(apitest.PersonID("bob"))} {
				cookie := bob
				if path != ownAccessPath {
					cookie = admin
				}
				rec := f.Do(http.MethodGet, path, "", cookie)
				if rec.Code != http.StatusOK {
					t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
				}
				if got := apitest.Decode[authn.AgentAccess](t, rec); !got.Enabled || got.AllAI != tc.person {
					t.Fatalf("%s: %+v, want enabled and allAI %v", path, got, tc.person)
				}
			}
			ops := map[string]*huma.Operation{}
			for _, item := range f.Srv.API.OpenAPI().Paths {
				for _, op := range []*huma.Operation{item.Get, item.Delete} {
					if op != nil {
						ops[op.OperationID] = op
					}
				}
			}
			for id, shared := range sharedAgentAccessTexts {
				op := ops[id]
				if op == nil {
					t.Fatalf("operation %s is not published", id)
				}
				same := op.Summary == shared[0] && op.Description == shared[1]
				if same == tc.person {
					t.Errorf("%s: texts unchanged is %v in person mode %v:\n%s\n%s", id, same, tc.person, op.Summary, op.Description)
				}
				if tc.person && !strings.Contains(op.Summary+op.Description, "AI") || tc.person && id != "adminAllowAgentAccess" && id != "getAgentAccess" && id != "adminGetAgentAccess" && !strings.Contains(op.Description, "scheduled jobs") {
					t.Errorf("%s: person-mode text does not say AI: %s / %s", id, op.Summary, op.Description)
				}
			}
		})
	}
}

// fixedPack is a model list source for a person-mode fixture that no test
// here reads.
type fixedPack struct{}

func (fixedPack) Models(context.Context, string) ([]string, error) { return nil, nil }
