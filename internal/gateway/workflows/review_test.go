package workflows_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
)

// The publisher's text in workflow.yaml never labels a rule: a rule's
// title and description, and the examples, are Tapas's words for the
// template and parameters, and a call's mode and connector name come from
// the connector as the admin set it up.
func TestAccessIsShownInTapassWordsNotThePublishers(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, func(o *apitest.Options) { o.Connectors, o.JobRules = true, true })
	if _, err := f.Connectors.Create(context.Background(), model.Actor{Person: "admin"}, registry.Input{
		CatalogID: "github", Slug: "github", Name: "GitHub", URL: "https://api.example.com/mcp", Enabled: true,
		AllowedGroups: []string{"*"}, ToolModes: map[string]connectors.ToolMode{"add_issue_comment": connectors.ToolWrite},
	}); err != nil {
		t.Fatal(err)
	}
	spec := folder["workflow.yaml"] + "access:\n  calls: [github__add_issue_comment]\n" +
		"  rules:\n    - template: repo-in-orgs\n      params: {tool: github__add_issue_comment, orgs: [example-org]}\n"
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/workflow.yaml", []byte(spec), "")
	id := publishV1(t, f)
	w := f.Do("GET", "/api/workflows/"+id+"/versions/1", "", f.Session(apitest.BobID))
	if w.Code != http.StatusOK {
		t.Fatalf("version: %d %s", w.Code, w.Body)
	}
	v := apitest.Decode[struct {
		Workflow struct {
			Access struct {
				Calls []struct {
					ConnectorName string `json:"connectorName"`
					Mode          string `json:"mode"`
				} `json:"calls"`
				Rules []struct {
					Title       string `json:"title"`
					Description string `json:"description"`
				} `json:"rules"`
				Examples []struct {
					Title string `json:"title"`
				} `json:"examples"`
			} `json:"access"`
		} `json:"workflow"`
	}](t, w)
	a := v.Workflow.Access
	if len(a.Calls) != 1 || a.Calls[0].ConnectorName != "GitHub" || a.Calls[0].Mode != "write" {
		t.Errorf("calls %+v, want GitHub's write tool as the admin set it", a.Calls)
	}
	if len(a.Rules) != 1 || a.Rules[0].Title == "" || a.Rules[0].Description == "" || strings.Contains(spec, a.Rules[0].Title) {
		t.Errorf("rules %+v, want Tapas's title for the template: %s", a.Rules, w.Body)
	}
	if len(a.Examples) == 0 {
		t.Error("no examples")
	}
}

// What was reviewed is what installs, moves and publishes: a digest other
// than the version's, or a folder whose tag changed since its preview, is
// refused and nothing is written.
func TestReviewedDigestsAndTagsArePinned(t *testing.T) {
	t.Parallel()
	f, reg, homes := published(t)
	id := withInput(t, f, homes)
	bob, alice := f.Session(apitest.BobID), f.Session(apitest.AliceID)
	other := "sha256:" + strings.Repeat("0", 64)
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{"digest":"`+other+`"}`, bob); w.Code != http.StatusConflict {
		t.Fatalf("install another digest: %d %s", w.Code, w.Body)
	}
	if len(homes.Under(apitest.BobID, "Workflows")) != 0 {
		t.Fatal("files were written")
	}
	v1, err := f.Db.Workflows().Version(t.Context(), id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{"digest":"`+v1.Digest+`"}`, bob); w.Code != http.StatusCreated {
		t.Fatalf("install the reviewed digest: %d %s", w.Code, w.Body)
	}
	name := bobsCopy(t, f).Name

	p := apitest.Decode[previewJSON](t, f.Do("GET", "/api/jobs/sales/publish-preview", "", alice))
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/report.py", []byte("print('v2')\n"), "")
	before := reg.Count()
	if w := f.Do("POST", "/api/jobs/sales/publish", `{"tag":"`+p.Tag+`"}`, alice); w.Code != http.StatusConflict || reg.Count() != before {
		t.Fatalf("publish a folder whose tag changed: %d %s", w.Code, w.Body)
	}
	p = apitest.Decode[previewJSON](t, f.Do("GET", "/api/jobs/sales/publish-preview", "", alice))
	if w := f.Do("POST", "/api/jobs/sales/publish", `{"tag":"`+p.Tag+`"}`, alice); w.Code != http.StatusCreated {
		t.Fatalf("publish the previewed tag: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", "/api/jobs/"+name+"/workflow-version", `{"version":2,"digest":"`+other+`"}`, bob); w.Code != http.StatusConflict {
		t.Fatalf("move to another digest: %d %s", w.Code, w.Body)
	}
	if bobsCopy(t, f).Installed.Version != 1 {
		t.Fatal("the copy moved")
	}
}

// A move to a version with a new input takes its value; what changed
// shows the new input with its default.
func TestMovingTakesValuesForAddedInputs(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	id := withInput(t, f, homes)
	bob, alice := f.Session(apitest.BobID), f.Session(apitest.AliceID)
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{}`, bob); w.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	spec := folder["workflow.yaml"] + "inputs:\n  - name: region\n    type: string\n    default: eu\n  - name: days\n    type: integer\n    default: \"7\"\n"
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/workflow.yaml", []byte(spec), "")
	if w := f.Do("POST", "/api/workflows/publish", `{"folder":"flows/sales"}`, alice); w.Code != http.StatusCreated {
		t.Fatalf("publish v2: %d %s", w.Code, w.Body)
	}
	ch := apitest.Decode[struct {
		InputsAdded []struct {
			Name    string `json:"name"`
			Default string `json:"default"`
		} `json:"inputsAdded"`
	}](t, f.Do("GET", "/api/workflows/"+id+"/versions/2/changes?from=1", "", bob))
	if len(ch.InputsAdded) != 1 || ch.InputsAdded[0].Default != "7" {
		t.Fatalf("inputs added %+v", ch.InputsAdded)
	}
	name := bobsCopy(t, f).Name
	if w := f.Do("PUT", "/api/jobs/"+name+"/workflow-version", `{"version":2,"inputs":{"days":"30"}}`, bob); w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body)
	}
	for _, p := range bobsCopy(t, f).Spec.Parameters {
		if p.Name == "days" && p.Default != "30" {
			t.Fatalf("days = %q, want 30", p.Default)
		}
	}
	if w := f.Do("PUT", "/api/jobs/"+name+"/workflow-version", `{"version":1,"inputs":{"nope":"x"}}`, bob); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("move with an unknown input: %d %s", w.Code, w.Body)
	}
}

// An input without a default must be filled; a schedule's time zone must
// be a real one; a workflow id is a strict name.
func TestInstallChecksWhatThePersonFillsIn(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	spec := folder["workflow.yaml"] + "inputs:\n  - name: region\n    type: string\n"
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/workflow.yaml", []byte(spec), "")
	id := publishV1(t, f)
	bob := f.Session(apitest.BobID)
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{}`, bob); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "region") {
		t.Errorf("required input left out: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{"inputs":{"region":"eu"},"schedule":{"cron":"0 7 * * *","timeZone":"Mars/Olympus_Mons"}}`, bob); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("unknown time zone: %d %s", w.Code, w.Body)
	}
	if len(homes.Under(apitest.BobID, "Workflows")) != 0 {
		t.Error("files were written for a refused install")
	}
	// ".." never reaches a route: the mux cleans the path first.
	for _, bad := range []string{"a.b", "a%2Fb", "a..b"} {
		if w := f.Do("GET", "/api/workflows/"+bad, "", bob); w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusNotFound {
			t.Errorf("id %q: %d %s", bad, w.Code, w.Body)
		}
	}
	if w := f.Do("GET", "/api/workflows/a.b", "", bob); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("id with a dot: %d, want refused by its pattern", w.Code)
	}
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{"inputs":{"region":"eu"}}`, bob); w.Code != http.StatusCreated {
		t.Errorf("install with the input: %d %s", w.Code, w.Body)
	}
}

// A published workflow's general argument limits are worded too, before
// any copy proposes them (the tool's arguments are compared when it does),
// naming where the call goes as the connector's catalogue entry says.
func TestArgumentLimitsOfAWorkflowAreWorded(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, func(o *apitest.Options) { o.Connectors, o.JobRules = true, true })
	if _, err := f.Connectors.Create(context.Background(), model.Actor{Person: "admin"}, registry.Input{
		CatalogID: "github", Slug: "github", Name: "GitHub", URL: "https://api.example.com/mcp", Enabled: true,
		AllowedGroups: []string{"*"}, ToolModes: map[string]connectors.ToolMode{"create_branch": connectors.ToolWrite},
	}); err != nil {
		t.Fatal(err)
	}
	spec := folder["workflow.yaml"] + "access:\n  calls: [github__create_branch]\n" +
		"  rules:\n    - template: repo-in-orgs\n      params: {tool: github__create_branch, orgs: [example-org]}\n" +
		"    - template: argument-limits\n      params: {tool: github__create_branch, arguments: [branch, from_branch, owner, repo], limits: [{argument: repo, equals: site}]}\n"
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/workflow.yaml", []byte(spec), "")
	id := publishV1(t, f)
	w := f.Do("GET", "/api/workflows/"+id+"/versions/1", "", f.Session(apitest.BobID))
	if w.Code != http.StatusOK {
		t.Fatalf("version: %d %s", w.Code, w.Body)
	}
	v := apitest.Decode[struct {
		Workflow struct {
			Access struct {
				Rules []struct {
					Title       string `json:"title"`
					Description string `json:"description"`
					Problem     string `json:"problem"`
				} `json:"rules"`
			} `json:"access"`
		} `json:"workflow"`
	}](t, w)
	if r := v.Workflow.Access.Rules; len(r) != 2 || r[1].Title != "Limits on github__create_branch" ||
		!strings.HasPrefix(r[1].Description, `Only to repository "site" (repo).`) || r[1].Problem != "" {
		t.Fatalf("rules %+v", r)
	}
}
