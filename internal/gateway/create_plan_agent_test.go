package gateway_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// createAppPlan is the POST /api/plans body of a create-app proposal.
func createAppPlan(target, params string) string {
	return `{"source":"mcp:pi","proposal":{"action":"create-app","target":"` + target + `","params":` + params + `}}`
}

// An app a coding agent proposes is the agent's once its owner approves
// it: it starts within that agent's limits (agentMade), as one the agent
// created itself would, and the agent cannot take the mark off by naming
// another agent or none.
func TestAnAppACodingAgentProposesIsMarkedAsItsOnceApproved(t *testing.T) {
	f := newAgentFixture(t, true)
	apps := f.WorkspaceCount()
	w := f.agent("POST", "/api/plans", createAppPlan("Random number", `{"template":"streamlit","file":"agents/random/app.py","agent":""}`))
	wantCode(t, "propose", w, http.StatusCreated)
	p := apitest.Decode[apitest.PlanJSON](t, w)
	if p.RequestedBy.App != "pi" || p.Planned.Target != "random-number" {
		t.Fatalf("plan %+v", p)
	}
	if f.WorkspaceCount() != apps {
		t.Fatal("proposing created the app")
	}
	wantCode(t, "the agent approves", f.agent("POST", "/api/plans/"+p.ID+"/approve", ""), http.StatusForbidden)
	wantCode(t, "alice approves", f.Do("POST", "/api/plans/"+p.ID+"/approve", "", f.alice), http.StatusOK)
	if !f.madeByAgent("/api/workspaces/random-number") {
		t.Fatal("the app the agent proposed is not marked as its")
	}
	if app := f.GetWorkspace(apitest.LocalAlice(), "random-number"); app.MadeBy != "pi" {
		t.Fatalf("made by %q", app.MadeBy)
	}
}

// The plan pins the proposing agent by its app, not only its name: once
// that app is gone, or another app took its name, approving is refused and
// nothing is created.
func TestACreateAppPlanOfAnAgentThatIsGoneIsRefused(t *testing.T) {
	for _, replace := range []bool{false, true} {
		f := newAgentFixture(t, true)
		w := f.agent("POST", "/api/plans", createAppPlan("Random number", `{"template":"streamlit","file":"a.py"}`))
		wantCode(t, "propose", w, http.StatusCreated)
		p := apitest.Decode[apitest.PlanJSON](t, w)
		pi := f.GetWorkspace(apitest.LocalAlice(), "pi")
		if err := f.Db.Apps().MarkDeleted(context.Background(), model.Actor{Person: apitest.LocalAlice()}, pi.ID); err != nil {
			t.Fatal(err)
		}
		if replace {
			if err := f.Db.Apps().Purge(context.Background(), model.Actor{System: model.SystemController}, pi.ID); err != nil {
				t.Fatal(err)
			}
			again := gatewaytest.Workspace("pi", apitest.LocalAlice(), "pi")
			again.Template = "pi"
			if _, err := f.Db.Apps().Create(context.Background(), model.Actor{Person: apitest.LocalAlice()}, again); err != nil {
				t.Fatal(err)
			}
		}
		apps := f.WorkspaceCount()
		w = f.Do("POST", "/api/plans/"+p.ID+"/approve", "", f.alice)
		if w.Code != http.StatusConflict || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgCreateAppAgentChanged, "pi") {
			t.Fatalf("replaced %v: approve: %d %s", replace, w.Code, w.Body)
		}
		if f.WorkspaceCount() != apps {
			t.Fatalf("replaced %v: an app was created", replace)
		}
	}
}

// The guide's create-app example works as written with a coding agent's
// token, and names the target the answer gives.
func TestTheGuidesCreateAppExampleWorks(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "controller", "workspace", "agents_guide.md"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`javo-api POST /api/plans '(\{[^']*"action":"create-app"[^']*\})'`).FindStringSubmatch(string(guide))
	if m == nil {
		t.Fatal("the guide has no create-app example")
	}
	f := newAgentFixture(t, true)
	w := f.agent("POST", "/api/plans", m[1])
	wantCode(t, "the guide's example", w, http.StatusCreated)
	if p := apitest.Decode[apitest.PlanJSON](t, w); !strings.Contains(string(guide), "(`"+p.Planned.Target+"`)") {
		t.Fatalf("the guide does not name the target %q", p.Planned.Target)
	}
}

// The guide's create-app example with the app's files works as written:
// nothing is written until the owner approves, then the page is in the new
// folder and the app, the agent's, opens it.
func TestTheGuidesCreateAppWithFilesExampleWorks(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "controller", "workspace", "agents_guide.md"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`javo-api POST /api/plans '(\{[^']*"action":"create-app"[^']*"files"[^']*\})'`).FindStringSubmatch(string(guide))
	if m == nil {
		t.Fatal("the guide has no create-app example with files")
	}
	homes := apitest.NewMemHomes(nil)
	f := newSiteAgentFixture(t, apitest.Options{Homes: homes})
	w := f.agent("POST", "/api/plans", m[1])
	wantCode(t, "the guide's example", w, http.StatusCreated)
	p := apitest.Decode[apitest.PlanJSON](t, w)
	if got := homes.Under(apitest.LocalAlice(), "deploys"); len(got) != 0 {
		t.Fatalf("proposing wrote %v", got)
	}
	wantCode(t, "alice approves", f.Do("POST", "/api/plans/"+p.ID+"/approve", "", f.alice), http.StatusOK)
	folder := "deploys/" + p.Planned.Target
	if got := homes.Under(apitest.LocalAlice(), folder); !strings.Contains(got["index.html"], "<h1>") {
		t.Fatalf("written %v", got)
	}
	if app := f.GetWorkspace(apitest.LocalAlice(), p.Planned.Target); app == nil || app.File != folder+"/index.html" || app.MadeBy != "pi" {
		t.Fatalf("created %+v", app)
	}
}

// newSiteAgentFixture is newAgentFixtureWith o, with deploy rights, and the
// static-site template.
func newSiteAgentFixture(t *testing.T, o apitest.Options) agentFixture {
	t.Helper()
	f := newAgentFixtureWith(t, true, o)
	site := gatewaytest.Template("static-site", "static")
	site.Spec.FileExtensions, site.Source = []string{".html"}, "builtin"
	if _, err := f.Db.Templates().Put(context.Background(), model.Actor{System: model.SystemController}, *site, 0); err != nil {
		t.Fatal(err)
	}
	return f
}

// Where the platform locks coding agents in, an agent cannot have files
// written outside its folders by a plan, and the app it would get could not
// read them: it writes them in its folder and names file instead.
func TestALockedAgentCannotProposeAnAppWithFiles(t *testing.T) {
	homes := apitest.NewMemHomes(nil)
	f := newSiteAgentFixture(t, apitest.Options{Homes: homes, LockAgents: true})
	w := f.agent("POST", "/api/plans", createAppPlan("Hello page", `{"template":"static-site","files":"{\"index.html\":\"<h1>Hi</h1>\"}"}`))
	if w.Code != http.StatusForbidden || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgCreateAppFilesLockedAgent) {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	// Its owner may.
	wantCode(t, "alice proposes it", f.Do("POST", "/api/plans", createAppPlan("Hello page", `{"template":"static-site","files":"{\"index.html\":\"<h1>Hi</h1>\"}"}`), f.alice), http.StatusCreated)
}

// An app's token cannot list its owner's home, so proposing does not tell
// it whether the folder exists: approving refuses a folder that does.
func TestAnAgentsProposalDoesNotSayWhatIsInTheHome(t *testing.T) {
	homes := apitest.NewMemHomes(map[string]string{apitest.LocalAlice() + "/deploys/hello-page/notes.txt": "mine"})
	f := newSiteAgentFixture(t, apitest.Options{Homes: homes})
	w := f.agent("POST", "/api/plans", createAppPlan("Hello page", `{"template":"static-site","files":"{\"index.html\":\"<h1>Hi</h1>\"}"}`))
	wantCode(t, "propose", w, http.StatusCreated)
	w = f.Do("POST", "/api/plans/"+apitest.Decode[apitest.PlanJSON](t, w).ID+"/approve", "", f.alice)
	if w.Code != http.StatusConflict || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgCreateAppFolderTaken, "deploys/hello-page") {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if got := homes.Under(apitest.LocalAlice(), "deploys/hello-page"); len(got) != 1 || got["notes.txt"] != "mine" {
		t.Fatalf("folder %v", got)
	}
}

// A coding agent cannot propose an app that would get a token acting as
// its owner (API access, a Nebi token, a model key): it would reach more
// than the agent does. Its owner makes such an app in the browser.
func TestACodingAgentCannotProposeAnAppThatGetsAToken(t *testing.T) {
	f := newAgentFixture(t, true)
	apps := f.WorkspaceCount()
	w := f.agent("POST", "/api/plans", createAppPlan("Helper", `{"template":"pi"}`))
	if w.Code != http.StatusForbidden || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgAppPlanAgentToken, "pi") {
		t.Fatalf("propose a pi app: %d %s", w.Code, w.Body)
	}
	if f.WorkspaceCount() != apps {
		t.Fatal("an app was created")
	}
	// alice may: she sees it is hers to approve.
	wantCode(t, "alice proposes it", f.Do("POST", "/api/plans", createAppPlan("Helper", `{"template":"pi"}`), f.alice), http.StatusCreated)
}

// An app's own token that is no coding agent's with deploy rights may not
// create apps, so it may not propose one either.
func TestAnAppTokenWithoutDeployCannotProposeAnApp(t *testing.T) {
	f := newAgentFixture(t, false)
	w := f.agent("POST", "/api/plans", createAppPlan("Random number", `{"template":"streamlit","file":"a.py"}`))
	if w.Code != http.StatusForbidden || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgWorkloadTokenReadOnly) {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
}
