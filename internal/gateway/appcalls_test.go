//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// appCalls is a gateway with connectors, the job rules and app calls
// (connectors.apps.enabled) on, and:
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
	ctx := context.Background()
	pi := apitest.AgentTemplate()
	pi.Name, pi.Spec.AgentDeploy, pi.Spec.AgentModel, pi.Spec.Category = "pi", true, true, model.CategoryAgents
	piApp := gatewaytest.Workspace("pi", apitest.LocalAlice(), "pi")
	piApp.Template = "pi"
	board := gatewaytest.Workspace("board", apitest.LocalAlice(), "Team board")
	fake := connectorstest.NewConnector(t, "tok-fake")
	f := apitest.New(t, apitest.Options{
		Mcp: true, Connectors: true, JobRules: true, AppCalls: on, ConnectorInternalHosts: []string{"127.0.0.1"},
		ConnectorTokens: connectorstest.StaticToken("tok-fake"), ConnectorHTTP: &http.Client{},
		People: []apitest.TestPerson{apitest.SignedIn("bob", time.Time{})},
	}, pi, piApp, apitest.AgentTemplate(), board)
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
