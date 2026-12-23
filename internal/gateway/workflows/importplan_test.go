package workflows_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

func importPlan(target, params string) string {
	return `{"source":"mcp:pi","proposal":{"action":"import-workflow","target":"` + target + `","params":` + params + `}}`
}

// An agent proposes an import from a URL; nothing is imported until the
// person approves it in the browser, and what is imported then is the
// commit and the files the plan showed, even after the branch moved on.
func TestImportIsAPlanThePersonApproves(t *testing.T) {
	t.Parallel()
	src := &sources{}
	src.set(commitA, talks)
	f, reg := importing(t, src)
	alice := f.Session(apitest.AliceID)
	tok := f.NewToken(alice, `{"name":"agent","scope":"read-write"}`)

	w := f.Bearer("POST", "/api/plans", importPlan("talks", `{"url":"`+repoURL+`","ref":"main","path":"workflows/talks"}`), tok.Token, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	plan := apitest.Decode[apitest.PlanJSON](t, w)
	changes := map[string]string{}
	for _, c := range plan.Planned.Changes {
		changes[c.Field] = c.To
	}
	if !strings.Contains(plan.Planned.Summary, repoURL) || changes["commit"] != commitA || !strings.Contains(changes["files"], "run.py") || changes["runs"] != "run" {
		t.Fatalf("plan %+v", plan.Planned)
	}
	if reg.Count() != 0 {
		t.Fatal("proposing imported something")
	}
	if w := f.Bearer("POST", "/api/plans/"+plan.ID+"/approve", "", tok.Token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("the agent approves: %d %s", w.Code, w.Body)
	}
	next := map[string]string{}
	for k, v := range talks {
		next[k] = v
	}
	next["run.py"] = "print('pushed after the plan')\n"
	src.set(commitB, next)
	// The fake serves only the newest commit: approving after the branch
	// moved finds the pinned commit gone and imports nothing else.
	if w := f.Do("POST", "/api/plans/"+plan.ID+"/approve", "", alice); w.Code == http.StatusOK && reg.Count() != 0 {
		t.Fatalf("approved after the branch moved: %d %s, %d pushed", w.Code, w.Body, reg.Count())
	}

	src.set(commitA, talks)
	w = f.Bearer("POST", "/api/plans", importPlan("talks", `{"url":"`+repoURL+`","path":"workflows/talks"}`), tok.Token, nil)
	plan = apitest.Decode[apitest.PlanJSON](t, w)
	if w := f.Do("POST", "/api/plans/"+plan.ID+"/approve", "", alice); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	list := f.Do("GET", "/api/workflows", "", alice)
	if !strings.Contains(list.Body.String(), `"name":"talks"`) || reg.Count() != 1 {
		t.Fatalf("after approval: %s, %d pushed", list.Body, reg.Count())
	}
}

// A proposal says what is wrong with it at once: a folder whose task is to
// pick names the tasks, and a tag is refused.
func TestImportPlanRefusals(t *testing.T) {
	t.Parallel()
	files := map[string]string{}
	for k, v := range talks {
		files[k] = v
	}
	delete(files, "workflow.yaml")
	files["pixi.toml"] = "[workspace]\nname = \"talks\"\n[tasks]\nrun = \"python run.py\"\nweekly = \"python weekly.py\"\n"
	src := &sources{}
	src.set(commitA, files)
	f, _ := importing(t, src)
	tok := f.NewToken(f.Session(apitest.AliceID), `{"name":"agent","scope":"read-write"}`)
	w := f.Bearer("POST", "/api/plans", importPlan("talks", `{"url":"`+repoURL+`","path":"workflows/talks"}`), tok.Token, nil)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "run, weekly") {
		t.Fatalf("no task: %d %s", w.Code, w.Body)
	}
	w = f.Bearer("POST", "/api/plans", importPlan("talks", `{"url":"`+repoURL+`","path":"workflows/talks","task":"weekly"}`), tok.Token, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("with a task: %d %s", w.Code, w.Body)
	}
	w = f.Bearer("POST", "/api/plans", importPlan("talks", `{"oci":"registry.example.com/flows/talks:latest"}`), tok.Token, nil)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "digest") {
		t.Fatalf("a tag: %d %s", w.Code, w.Body)
	}
}
