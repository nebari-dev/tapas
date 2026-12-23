package apps_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// createPlan is the POST /api/plans body of a create-app proposal.
func createPlan(target, params string) string {
	return `{"source":"mcp:agent","proposal":{"action":"create-app","target":"` + target + `","params":` + params + `}}`
}

// A create-app plan names the new app and what it runs in words, creates
// nothing, and once approved in the browser creates the app exactly as New
// app would, audited as an approved plan and as a create.
func TestACreateAppPlanCreatesTheAppOnlyOnceApproved(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{Sizes: apitest.TestCatalog(t)}, gatewaytest.Template("streamlit", "streamlit"))
	alice := f.Session(apitest.PlanOwner)
	w := f.Do("POST", "/api/plans", createPlan("Sales report", `{"template":"streamlit","file":"reports/app.py","size":"medium"}`), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[apitest.PlanJSON](t, w)
	if p.Planned.Target != "sales-report" || p.Planned.TargetName != "Sales report" ||
		p.Planned.Summary != reasons.Msg(reasons.MsgActionCreateApp, "Sales report", "streamlit") {
		t.Fatalf("planned %+v", p.Planned)
	}
	want := map[string]string{"app": "Sales report", "template": "streamlit", "file": "reports/app.py", "size": "medium"}
	if len(p.Planned.Changes) != len(want) {
		t.Fatalf("changes %+v", p.Planned.Changes)
	}
	for _, c := range p.Planned.Changes {
		if want[c.Field] != c.To || c.From != "" {
			t.Errorf("change %+v", c)
		}
	}
	if f.WorkspaceCount() != 0 {
		t.Fatal("proposing created the app")
	}

	w = f.Do("POST", "/api/plans/"+p.ID+"/approve", "", alice)
	if w.Code != http.StatusOK || apitest.Decode[apitest.PlanJSON](t, w).State != "applied" {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	app := f.GetWorkspace(apitest.PlanOwner, "sales-report")
	if app == nil || app.DisplayName != "Sales report" || app.Template != "streamlit" || app.File != "reports/app.py" ||
		app.Size != "medium" || app.Namespace != gatewaytest.Namespace || app.MadeBy != "" || app.Paused {
		t.Fatalf("created %+v", app)
	}
	evs, err := f.Db.Audit().List(context.Background(), 50)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range evs {
		seen[e.Action] = true
		if e.Action != "ActionApplied" {
			continue
		}
		var d map[string]string
		_ = json.Unmarshal(e.Detail, &d)
		if e.Actor != apitest.PlanOwner || e.ObjectKind != "app" || e.ObjectName != "sales-report" || e.ObjectOwner != apitest.PlanOwner || d["source"] != "mcp:agent" {
			t.Errorf("audit row %+v %v", e, d)
		}
	}
	if !seen["ActionApplied"] || !seen["app.create"] {
		t.Fatalf("audit actions %v", seen)
	}
}

// Proposing checks everything creating the app would, as the person, and
// stores no plan for an app that could not be made.
func TestACreateAppPlanIsCheckedAsACreate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, target, params string
		limits               store.Limits
		code                 int
		field, msg           string
	}{
		{name: "an unknown template", target: "Sales", params: `{"template":"nope"}`,
			code: http.StatusUnprocessableEntity, field: "body.template", msg: reasons.Msg(reasons.MsgTemplateUnavailable)},
		{name: "a template outside the person's groups", target: "Sales", params: `{"template":"gpu-lab"}`,
			code: http.StatusUnprocessableEntity, field: "body.template", msg: reasons.Msg(reasons.MsgTemplateUnavailable)},
		{name: "a name already in use", target: "Taken", params: `{"template":"streamlit","file":"a.py"}`,
			code: http.StatusUnprocessableEntity, field: "body.displayName", msg: reasons.Msg(reasons.MsgNameTakenByYou, "Taken")},
		{name: "a name with no letter", target: "--", params: `{"template":"streamlit","file":"a.py"}`,
			code: http.StatusUnprocessableEntity, field: "body.displayName", msg: reasons.Msg(reasons.MsgNameNeedsLetter)},
		{name: "a file the template does not open", target: "Sales", params: `{"template":"streamlit","file":"a.txt"}`,
			code: http.StatusUnprocessableEntity, field: "body.file", msg: reasons.Msg(reasons.MsgFileWrongType, ".py")},
		{name: "a size that is not offered", target: "Sales", params: `{"template":"streamlit","file":"a.py","size":"huge"}`,
			code: http.StatusUnprocessableEntity},
		{name: "a command the template takes none of", target: "Sales", params: `{"template":"streamlit","file":"a.py","command":"python a.py"}`,
			code: http.StatusUnprocessableEntity, field: "body.command", msg: reasons.Msg(reasons.MsgCommandNotTaken)},
		{name: "past the apps limit", target: "Sales", params: `{"template":"streamlit","file":"a.py"}`, limits: store.Limits{Apps: 1},
			code: http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := apitest.New(t, apitest.Options{Sizes: apitest.TestCatalog(t), Limits: tc.limits},
				gatewaytest.Template("streamlit", "streamlit"), gatewaytest.Template("gpu-lab", "jupyterlab", "admins"),
				gatewaytest.Workspace("taken", apitest.PlanOwner, "Taken"))
			alice := f.Session(apitest.PlanOwner, "analysts")
			w := f.Do("POST", "/api/plans", createPlan(tc.target, tc.params), alice)
			if w.Code != tc.code {
				t.Fatalf("propose: %d %s, want %d", w.Code, w.Body, tc.code)
			}
			if tc.field != "" {
				if msg, ok := apitest.Decode[apitest.Problem](t, w).FieldMessage(tc.field); !ok || msg != tc.msg {
					t.Fatalf("errors %s, want %s: %q", w.Body, tc.field, tc.msg)
				}
			}
			if list := apitest.Decode[[]apitest.PlanJSON](t, f.Do("GET", "/api/plans", "", alice)); len(list) != 0 {
				t.Fatalf("plans stored: %+v", list)
			}
			if f.WorkspaceCount() != 1 {
				t.Fatal("an app was created")
			}
		})
	}
}

// The limit is the one a create meets: one more app past it is refused in
// the catalog's words.
func TestACreateAppPlanPastTheLimitSaysSo(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{Limits: store.Limits{RunningApps: 1}}, gatewaytest.Template("streamlit", "streamlit"),
		gatewaytest.Workspace("taken", apitest.PlanOwner, "Taken"))
	w := f.Do("POST", "/api/plans", createPlan("Sales", `{"template":"streamlit","file":"a.py"}`), f.Session(apitest.PlanOwner))
	if w.Code != http.StatusConflict || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgLimitRunningApps, 1) {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
}

// Approving checks again: a name taken since the plan was made fails the
// plan, and nothing more is created.
func TestApprovingACreateAppPlanChecksAgain(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{}, gatewaytest.Template("streamlit", "streamlit"))
	alice := f.Session(apitest.PlanOwner)
	w := f.Do("POST", "/api/plans", createPlan("Sales", `{"template":"streamlit","file":"a.py"}`), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[apitest.PlanJSON](t, w)
	if w := f.Do("POST", "/api/workspaces", `{"displayName":"Sales","template":"streamlit","file":"b.py"}`, alice); w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	w = f.Do("POST", "/api/plans/"+p.ID+"/approve", "", alice)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if got := apitest.Decode[apitest.PlanJSON](t, f.Do("GET", "/api/plans/"+p.ID, "", alice)); got.State != "failed" {
		t.Fatalf("plan %+v", got)
	}
	if f.WorkspaceCount() != 1 || f.GetWorkspace(apitest.PlanOwner, "sales").File != "b.py" {
		t.Fatal("approving created or changed an app")
	}
}

// A new app is the proposer's own: a proposal naming another owner, even
// a platform admin's, is refused.
func TestACreateAppPlanIsForTheProposerOnly(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{}, gatewaytest.Template("streamlit", "streamlit"))
	body := `{"source":"mcp:agent","proposal":{"action":"create-app","target":"Sales","owner":"bob-bbbbbbbb","params":{"template":"streamlit","file":"a.py"}}}`
	w := f.Do("POST", "/api/plans", body, f.Session(admin, "javo-admins"))
	if w.Code != http.StatusForbidden || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgCreateAppOwnOnly) {
		t.Fatalf("propose for bob: %d %s", w.Code, w.Body)
	}
}

// Only Tapas pins which coding agent proposed the app: a person's
// proposal that names one makes an app of their own.
func TestAPersonCannotMarkAnAppAsAnAgents(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{}, gatewaytest.Template("streamlit", "streamlit"))
	alice := f.Session(apitest.PlanOwner)
	w := f.Do("POST", "/api/plans", createPlan("Sales", `{"template":"streamlit","file":"a.py","agent":"pi","name":"Other"}`), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[apitest.PlanJSON](t, w)
	if w := f.Do("POST", "/api/plans/"+p.ID+"/approve", "", alice); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if app := f.GetWorkspace(apitest.PlanOwner, "sales"); app == nil || app.MadeBy != "" || app.DisplayName != "Sales" {
		t.Fatalf("created %+v", app)
	}
}
