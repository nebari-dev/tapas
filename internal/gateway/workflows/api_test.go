package workflows_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/workflowbundle"
)

type workflowJSON struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Description string `json:"description"`
	Publisher   string `json:"publisher"`
	Latest      int64  `json:"latest"`
	Versions    []struct {
		Version int64  `json:"version"`
		Notes   string `json:"notes"`
		Digest  string `json:"digest"`
	} `json:"versions"`
}

type versionJSON struct {
	Version  int64                `json:"version"`
	Template string               `json:"template"`
	Ref      string               `json:"ref"`
	Digest   string               `json:"digest"`
	Kind     string               `json:"kind"`
	Inputs   []model.JobParameter `json:"inputs"`
	Files    []model.WorkflowFile `json:"files"`
	Skill    string               `json:"skill"`
}

// salesFolder is alice's workflow folder, with the pixi environment she
// installed in it while trying it out.
func salesFolder() map[string]string {
	return map[string]string{
		"workflows/nightly-sales/SKILL.md":                      "---\nname: nightly-sales\ndescription: Sums the day's sales.\n---\n# Nightly sales\n",
		"workflows/nightly-sales/workflow.yaml":                 "kind: script\nrun: [python, sum.py]\ninputs: [{name: region, type: string, default: emea}]\ntriggers: [schedule, manual]\n",
		"workflows/nightly-sales/pixi.toml":                     "[workspace]\nname = \"nightly-sales\"\n",
		"workflows/nightly-sales/pixi.lock":                     "version: 6\n",
		"workflows/nightly-sales/sum.py":                        "print('sum')\n",
		"workflows/nightly-sales/.pixi/envs/default/bin/python": "binary",
	}
}

// newWorkflowJob runs alice's workflow folder; %s is more fields.
const newWorkflowJob = `{"displayName":"Nightly sales","template":"lab","engine":"workflow","source":"workflows/nightly-sales"%s}`

// sharing is a gateway with workflow sharing on, alice's home holding her
// workflow folder, and alice with a job running it that has a plain
// variable and one from her secrets.
func sharing(t *testing.T, o apitest.Options) (*apitest.Fixture, *apitest.StubFilesLister) {
	t.Helper()
	files := &apitest.StubFilesLister{Tree: salesFolder()}
	o.Files, o.Workflows = files, true
	o.People = []apitest.TestPerson{apitest.SignedIn("alice", time.Time{}), apitest.SignedIn("bob", time.Time{})}
	f := apitest.JobFixture(t, o)
	f.WithSecretKeys()
	alice := f.Session(apitest.AliceID)
	f.CreateSecret(alice, "WAREHOUSE_PASSWORD", apitest.SecretValue)
	env := `,"env":[{"name":"REGION","value":"eu-private"},{"name":"PGPASSWORD","secret":"WAREHOUSE_PASSWORD"}]`
	if w := f.Do("POST", "/api/jobs", fmt.Sprintf(newWorkflowJob, env), alice); w.Code != http.StatusCreated {
		t.Fatalf("create job: %d %s", w.Code, w.Body)
	}
	return f, files
}

// The owner publishes their job's folder in the browser: it is pushed to
// the registry as a Nebi bundle without its .pixi environment, and a
// colleague sees the version pinned to its digest, with what the folder
// holds and none of the owner's variables, plain or secret.
func TestPublishPushesTheFolderWithoutTheJobsVariables(t *testing.T) {
	t.Parallel()
	f, _ := sharing(t, apitest.Options{})
	alice, bob := f.Session(apitest.AliceID), f.Session(apitest.BobID)
	w := f.Do("POST", "/api/jobs/nightly-sales/publish", `{"notes":"First cut"}`, alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	pub := apitest.Decode[workflowJSON](t, w)
	if pub.Latest != 1 || pub.Name != "nightly-sales" || pub.DisplayName != "Nightly sales" ||
		pub.Description != "Sums the day's sales." || pub.Publisher != apitest.AliceID {
		t.Fatalf("published %+v", pub)
	}

	w = f.Do("GET", "/api/workflows", "", bob)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), pub.ID) {
		t.Fatalf("bob's list: %d %s", w.Code, w.Body)
	}
	w = f.Do("GET", "/api/workflows/"+pub.ID, "", bob)
	if got := apitest.Decode[workflowJSON](t, w); w.Code != http.StatusOK || len(got.Versions) != 1 || got.Versions[0].Notes != "First cut" {
		t.Fatalf("bob's view: %d %s", w.Code, w.Body)
	}
	w = f.Do("GET", "/api/workflows/"+pub.ID+"/versions/1", "", bob)
	if w.Code != http.StatusOK {
		t.Fatalf("version: %d %s", w.Code, w.Body)
	}
	v := apitest.Decode[versionJSON](t, w)
	var paths []string
	for _, file := range v.Files {
		paths = append(paths, file.Path)
	}
	repo := f.WorkflowRegistry.Repository(apitest.AliceID, "nightly-sales")
	if !strings.HasPrefix(v.Digest, "sha256:") || v.Ref != repo+"@"+v.Digest || v.Kind != "script" ||
		v.Template != "lab" || len(v.Inputs) != 1 || !strings.Contains(v.Skill, "# Nightly sales") ||
		!slices.Equal(paths, []string{"SKILL.md", "pixi.lock", "pixi.toml", "sum.py", "workflow.yaml"}) {
		t.Fatalf("version %+v", v)
	}
	for _, leak := range []string{"eu-private", "REGION", "PGPASSWORD", "WAREHOUSE_PASSWORD", apitest.SecretValue} {
		if strings.Contains(w.Body.String(), leak) {
			t.Errorf("version answer holds %q: %s", leak, w.Body)
		}
	}
	target, err := f.WorkflowRegistry.Open(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	pulled, err := workflowbundle.Pull(t.Context(), target, v.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := pulled.File("sum.py"); string(got) != "print('sum')\n" || len(pulled.Files) != 5 {
		t.Fatalf("pulled %d files, sum.py %q", len(pulled.Files), got)
	}
}

// Publishing the same files again makes no version; a change does.
func TestPublishingTheSameFilesAgainIsRefused(t *testing.T) {
	t.Parallel()
	f, files := sharing(t, apitest.Options{})
	alice := f.Session(apitest.AliceID)
	if w := f.Do("POST", "/api/jobs/nightly-sales/publish", `{}`, alice); w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	w := f.Do("POST", "/api/jobs/nightly-sales/publish", `{}`, alice)
	if w.Code != http.StatusConflict || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgWorkflowUnchanged) {
		t.Fatalf("second publish: %d %s", w.Code, w.Body)
	}
	files.Mu.Lock()
	files.Tree["workflows/nightly-sales/sum.py"] = "print('sum by region')\n"
	files.Mu.Unlock()
	if w := f.Do("POST", "/api/jobs/nightly-sales/publish", `{}`, alice); w.Code != http.StatusCreated || apitest.Decode[workflowJSON](t, w).Latest != 2 {
		t.Fatalf("publish of a change: %d %s", w.Code, w.Body)
	}
}

// A job that does not run a workflow folder, or a folder that is not a
// workflow, is not published, saying why.
func TestPublishRefusesWhatIsNotAWorkflowFolder(t *testing.T) {
	t.Parallel()
	t.Run("a notebook job", func(t *testing.T) {
		f, _ := sharing(t, apitest.Options{})
		if _, err := f.Db.Jobs().Create(t.Context(), model.Actor{Person: apitest.AliceID}, apitest.JobObj(apitest.AliceID, "report")); err != nil {
			t.Fatal(err)
		}
		w := f.Do("POST", "/api/jobs/report/publish", `{}`, f.Session(apitest.AliceID))
		if w.Code != http.StatusUnprocessableEntity || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgWorkflowNotAFolder) {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("no workflow.yaml", func(t *testing.T) {
		f, files := sharing(t, apitest.Options{})
		files.Mu.Lock()
		delete(files.Tree, "workflows/nightly-sales/workflow.yaml")
		files.Mu.Unlock()
		w := f.Do("POST", "/api/jobs/nightly-sales/publish", `{}`, f.Session(apitest.AliceID))
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "workflow.yaml") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if list, _ := f.Db.Workflows().List(t.Context()); len(list) != 0 {
			t.Fatalf("published %+v", list)
		}
	})
}

// Publishing is a person's choice in the browser: no API token may, not
// even the owner's own; nobody but the owner may publish a job.
func TestOnlyTheOwnerInTheBrowserPublishes(t *testing.T) {
	t.Parallel()
	f, _ := sharing(t, apitest.Options{})
	alice := f.Session(apitest.AliceID)
	tok := f.NewToken(alice, `{"name":"cli","scope":"read-write"}`)
	if w := f.Bearer("POST", "/api/jobs/nightly-sales/publish", `{}`, tok.Token, nil); w.Code != http.StatusForbidden {
		t.Errorf("owner's token: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/jobs/nightly-sales/publish", `{}`, f.Session(apitest.BobID)); w.Code != http.StatusNotFound {
		t.Errorf("bob: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/jobs/nightly-sales/publish?owner="+apitest.AliceID, `{}`, f.Session(apitest.BobID)); w.Code == http.StatusCreated {
		t.Errorf("bob naming alice: %d %s", w.Code, w.Body)
	}
	if list, _ := f.Db.Workflows().List(t.Context()); len(list) != 0 {
		t.Fatalf("published %+v", list)
	}
}

// With sharing off every route answers 404, saying it is off.
func TestWorkflowsOff(t *testing.T) {
	t.Parallel()
	off := apitest.JobFixture(t, apitest.Options{Files: &apitest.StubFilesLister{Tree: salesFolder()}})
	alice := off.Session(apitest.AliceID)
	if w := off.Do("POST", "/api/jobs", fmt.Sprintf(newWorkflowJob, ""), alice); w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	for _, p := range []struct{ method, path string }{
		{"POST", "/api/jobs/nightly-sales/publish"},
		{"GET", "/api/workflows"},
		{"GET", "/api/workflows/w1"},
		{"GET", "/api/workflows/w1/versions/1"},
	} {
		w := off.Do(p.method, p.path, `{}`, alice)
		if w.Code != http.StatusNotFound || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgWorkflowsOff) {
			t.Errorf("%s %s: %d %s", p.method, p.path, w.Code, w.Body)
		}
	}
}

// What would run with more than its owner's own choice behind it is not
// published: code a coding agent made (it runs in the agent's lock, which
// a copy would not), and the platform's backup job.
func TestPublishRefusesAgentMadeAndBackupJobs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		actor model.Actor
		edit  func(*model.Job) error
		want  reasons.MessageCode
	}{
		{"agent made", model.Actor{Person: apitest.AliceID, Agent: "agent-1"},
			func(j *model.Job) error { j.Spec.Source.Path = "workflows/other"; return nil }, reasons.MsgWorkflowAgentMade},
		{"backup", model.Actor{Person: apitest.AliceID},
			func(j *model.Job) error { j.Spec.Template = model.BackupTemplate; return nil }, reasons.MsgWorkflowBackup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := sharing(t, apitest.Options{})
			job, err := f.Db.Jobs().GetByOwnerName(t.Context(), apitest.AliceID, "nightly-sales")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.Db.Jobs().UpdateSpec(t.Context(), tc.actor, job.ID, job.Version, tc.edit); err != nil {
				t.Fatal(err)
			}
			w := f.Do("POST", "/api/jobs/nightly-sales/publish", `{}`, f.Session(apitest.AliceID))
			if w.Code != http.StatusUnprocessableEntity || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(tc.want) {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		})
	}
}

// Someone no longer allowed to make jobs publishes nothing.
func TestPublishNeedsTheRightToMakeJobs(t *testing.T) {
	t.Parallel()
	off := apitest.JobFixture(t, apitest.Options{Roles: &config.Roles{Member: config.RoleBinding{Groups: []string{"members-only"}}}, Workflows: true, Files: &apitest.StubFilesLister{Tree: salesFolder()},
		People: []apitest.TestPerson{apitest.SignedIn("alice", time.Time{})}})
	job := apitest.JobObj(apitest.AliceID, "nightly-sales")
	if _, err := off.Db.Jobs().Create(t.Context(), model.Actor{Person: apitest.AliceID}, job); err != nil {
		t.Fatal(err)
	}
	if w := off.Do("POST", "/api/jobs/nightly-sales/publish", `{}`, off.Session(apitest.AliceID)); w.Code != http.StatusForbidden {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
