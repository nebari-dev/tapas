package workflows_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

const notebook = `{"cells":[]}`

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
	} `json:"versions"`
}

type versionJSON struct {
	Version    int64  `json:"version"`
	Engine     string `json:"engine"`
	Template   string `json:"template"`
	SourceName string `json:"sourceName"`
	Source     string `json:"source"`
}

// sharing is a gateway with workflow sharing on, alice's home holding the
// notebook her job runs, and alice with a job that has a plain variable and
// one from her secrets.
func sharing(t *testing.T, o apitest.Options) (*apitest.Fixture, *apitest.StubFilesLister) {
	t.Helper()
	files := &apitest.StubFilesLister{Content: notebook}
	o.Files, o.Workflows = files, true
	o.People = []apitest.TestPerson{apitest.SignedIn("alice", time.Time{}), apitest.SignedIn("bob", time.Time{})}
	f := apitest.JobFixture(t, o)
	f.WithSecretKeys()
	alice := f.Session(apitest.AliceID)
	f.CreateSecret(alice, "WAREHOUSE_PASSWORD", apitest.SecretValue)
	env := `,"env":[{"name":"REGION","value":"eu-private"},{"name":"PGPASSWORD","secret":"WAREHOUSE_PASSWORD"}]`
	if w := f.Do("POST", "/api/jobs", fmt.Sprintf(apitest.NewJob, env), alice); w.Code != http.StatusCreated {
		t.Fatalf("create job: %d %s", w.Code, w.Body)
	}
	return f, files
}

// The owner publishes their job in the browser; a colleague sees the
// workflow and its version, with the file as it was, and none of the
// owner's variables, plain or secret.
func TestPublishSharesTheJobWithoutItsVariables(t *testing.T) {
	t.Parallel()
	f, files := sharing(t, apitest.Options{})
	alice, bob := f.Session(apitest.AliceID), f.Session(apitest.BobID)
	w := f.Do("POST", "/api/jobs/nightly-sales/publish", `{"description":"Sums the day's sales.","notes":"First cut"}`, alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	pub := apitest.Decode[workflowJSON](t, w)
	if pub.Latest != 1 || pub.DisplayName != "Nightly sales" || pub.Publisher != apitest.AliceID {
		t.Fatalf("published %+v", pub)
	}
	if want := apitest.AliceID + ":reports/sales.ipynb"; len(files.Opened) != 1 || files.Opened[0] != want {
		t.Fatalf("opened %v, want %s", files.Opened, want)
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
	if v.Source != notebook || v.SourceName != "sales.ipynb" || v.Engine != "papermill" || v.Template != "lab" {
		t.Fatalf("version %+v", v)
	}
	for _, leak := range []string{"eu-private", "REGION", "PGPASSWORD", "WAREHOUSE_PASSWORD", apitest.SecretValue, "reports/"} {
		if strings.Contains(w.Body.String(), leak) {
			t.Errorf("version answer holds %q: %s", leak, w.Body)
		}
	}
	stored, err := f.Db.Workflows().Version(t.Context(), pub.ID, 1)
	if err != nil || len(stored.Spec.Env) != 0 {
		t.Fatalf("stored version %+v, %v", stored, err)
	}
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

// A job's file over the limit, or a job in a pixi environment, is not
// published, saying why.
func TestPublishRefusesWhatCannotBeShared(t *testing.T) {
	t.Parallel()
	t.Run("file too large", func(t *testing.T) {
		f, files := sharing(t, apitest.Options{})
		files.Size = model.MaxWorkflowSource + 1
		w := f.Do("POST", "/api/jobs/nightly-sales/publish", `{}`, f.Session(apitest.AliceID))
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "too large") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("environment", func(t *testing.T) {
		f, _ := sharing(t, apitest.Options{})
		files := model.EnvironmentFiles{Manifest: "[workspace]", Lock: "version: 6"}
		job := apitest.JobObj(apitest.AliceID, "in-env")
		job.Spec.Environment = &model.Environment{Source: "nebi", ID: "e1", Name: "data", Digest: files.Digest()}
		if _, err := f.Db.Jobs().CreateWith(t.Context(), model.Actor{Person: apitest.AliceID}, job, store.JobExtras{Environment: &files}); err != nil {
			t.Fatal(err)
		}
		w := f.Do("POST", "/api/jobs/in-env/publish", `{}`, f.Session(apitest.AliceID))
		if w.Code != http.StatusUnprocessableEntity || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgWorkflowEnvironment) {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
}

// With sharing off every route answers 404, saying it is off.
func TestWorkflowsOff(t *testing.T) {
	t.Parallel()
	off := apitest.JobFixture(t, apitest.Options{Files: &apitest.StubFilesLister{Content: notebook}})
	alice := off.Session(apitest.AliceID)
	if w := off.Do("POST", "/api/jobs", fmt.Sprintf(apitest.NewJob, ""), alice); w.Code != http.StatusCreated {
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

// A notebook is published without the outputs of its last run, which may
// hold data or printed tokens; its code is kept.
func TestPublishLeavesNotebookOutputsOut(t *testing.T) {
	t.Parallel()
	f, files := sharing(t, apitest.Options{})
	files.Content = `{"cells":[{"cell_type":"code","source":["print(key)"],"execution_count":3,` +
		`"outputs":[{"output_type":"stream","text":["sk-private-0451"]}]},{"cell_type":"markdown","source":["# Sales"]}],"nbformat":4}`
	w := f.Do("POST", "/api/jobs/nightly-sales/publish", `{}`, f.Session(apitest.AliceID))
	if w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	v, err := f.Db.Workflows().Version(t.Context(), apitest.Decode[workflowJSON](t, w).ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	src := string(v.Source)
	if strings.Contains(src, "sk-private-0451") || !strings.Contains(src, "print(key)") || !strings.Contains(src, "# Sales") ||
		!strings.Contains(src, `"outputs":[]`) || !strings.Contains(src, `"execution_count":null`) {
		t.Fatalf("published notebook %s", src)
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
			func(j *model.Job) error { j.Spec.Source.Path = "reports/other.ipynb"; return nil }, reasons.MsgWorkflowAgentMade},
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
	off := apitest.JobFixture(t, apitest.Options{Roles: &config.Roles{Member: config.RoleBinding{Groups: []string{"members-only"}}}, Workflows: true, Files: &apitest.StubFilesLister{Content: notebook},
		People: []apitest.TestPerson{apitest.SignedIn("alice", time.Time{})}})
	job := apitest.JobObj(apitest.AliceID, "nightly-sales")
	if _, err := off.Db.Jobs().Create(t.Context(), model.Actor{Person: apitest.AliceID}, job); err != nil {
		t.Fatal(err)
	}
	if w := off.Do("POST", "/api/jobs/nightly-sales/publish", `{}`, off.Session(apitest.AliceID)); w.Code != http.StatusForbidden {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
