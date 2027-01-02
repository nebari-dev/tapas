//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/session"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/appcalls"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// appCalls is a gateway with connectors, the job rules and app calls
// (connectors.appCalls.enabled) on, and:
//   - alice's coding agent pi with its app token, and her web app board;
//   - bob, signed in;
//   - the fake connector, whose echo is a read and post a write, which
//     everyone may use and has connected.
type appCalls struct {
	*mcpFixture
	conn  connectors.Connector
	board model.App
	pi    string
	bob   *http.Cookie
}

func newAppCalls(t *testing.T, on bool) *appCalls {
	t.Helper()
	return newAppCallsOn(t, on, apitest.Subdomains)
}

// newAppCallsAt is newAppCalls on, with apps served at urls.
func newAppCallsAt(t *testing.T, urls config.URLs) *appCalls {
	t.Helper()
	return newAppCallsOn(t, true, urls)
}

func newAppCallsOn(t *testing.T, on bool, urls config.URLs) *appCalls {
	t.Helper()
	ctx := context.Background()
	pi := apitest.AgentTemplate()
	pi.Name, pi.Spec.AgentDeploy, pi.Spec.AgentModel, pi.Spec.Category = "pi", true, true, model.CategoryAgents
	piApp := gatewaytest.Workspace("pi", apitest.LocalAlice(), "pi")
	piApp.Template = "pi"
	board := gatewaytest.Workspace("board", apitest.LocalAlice(), "Team board")
	board.Sharing = model.Sharing{Access: model.AccessRestricted, Users: []string{apitest.PersonID("bob")}}
	web := gatewaytest.Template("streamlit", "streamlit")
	web.Spec.MaxSharing = model.AccessSignedIn
	fake := connectorstest.NewConnector(t, "tok-fake")
	f := apitest.New(t, apitest.Options{
		Mcp: true, Connectors: true, JobRules: true, AppCalls: on, Urls: urls, ConnectorInternalHosts: []string{"127.0.0.1"},
		ConnectorTokens: connectorstest.StaticToken("tok-fake"), ConnectorHTTP: &http.Client{},
		People: []apitest.TestPerson{apitest.SignedIn("bob", time.Time{})},
	}, pi, piApp, apitest.AgentTemplate(), web, board)
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	cookie := f.LoginAlice()
	conn, err := f.Connectors.Create(ctx, model.Actor{Person: "admin"}, registry.Input{
		Slug: "fake", Name: "Fake", URL: fake.URL, Enabled: true, AllowedGroups: []string{"*"},
		ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolRead, "post": connectors.ToolWrite},
	})
	if err != nil {
		t.Fatal(err)
	}
	text, _, err := f.Tokens.Create(ctx, model.Actor{System: model.SystemController}, token.Token{
		Name: "pi", Owner: apitest.LocalAlice(), Scope: token.ScopeReadWrite,
		App: &token.App{Namespace: piApp.Namespace, Name: piApp.ObjectName(), Short: "pi"},
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := f.Db.Apps().GetByOwnerName(ctx, apitest.LocalAlice(), "board")
	if err != nil {
		t.Fatal(err)
	}
	return &appCalls{mcpFixture: &mcpFixture{Fixture: f, url: s.URL, alice: cookie}, conn: conn.Connector, board: stored, pi: text, bob: f.Session(apitest.PersonID("bob"))}
}

// appPlanBody is the POST /api/plans body of an app-connectors proposal for
// target listing calls.
func appPlanBody(t *testing.T, target string, calls ...string) string {
	t.Helper()
	param, err := json.Marshal(map[string]any{"calls": calls, "rules": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"source": "mcp:agent", "proposal": actions.Proposal{
		Action: actions.AppConnectors, Target: target, Params: map[string]string{"app": string(param)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// grantBoard has pi propose fake's echo and post for board and alice
// approve it in the browser; it answers the plan.
func (f *appCalls) grantBoard(t *testing.T) apitest.PlanJSON {
	t.Helper()
	w := f.Bearer("POST", "/api/plans", appPlanBody(t, "board", "fake__echo", "fake__post"), f.pi, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[apitest.PlanJSON](t, w)
	if w := f.Do("POST", "/api/plans/"+p.ID+"/approve", "", f.alice); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	return p
}

// An agent proposes the calls an app may make; only its owner in the
// browser approves the list, which is then the app's grant.
func TestAnAppsCallListIsItsGrantOnceItsOwnerApproves(t *testing.T) {
	t.Parallel()
	f := newAppCalls(t, true)
	w := f.Bearer("POST", "/api/plans", appPlanBody(t, "board", "fake__echo", "fake__post"), f.pi, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[apitest.PlanJSON](t, w)
	if p.State != plans.Pending || p.Planned.Action != actions.AppConnectors || p.RequestedBy.App != "pi" {
		t.Fatalf("plan %+v", p)
	}
	if app, _ := f.Db.Apps().Get(context.Background(), f.board.ID); app.Connectors != nil {
		t.Fatal("proposing wrote the grant")
	}
	if w := f.Bearer("POST", "/api/plans/"+p.ID+"/approve", "", f.pi, nil); w.Code != http.StatusForbidden {
		t.Fatalf("the agent approved its own plan: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/plans/"+p.ID+"/approve", "", f.alice); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	app, err := f.Db.Apps().Get(context.Background(), f.board.ID)
	if err != nil {
		t.Fatal(err)
	}
	g := app.Connectors
	if g == nil || g.Plan != plans.StoredID(p.ID) || g.ApprovedBy != apitest.LocalAlice() || g.ProposedBy != "pi" || len(g.Calls) != 2 ||
		g.Calls[0] != (model.JobConnectorCall{Tool: "fake__echo", ConnectorID: f.conn.ID, ConnectorURL: f.conn.URL, Mode: "read"}) {
		t.Fatalf("grant %+v", g)
	}
}

func TestAppCallListsAreOffByDefault(t *testing.T) {
	t.Parallel()
	f := newAppCalls(t, false)
	w := f.Bearer("POST", "/api/plans", appPlanBody(t, "board", "fake__echo"), f.pi, nil)
	if w.Code != http.StatusConflict || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgAppPlansOff) {
		t.Fatalf("propose with app calls off: %d %s", w.Code, w.Body)
	}
}

// mint is the call token the proxy would give board with a request of
// cookie's person, person, under plan.
func (f *appCalls) mint(t *testing.T, person string, cookie *http.Cookie, plan string) string {
	t.Helper()
	tok, err := f.AppCallTokens.Mint(appcalls.Claims{Person: person, Session: session.ID(cookie.Value), App: f.board.ID, Plan: plan})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// call makes board's call of tool with args, with tok and the extra
// headers, as board's server would.
func (f *appCalls) call(t *testing.T, tok, tool, args string, extra ...string) (*httptest.ResponseRecorder, appcalls.Answer) {
	t.Helper()
	w := f.Bearer("POST", appcalls.Route, `{"tool":"`+tool+`","arguments":`+args+`}`, tok, nil, extra...)
	var a appcalls.Answer
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		t.Fatalf("answer %d %q: %v", w.Code, w.Body, err)
	}
	return w, a
}

// agree keeps person's yes to board's calls as approved in p.
func (f *appCalls) agree(t *testing.T, person string, p apitest.PlanJSON) {
	t.Helper()
	if err := f.Db.AppCallConsents().Agree(context.Background(), model.Actor{Person: person}, store.AppCallConsent{
		Person: person, App: f.board.ID, AppName: "Team board", AppOwner: f.board.Owner, Plan: plans.StoredID(p.ID),
	}); err != nil {
		t.Fatal(err)
	}
}

// Once its owner approved its calls, an app that bob opens gets a call
// token for bob and board. With it, and bob's yes, board reads as bob, and
// its write waits for bob's approval. Before bob says yes it is told where
// he can.
func TestAnAppCallsAsThePersonUsingIt(t *testing.T) {
	t.Parallel()
	f := newAppCalls(t, true)
	p := f.grantBoard(t)
	tok := f.mint(t, apitest.PersonID("bob"), f.bob, plans.StoredID(p.ID))

	w, a := f.call(t, tok, "fake__echo", `{"text":"hi"}`)
	if w.Code != http.StatusForbidden || a.Outcome != appcalls.OutcomeNotAgreed || !strings.HasSuffix(a.FixURL, "/settings/connections?app="+f.board.ID) {
		t.Fatalf("before bob agreed: %d %+v", w.Code, a)
	}
	f.agree(t, apitest.PersonID("bob"), p)
	w, a = f.call(t, tok, "fake__echo", `{"text":"hi"}`)
	if w.Code != http.StatusOK || a.Outcome != appcalls.OutcomeOK || a.Result == nil || a.Result.IsError {
		t.Fatalf("read: %d %s", w.Code, w.Body)
	}
	w, a = f.call(t, tok, "fake__post", `{"text":"hi"}`)
	if w.Code != http.StatusAccepted || a.Outcome != appcalls.OutcomeAwaitingApproval || a.PlanID == "" {
		t.Fatalf("write: %d %s", w.Code, w.Body)
	}
	got := f.Do("GET", "/api/plans/"+a.PlanID, "", f.bob)
	plan := apitest.Decode[apitest.PlanJSON](t, got)
	if got.Code != http.StatusOK || plan.Source != plans.SourceApp || plan.RequestedBy.App != "board" || plan.RequestedBy.AppOwner != apitest.LocalAlice() || plan.RequestedBy.AppOwnerName == "" {
		t.Fatalf("bob's plan: %d %s", got.Code, got.Body)
	}
	w, a = f.call(t, tok, "fake__other", `{}`)
	if w.Code != http.StatusForbidden || a.Outcome != appcalls.OutcomeRefused {
		t.Fatalf("a tool not listed: %d %s", w.Code, w.Body)
	}
}

// A call token works for its app's calls only: not from a browser, not on
// any other route, not after the person signed out, and only while they may
// open the app. A platform token is no call token.
func TestACallTokenIsForItsAppsCallsAlone(t *testing.T) {
	t.Parallel()
	f := newAppCalls(t, true)
	p := f.grantBoard(t)
	bob := apitest.PersonID("bob")
	f.agree(t, bob, p)
	tok := f.mint(t, bob, f.bob, plans.StoredID(p.ID))
	if w, _ := f.call(t, tok, "fake__echo", `{}`); w.Code != http.StatusOK {
		t.Fatalf("a good call: %d %s", w.Code, w.Body)
	}
	// Another person's session, or a token for another approval, is refused.
	carol := f.Session(apitest.PersonID("carol"))
	if w, a := f.call(t, f.mint(t, bob, carol, plans.StoredID(p.ID)), "fake__echo", `{}`); w.Code != http.StatusUnauthorized || a.Outcome != appcalls.OutcomeInvalidToken {
		t.Errorf("bob's token over carol's session: %d %s", w.Code, w.Body)
	}
	if w, a := f.call(t, f.mint(t, bob, f.bob, "another-plan"), "fake__echo", `{}`); w.Code != http.StatusForbidden || a.Outcome != appcalls.OutcomeNotApproved {
		t.Errorf("a token for another approval: %d %s", w.Code, w.Body)
	}
	for name, extra := range map[string][]string{
		"with an origin": {"Origin", "https://evil.example"},
		"from a page":    {"Sec-Fetch-Site", "same-origin", "Sec-Fetch-Mode", "cors"},
		"with a cookie":  {"Cookie", "javo_session=x"},
	} {
		if w, a := f.call(t, tok, "fake__echo", `{}`, extra...); w.Code != http.StatusForbidden || a.Outcome != appcalls.OutcomeFromBrowser {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	for _, path := range []string{"/api/me", "/api/apps"} {
		if w := f.Bearer("GET", path, "", tok, nil); w.Code != http.StatusUnauthorized {
			t.Errorf("%s with a call token: %d", path, w.Code)
		}
	}
	if w := f.Bearer("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, tok, nil, "Accept", "application/json, text/event-stream"); w.Code != http.StatusUnauthorized {
		t.Errorf("/mcp with a call token: %d", w.Code)
	}
	if w, a := f.call(t, f.pi, "fake__echo", `{}`); w.Code != http.StatusUnauthorized || a.Outcome != appcalls.OutcomeInvalidToken {
		t.Errorf("a platform token: %d %s", w.Code, w.Body)
	}

	// bob loses access to board: the next call is refused.
	ctx := context.Background()
	board, err := f.Db.Apps().Get(ctx, f.board.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Db.Apps().UpdateSpec(ctx, model.Actor{Person: apitest.LocalAlice()}, board.ID, board.Version, func(a *model.App) error {
		a.Sharing = model.Sharing{Access: model.AccessPrivate}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if w, a := f.call(t, tok, "fake__echo", `{}`); w.Code != http.StatusForbidden || a.Outcome != appcalls.OutcomeNoAccess {
		t.Fatalf("after bob lost access: %d %s", w.Code, w.Body)
	}

	// bob signs out: the token stops working.
	if w := f.Do("POST", "/api/auth/logout", "", f.bob); w.Code >= 300 {
		t.Fatalf("sign out: %d %s", w.Code, w.Body)
	}
	if w, a := f.call(t, tok, "fake__echo", `{}`); w.Code != http.StatusUnauthorized || a.Outcome != appcalls.OutcomeInvalidToken {
		t.Fatalf("after bob signed out: %d %s", w.Code, w.Body)
	}
}

// Node's own fetch sends Sec-Fetch-Mode, as a browser does, but neither an
// origin nor a fetch site: an app written in Node can call.
func TestAnAppCallsWithNodesFetch(t *testing.T) {
	t.Parallel()
	f := newAppCalls(t, true)
	p := f.grantBoard(t)
	bob := apitest.PersonID("bob")
	f.agree(t, bob, p)
	// The headers fetch of Node 20, 22 and 24 sends, read off a server.
	if w, _ := f.call(t, f.mint(t, bob, f.bob, plans.StoredID(p.ID)), "fake__echo", `{}`,
		"Accept", "*/*", "Accept-Language", "*", "Sec-Fetch-Mode", "cors", "User-Agent", "node", "Accept-Encoding", "gzip, deflate"); w.Code != http.StatusOK {
		t.Fatalf("a call by Node's fetch: %d %s", w.Code, w.Body)
	}
}

// An app has only a few writes waiting for one person at a time, also when
// it asks for many at once; the rest are refused in plain words until they
// decide one. Another app, another person and the person's own agents keep
// theirs.
func TestAnAppCannotFloodAPersonWithApprovals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAppCalls(t, true)
	p := f.grantBoard(t)
	bob, carol := apitest.PersonID("bob"), apitest.PersonID("carol")
	f.agree(t, bob, p)
	tok := f.mint(t, bob, f.bob, plans.StoredID(p.ID))
	post := func() (*httptest.ResponseRecorder, appcalls.Answer) {
		return f.call(t, tok, "fake__post", `{"text":"hi"}`)
	}
	type got struct {
		code int
		a    appcalls.Answer
	}
	answers := make(chan got)
	const asked = store.MaxPendingPerApp + 6
	for range asked {
		go func() {
			w, a := post()
			answers <- got{w.Code, a}
		}()
	}
	waiting := ""
	n := 0
	for range asked {
		switch g := <-answers; {
		case g.code == http.StatusAccepted:
			n, waiting = n+1, g.a.PlanID
		case g.code != http.StatusTooManyRequests || g.a.Outcome != appcalls.OutcomeTooMany || !strings.Contains(g.a.Message, "already wait for your approval") || !strings.HasSuffix(g.a.FixURL, "/approvals"):
			t.Errorf("refused with %d %+v", g.code, g.a)
		}
	}
	if stored, err := f.Db.Plans().Pending(ctx, bob); err != nil || len(stored) != store.MaxPendingPerApp || n != store.MaxPendingPerApp {
		t.Fatalf("%d plans wait, %d accepted, %v", len(stored), n, err)
	}
	for name, other := range map[string]store.Plan{
		"another app":      {ID: "other-app", Owner: bob, App: "a-2"},
		"another person":   {ID: "other-person", Owner: carol, App: f.board.ID},
		"bob's own agents": {ID: "own", Owner: bob},
	} {
		other.State, other.Body = store.PlanPending, json.RawMessage(`{}`)
		if err := f.Db.Plans().Create(ctx, other); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if w := f.Do("POST", "/api/plans/"+waiting+"/reject", "", f.bob); w.Code != http.StatusOK {
		t.Fatalf("turn one down: %d %s", w.Code, w.Body)
	}
	if w, _ := post(); w.Code != http.StatusAccepted {
		t.Fatalf("after bob decided one: %d %s", w.Code, w.Body)
	}
}

// With app calls off, an app gets no call token and every call is refused.
func TestAppCallsAreOffByDefault(t *testing.T) {
	t.Parallel()
	f := newAppCalls(t, false)
	if w, a := f.call(t, "tapas-call_x", "fake__echo", `{}`); w.Code != http.StatusNotFound || a.Outcome != appcalls.OutcomeOff {
		t.Fatalf("a call with app calls off: %d %s", w.Code, w.Body)
	}
}

// Where an app shares its origin with the UI or with other apps, a page
// there could act as whoever opens it, agreeing for them too, or make
// another app call as them: app calls and the ask are refused.
func TestAppCallsNeedAnOriginForEachApp(t *testing.T) {
	t.Parallel()
	for name, urls := range map[string]config.URLs{
		"one host": {},
		// Every app on one apps host shares an origin: another app's page
		// there could make board call as whoever opens it.
		"paths on an apps host": {Mode: "path", UIHost: "example.com", AppsHost: "apps.example.com", Scheme: "https"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newAppCallsAt(t, urls)
			p := f.grantBoard(t)
			bob := apitest.PersonID("bob")
			f.agree(t, bob, p)
			w, a := f.call(t, f.mint(t, bob, f.bob, plans.StoredID(p.ID)), "fake__echo", `{}`)
			if w.Code != http.StatusForbidden || a.Outcome != appcalls.OutcomeSharedOrigin {
				t.Fatalf("a call: %d %s", w.Code, w.Body)
			}
			if w := f.Do("GET", f.consentPath(), "", f.bob); w.Code != http.StatusForbidden {
				t.Fatalf("the ask: %d %s", w.Code, w.Body)
			}
		})
	}
}

// consentPath is the consent route of board.
func (f *appCalls) consentPath() string { return "/api/app-calls/apps/" + f.board.ID }

// bob sees, before agreeing, which app asks, whose it is and what it may
// call; he agrees to that list in the browser, can take it back, and a new
// approval of the app's calls asks him again. Nobody who cannot open the
// app sees it, and no token agrees for him.
func TestAPersonAgreesToAnAppsCallsInTheBrowser(t *testing.T) {
	t.Parallel()
	f := newAppCalls(t, true)
	p := f.grantBoard(t)
	plan := plans.StoredID(p.ID)
	bob := apitest.PersonID("bob")

	w := f.Do("GET", f.consentPath(), "", f.bob)
	ask := apitest.Decode[appcalls.Ask](t, w)
	if w.Code != http.StatusOK || ask.App.DisplayName != "Team board" || ask.App.Owner != apitest.LocalAlice() || ask.Plan != plan || ask.Agreed ||
		len(ask.Calls) != 2 || ask.Calls[0].Tool != "fake__echo" || ask.Calls[0].ConnectorName != "Fake" || ask.Calls[1].Mode != "write" {
		t.Fatalf("ask: %d %s", w.Code, w.Body)
	}
	if w := f.Do("GET", f.consentPath(), "", f.Session(apitest.PersonID("carol"))); w.Code != http.StatusNotFound {
		t.Fatalf("carol, who cannot open board: %d %s", w.Code, w.Body)
	}
	body := `{"plan":"` + plan + `"}`
	if w := f.Bearer("PUT", f.consentPath()+"/consent", body, f.pi, nil); w.Code != http.StatusForbidden {
		t.Fatalf("a token agreed: %d %s", w.Code, w.Body)
	}
	if w := f.DoWith("PUT", f.consentPath()+"/consent", body, f.bob, map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": "cross-site", authn.RequestHeader: "1"}); w.Code != http.StatusForbidden {
		t.Fatalf("another site agreed: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", f.consentPath()+"/consent", `{"plan":"an-older-plan"}`, f.bob); w.Code != http.StatusConflict {
		t.Fatalf("agreeing to another list: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", f.consentPath()+"/consent", body, f.bob); w.Code != http.StatusOK || !apitest.Decode[appcalls.Ask](t, w).Agreed {
		t.Fatalf("agree: %d %s", w.Code, w.Body)
	}
	if w, _ := f.call(t, f.mint(t, bob, f.bob, plan), "fake__echo", `{}`); w.Code != http.StatusOK {
		t.Fatalf("a call after agreeing: %d %s", w.Code, w.Body)
	}
	list := f.Do("GET", "/api/app-calls/consents", "", f.bob)
	if got := apitest.Decode[[]appcalls.Ask](t, list); list.Code != http.StatusOK || len(got) != 1 || got[0].App.ID != f.board.ID || !got[0].Agreed {
		t.Fatalf("list: %d %s", list.Code, list.Body)
	}

	// A new approval of board's calls asks bob again.
	p2 := f.grantBoard(t)
	if w, a := f.call(t, f.mint(t, bob, f.bob, plans.StoredID(p2.ID)), "fake__echo", `{}`); w.Code != http.StatusForbidden || a.Outcome != appcalls.OutcomeNotAgreed {
		t.Fatalf("after a new approval: %d %s", w.Code, w.Body)
	}
	if ask := apitest.Decode[appcalls.Ask](t, f.Do("GET", f.consentPath(), "", f.bob)); ask.Agreed || ask.Plan != plans.StoredID(p2.ID) {
		t.Fatalf("ask after a new approval %+v", ask)
	}

	// bob takes it back.
	if w := f.Do("PUT", f.consentPath()+"/consent", `{"plan":"`+plans.StoredID(p2.ID)+`"}`, f.bob); w.Code != http.StatusOK {
		t.Fatalf("agree again: %d %s", w.Code, w.Body)
	}
	if w := f.Do("DELETE", f.consentPath()+"/consent", "", f.bob); w.Code != http.StatusNoContent {
		t.Fatalf("take back: %d %s", w.Code, w.Body)
	}
	if w, a := f.call(t, f.mint(t, bob, f.bob, plans.StoredID(p2.ID)), "fake__echo", `{}`); w.Code != http.StatusForbidden || a.Outcome != appcalls.OutcomeNotAgreed {
		t.Fatalf("after taking it back: %d %s", w.Code, w.Body)
	}
}

// Every yes bob gave is listed and can be taken back, also while its app
// cannot call as him: he can no longer open it, its owner's approval does
// not hold, it is gone, or the admin turned app calls off. It may work
// again later, and his yes with it. It is named as it was when he agreed,
// so nothing newer of an app he cannot open shows.
func TestEveryYesIsListedAndCanBeTakenBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	alice := model.Actor{Person: apitest.LocalAlice()}
	edit := func(change func(*model.App)) func(*testing.T, *appCalls) {
		return func(t *testing.T, f *appCalls) {
			board, err := f.Db.Apps().Get(ctx, f.board.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.Db.Apps().UpdateSpec(ctx, alice, board.ID, board.Version, func(a *model.App) error {
				a.DisplayName = "Renamed since"
				change(a)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	remove := func(t *testing.T, f *appCalls) {
		if err := f.Db.Apps().MarkDeleted(ctx, alice, f.board.ID); err != nil {
			t.Fatal(err)
		}
	}
	for name, tt := range map[string]struct {
		off    bool
		change func(*testing.T, *appCalls)
	}{
		"no longer shared": {change: edit(func(a *model.App) { a.Sharing = model.Sharing{Access: model.AccessPrivate} })},
		"not approved":     {change: edit(func(a *model.App) { a.Connectors = nil })},
		"deleted":          {change: remove},
		"gone": {change: func(t *testing.T, f *appCalls) {
			remove(t, f)
			if err := f.Db.Apps().Purge(ctx, alice, f.board.ID); err != nil {
				t.Fatal(err)
			}
		}},
		"app calls are off": {off: true, change: func(*testing.T, *appCalls) {}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newAppCalls(t, !tt.off)
			bob := apitest.PersonID("bob")
			f.agree(t, bob, apitest.PlanJSON{ID: "7"})
			tt.change(t, f)
			w := f.Do("GET", "/api/app-calls/consents", "", f.bob)
			if w.Code != http.StatusOK {
				t.Fatalf("list: %d %s", w.Code, w.Body)
			}
			got := apitest.Decode[[]appcalls.Ask](t, w)
			if len(got) != 1 || !got[0].Unavailable || got[0].App.ID != f.board.ID || got[0].App.DisplayName != "Team board" ||
				got[0].App.Owner != apitest.LocalAlice() || got[0].AgreedAt == nil || len(got[0].Calls) != 0 {
				t.Fatalf("list: %s", w.Body)
			}
			if w := f.Bearer("GET", "/api/app-calls/consents", "", f.pi, nil); w.Code != http.StatusForbidden {
				t.Fatalf("a token listed: %d %s", w.Code, w.Body)
			}
			if w := f.Do("DELETE", f.consentPath()+"/consent", "", f.bob); w.Code != http.StatusNoContent {
				t.Fatalf("take back: %d %s", w.Code, w.Body)
			}
			if got := apitest.Decode[[]appcalls.Ask](t, f.Do("GET", "/api/app-calls/consents", "", f.bob)); len(got) != 0 {
				t.Fatalf("after taking it back: %+v", got)
			}
		})
	}
}

// A call refused before it reaches the connector still leaves an audit
// line naming the person, the app and the tool, so an app that keeps
// calling for someone who never agreed, or who lost access, shows.
func TestAnAppsRefusedCallIsAudited(t *testing.T) {
	t.Parallel()
	f := newAppCalls(t, true)
	p := f.grantBoard(t)
	bob := apitest.PersonID("bob")
	if w, a := f.call(t, f.mint(t, bob, f.bob, plans.StoredID(p.ID)), "fake__echo", `{}`); a.Outcome != appcalls.OutcomeNotAgreed {
		t.Fatalf("a call bob never agreed to: %d %s", w.Code, w.Body)
	}
	events, err := f.Db.Audit().List(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	var found []store.AuditEvent
	for _, e := range events {
		if e.Action == "app.call.refuse" {
			found = append(found, e)
		}
	}
	if len(found) != 1 {
		t.Fatalf("refusal rows %+v", found)
	}
	e := found[0]
	var d map[string]string
	_ = json.Unmarshal(e.Detail, &d)
	if e.Actor != bob || e.ObjectID != f.board.ID || e.ObjectOwner != apitest.LocalAlice() || e.Allowed ||
		d["tool"] != "fake__echo" || d["outcome"] != appcalls.OutcomeNotAgreed {
		t.Fatalf("row %+v detail %v", e, d)
	}
}
