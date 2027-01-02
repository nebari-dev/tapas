//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

func planBody(action, target, params string) string {
	return `{"source":"mcp:pi","proposal":{"action":"` + action + `","target":"` + target + `","params":` + params + `}}`
}

// share sets who may open alice's app name.
func (f agentFixture) share(name string, with model.Sharing) {
	f.T.Helper()
	app := f.GetWorkspace(apitest.LocalAlice(), name)
	if _, err := f.Db.Apps().UpdateSpec(context.Background(), model.Actor{Person: app.Owner}, app.ID, app.Version, func(a *model.App) error {
		a.Sharing = with
		return nil
	}); err != nil {
		f.T.Fatal(err)
	}
}

// What the person's own agent proposes that affects nobody else is made at
// once and says so; anything else waits for the person. The secret-holding
// app shows it is the change that counts, not what the agent may do itself.
func TestTheAgentsPlansRunAtOnceOrAsk(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		what, action, target, params string
		sharing                      model.Sharing
		state                        string
	}{
		{"restart", "restart", "keyed", `{}`, model.Sharing{}, "applied"},
		{"resize", "resize", "keyed", `{"size":"medium"}`, model.Sharing{}, "applied"},
		{"stop an app only alice opens", "stop", "keyed", `{}`, model.Sharing{}, "applied"},
		{"stop an app shared with nobody", "stop", "keyed", `{}`, model.Sharing{Access: model.AccessRestricted}, "applied"},
		{"stop an app shared with bob", "stop", "keyed", `{}`, model.Sharing{Access: model.AccessRestricted, Users: []string{"bob-0000"}}, "pending"},
		{"stop an app shared with a group", "stop", "keyed", `{}`, model.Sharing{Access: model.AccessRestricted, Groups: []string{"research"}}, "pending"},
		{"stop an app everyone opens", "stop", "keyed", `{}`, model.Sharing{Access: model.AccessSignedIn}, "pending"},
		{"restart an app everyone opens", "restart", "keyed", `{}`, model.Sharing{Access: model.AccessSignedIn}, "applied"},
		{"create an app", "create-app", "Sales report", `{"template":"streamlit","file":"a.py"}`, model.Sharing{}, "applied"},
		{"delete", "delete", "plain", `{}`, model.Sharing{}, "pending"},
		{"give a secret", "attach-secret", "plain", `{"secret":"API_KEY"}`, model.Sharing{}, "pending"},
	} {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			f := newAgentFixtureWith(t, true, apitest.Options{Sizes: apitest.TestCatalog(t)})
			if c.sharing.Access != "" {
				f.share(c.target, c.sharing)
			}
			w := f.agent("POST", "/api/plans", planBody(c.action, c.target, c.params))
			wantCode(t, "propose", w, http.StatusCreated)
			p := apitest.Decode[apitest.PlanJSON](t, w)
			if p.State != c.state || p.Planned.AtOnce != (c.state == "applied") {
				t.Fatalf("%s: state %q, at once %v, want %q", c.what, p.State, p.Planned.AtOnce, c.state)
			}
			switch app := f.GetWorkspace(apitest.LocalAlice(), p.Planned.Target); {
			case app == nil:
				t.Fatal("no app")
			case c.action == "stop" && app.Paused != (c.state == "applied"):
				t.Fatalf("stopped %v", app.Paused)
			case c.action == "restart" && app.RestartRequestedAt.IsZero():
				t.Fatal("not restarted")
			case c.action == "create-app" && app.MadeBy != "pi":
				t.Fatalf("made by %q", app.MadeBy)
			}
		})
	}
}

// The same change asked for by anyone but the person's own agent waits, as
// before: a personal token (an agent on a computer), an ordinary app.
func TestOnlyThePersonsOwnAgentRunsAtOnce(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t, true)
	tok := f.NewToken(f.alice, `{"name":"laptop","scope":"read-write"}`).Token
	w := f.Bearer("POST", "/api/plans", planBody("restart", "plain", `{}`), tok, nil)
	wantCode(t, "a personal token proposes", w, http.StatusCreated)
	if p := apitest.Decode[apitest.PlanJSON](t, w); p.State != "pending" {
		t.Fatalf("a personal token's plan is %q", p.State)
	}
	w = f.Do("POST", "/api/plans", `{"source":"palette","proposal":{"action":"restart","target":"plain"}}`, f.alice)
	if p := apitest.Decode[apitest.PlanJSON](t, w); w.Code != http.StatusCreated || p.State != "pending" {
		t.Fatalf("the browser's plan: %d %q", w.Code, p.State)
	}
	plain := newAgentFixtureWith(t, false, apitest.Options{})
	if err := plain.unprivate(); err != nil {
		t.Fatal(err)
	}
	w = plain.agent("POST", "/api/plans", planBody("restart", "plain", `{}`))
	if p := apitest.Decode[apitest.PlanJSON](t, w); w.Code != http.StatusCreated || p.State != "pending" {
		t.Fatalf("an app that is not an agent: %d %q", w.Code, p.State)
	}
}

// unprivate takes the pi template's agent rights off it, so its app's token
// is an ordinary app's.
func (f agentFixture) unprivate() error {
	t, err := f.Db.Templates().Get(context.Background(), "pi")
	if err != nil {
		return err
	}
	t.Spec.AgentModel, t.Spec.AgentDeploy = false, false
	_, err = f.Db.Templates().Put(context.Background(), model.Actor{System: model.SystemController}, t, t.Version)
	return err
}

// A change made at once is audited as one: by the agent, decided by the
// list and not by the person.
func TestAChangeMadeAtOnceIsAuditedAsOne(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t, true)
	wantCode(t, "restart", f.agent("POST", "/api/plans", planBody("restart", "keyed", `{}`)), http.StatusCreated)
	rows, err := f.Db.Audit().List(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Action != "ActionApplied" {
			continue
		}
		var d map[string]string
		if err := json.Unmarshal(r.Detail, &d); err != nil {
			t.Fatal(err)
		}
		if d["decided_by"] != "at_once" || d["requested_by"] != "app:pi" || r.ObjectName != "keyed" {
			t.Fatalf("row %+v, detail %v", r, d)
		}
		return
	}
	t.Fatal("no row for the change")
}

// The list holds on the direct routes too: the agent deletes no app itself,
// and does not stop one other people open. Its owner trusting it to act
// without asking still lifts that.
func TestTheAgentAsksBeforeItDeletesOrStopsASharedApp(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, apitest.Options{})
	refused := func(what string, w *httptest.ResponseRecorder) {
		t.Helper()
		wantCode(t, what, w, http.StatusForbidden)
		if !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgAgentMustAsk)) {
			t.Fatalf("%s: %s", what, w.Body)
		}
	}
	refused("delete", f.agent("DELETE", "/api/workspaces/plain", ""))
	wantCode(t, "stop", f.agent("POST", "/api/workspaces/plain/stop", ""), http.StatusOK)
	wantCode(t, "start", f.agent("POST", "/api/workspaces/plain/start", ""), http.StatusOK)
	f.share("plain", model.Sharing{Access: model.AccessSignedIn})
	refused("stop a shared app", f.agent("POST", "/api/workspaces/plain/stop", ""))
	wantCode(t, "restart a shared app", f.agent("POST", "/api/workspaces/plain/restart", ""), http.StatusOK)
	f.trust(f.alice, 8)
	wantCode(t, "stop a shared app, trusted", f.agent("POST", "/api/workspaces/plain/stop", ""), http.StatusOK)
	wantCode(t, "delete, trusted", f.agent("DELETE", "/api/workspaces/plain", ""), http.StatusNoContent)
}

// Through /mcp the agent is told that the change was made, with no page to
// approve it at, or that it waits.
func TestTheMCPToolsSayAChangeWasMade(t *testing.T) {
	t.Parallel()
	f := newAgentFixtureWith(t, true, apitest.Options{Mcp: true})
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	cs := (&mcpFixture{Fixture: f.Fixture, url: s.URL, alice: f.alice}).connect(t, f.token)
	for _, c := range []struct {
		tool, state string
		args        map[string]any
	}{
		{"restart_workspace", "applied", map[string]any{"name": "plain"}},
		{"propose_plan", "applied", map[string]any{"action": "stop", "target": "plain"}},
		{"delete_workspace", "awaiting_approval", map[string]any{"name": "plain"}},
	} {
		res, text := callTool(t, cs, c.tool, c.args)
		var plan struct{ PlanID, State, ApproveURL, Message string }
		if err := json.Unmarshal([]byte(text), &plan); err != nil || res.IsError || plan.PlanID == "" {
			t.Fatalf("%s: %s", c.tool, text)
		}
		if made := c.state == "applied"; plan.State != c.state || (plan.ApproveURL == "") != made || (plan.Message != "") != made {
			t.Fatalf("%s: %s", c.tool, text)
		}
	}
}
