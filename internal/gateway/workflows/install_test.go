package workflows_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

type installedJSON struct {
	Name      string `json:"name"`
	Installed *struct {
		Workflow string `json:"workflow"`
		Version  int64  `json:"version"`
	} `json:"installed"`
}

// published is sharing with alice's job given a schedule and an approved
// connector grant, then published; it answers the workflow's id.
func published(t *testing.T) (*apitest.Fixture, *apitest.StubFilesLister, string) {
	t.Helper()
	f, files := sharing(t, apitest.Options{})
	job, err := f.Db.Jobs().GetByOwnerName(t.Context(), apitest.AliceID, "nightly-sales")
	if err != nil {
		t.Fatal(err)
	}
	grant := model.JobConnectors{
		Calls: []model.JobConnectorCall{{Tool: "mail__list", ConnectorID: "c1", ConnectorURL: "https://mail.example.com", Mode: "read"}},
		Plan:  "p1", ApprovedBy: apitest.AliceID, ApprovedAt: time.Now(),
	}
	if _, err := f.Db.Jobs().Grant(t.Context(), model.Actor{Person: apitest.AliceID}, job.ID, job.Version, grant, func(j *model.Job) error {
		j.Spec.Schedule = &model.JobSchedule{Cron: "0 6 * * *", TimeZone: "UTC"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := f.Do("POST", "/api/jobs/nightly-sales/publish", `{}`, f.Session(apitest.AliceID))
	if w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	return f, files, apitest.Decode[workflowJSON](t, w).ID
}

func install(t *testing.T, f *apitest.Fixture, id string) installedJSON {
	t.Helper()
	w := f.Do("POST", "/api/workflows/"+id+"/install", `{"displayName":"Bob sales"}`, f.Session(apitest.BobID))
	if w.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	return apitest.Decode[installedJSON](t, w)
}

// Bob's copy of alice's workflow is bob's job: his home holds its file, and
// it has none of alice's variables, secrets or connector grant. Its
// schedule starts paused. Alice cannot reach it.
func TestInstalledCopyIsTheInstallersOwn(t *testing.T) {
	t.Parallel()
	f, files, id := published(t)
	got := install(t, f, id)
	if got.Name != "bob-sales" || got.Installed == nil || got.Installed.Workflow != id || got.Installed.Version != 1 {
		t.Fatalf("installed %+v", got)
	}
	job, err := f.Db.Jobs().GetByOwnerName(t.Context(), apitest.BobID, got.Name)
	if err != nil {
		t.Fatal(err)
	}
	if job.Owner != apitest.BobID || len(job.Spec.Env) != 0 || job.Connectors != nil || job.Spec.Environment != nil {
		t.Fatalf("bob's copy holds alice's: owner %s env %+v connectors %+v", job.Owner, job.Spec.Env, job.Connectors)
	}
	if b := f.JobBindings(apitest.BobID, got.Name); len(b) != 0 {
		t.Fatalf("bob's copy has secret bindings %+v", b)
	}
	if sc := job.Spec.Schedule; sc == nil || !sc.Paused || sc.Cron != "0 6 * * *" {
		t.Fatalf("schedule %+v, want alice's, paused", sc)
	}
	if want := "Workflows/nightly-sales/v1/sales.ipynb"; job.Spec.Source.Path != want {
		t.Fatalf("source %q, want %q", job.Spec.Source.Path, want)
	}
	if len(files.Puts) != 1 || !strings.HasPrefix(files.Puts[0], apitest.BobID+":Workflows/nightly-sales/v1/sales.ipynb:") ||
		!strings.HasSuffix(files.Puts[0], ":"+notebook) {
		t.Fatalf("puts %v: want the notebook in bob's home only", files.Puts)
	}
	if w := f.Do("GET", "/api/jobs/"+got.Name+"?owner="+apitest.BobID, "", f.Session(apitest.AliceID)); w.Code != http.StatusNotFound {
		t.Fatalf("alice reads bob's copy: %d %s", w.Code, w.Body)
	}
}

// A new version changes no copy; its owner moves it forward and back.
func TestCopyMovesBetweenVersionsOnlyWhenItsOwnerSays(t *testing.T) {
	t.Parallel()
	f, files, id := published(t)
	got := install(t, f, id)
	files.Content = `{"cells":[{"cell_type":"markdown","source":["v2"]}]}`
	if w := f.Do("POST", "/api/jobs/nightly-sales/publish", `{"notes":"v2"}`, f.Session(apitest.AliceID)); w.Code != http.StatusCreated {
		t.Fatalf("publish v2: %d %s", w.Code, w.Body)
	}
	job, _ := f.Db.Jobs().GetByOwnerName(t.Context(), apitest.BobID, got.Name)
	if job.Installed.Version != 1 || job.Spec.Source.Path != "Workflows/nightly-sales/v1/sales.ipynb" {
		t.Fatalf("publishing v2 changed bob's copy: %+v %+v", job.Installed, job.Spec.Source)
	}
	bob := f.Session(apitest.BobID)
	path := "/api/jobs/" + got.Name + "/workflow-version"
	for _, v := range []int64{2, 1} {
		w := f.Do("PUT", path, fmt.Sprintf(`{"version":%d}`, v), bob)
		if w.Code != http.StatusOK {
			t.Fatalf("to v%d: %d %s", v, w.Code, w.Body)
		}
		job, _ = f.Db.Jobs().GetByOwnerName(t.Context(), apitest.BobID, got.Name)
		if job.Installed.Version != v || job.Spec.Source.Path != fmt.Sprintf("Workflows/nightly-sales/v%d/sales.ipynb", v) {
			t.Fatalf("after moving to v%d: %+v %+v", v, job.Installed, job.Spec.Source)
		}
		if !job.Spec.Schedule.Paused {
			t.Fatalf("moving to v%d resumed the schedule", v)
		}
	}
	if !strings.HasSuffix(files.Puts[1], `:{"cells":[{"cell_type":"markdown","source":["v2"]}]}`) || !strings.HasSuffix(files.Puts[2], ":"+notebook) {
		t.Fatalf("puts %v: want v2's file, then v1's again", files.Puts)
	}
}

// Installing and changing a copy's version are a person's own choice in
// the browser; only the copy's owner changes its version, and only of a
// job installed from a workflow.
func TestInstallAndVersionChangeAreTheOwnersInTheBrowser(t *testing.T) {
	t.Parallel()
	f, _, id := published(t)
	tok := f.NewToken(f.Session(apitest.BobID), `{"name":"cli","scope":"read-write"}`)
	w := f.Bearer("POST", "/api/workflows/"+id+"/install", `{}`, tok.Token, nil)
	if w.Code != http.StatusForbidden || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgWorkflowSessionOnly) {
		t.Fatalf("install with a token: %d %s", w.Code, w.Body)
	}
	got := install(t, f, id)
	path := "/api/jobs/" + got.Name + "/workflow-version"
	if w := f.Bearer("PUT", path, `{"version":1}`, tok.Token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("version change with a token: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", path+"?owner="+apitest.BobID, `{"version":1}`, f.Session(apitest.AliceID)); w.Code != http.StatusNotFound {
		t.Fatalf("alice changes bob's copy: %d %s", w.Code, w.Body)
	}
	w = f.Do("PUT", "/api/jobs/nightly-sales/workflow-version", `{"version":1}`, f.Session(apitest.AliceID))
	if w.Code != http.StatusConflict || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgJobNotInstalled) {
		t.Fatalf("alice's own job: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", path, `{"version":7}`, f.Session(apitest.BobID)); w.Code != http.StatusNotFound {
		t.Fatalf("missing version: %d %s", w.Code, w.Body)
	}
}

// A move gives the new code none of the credentials the owner gave the
// old: the copy's secret bindings are removed with its connector grant,
// and its schedule pauses until the owner resumes it. Plain values stay.
func TestMoveLeavesTheNewCodeNoCredentials(t *testing.T) {
	t.Parallel()
	f, _, id := published(t)
	got := install(t, f, id)
	bob := f.Session(apitest.BobID)
	f.CreateSecret(bob, "BOB_TOKEN", apitest.SecretValue)
	env := `{"env":[{"name":"REGION","value":"us"},{"name":"TOKEN","secret":"BOB_TOKEN"}]}`
	if w := f.Do("PUT", "/api/jobs/"+got.Name+"/env", env, bob); w.Code != http.StatusOK {
		t.Fatalf("set env: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/jobs/"+got.Name+"/resume", "", bob); w.Code != http.StatusOK {
		t.Fatalf("resume: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/jobs/nightly-sales/publish", `{}`, f.Session(apitest.AliceID)); w.Code != http.StatusCreated {
		t.Fatalf("publish v2: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", "/api/jobs/"+got.Name+"/workflow-version", `{"version":2}`, bob); w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body)
	}
	job, _ := f.Db.Jobs().GetByOwnerName(t.Context(), apitest.BobID, got.Name)
	if b := f.JobBindings(apitest.BobID, got.Name); len(b) != 0 {
		t.Fatalf("bindings after the move: %+v", b)
	}
	if !job.Spec.Schedule.Paused {
		t.Fatal("the move left the schedule running")
	}
	if len(job.Spec.Env) != 1 || job.Spec.Env[0] != (model.EnvVar{Name: "REGION", Value: "us"}) {
		t.Fatalf("plain values after the move: %+v", job.Spec.Env)
	}
}

// A version whose template gives runs an API token is neither installed
// nor moved to: the publisher's code would act as the installer through
// the whole API.
func TestNoCopyRunsWithAnAPIToken(t *testing.T) {
	t.Parallel()
	f, _, id := published(t)
	got := install(t, f, id)
	tpl, err := f.Db.Templates().Get(t.Context(), "lab")
	if err != nil {
		t.Fatal(err)
	}
	tpl.Spec.APIToken = true
	if _, err := f.Db.Templates().Put(t.Context(), model.Actor{Person: apitest.AliceID}, tpl, tpl.Version); err != nil {
		t.Fatal(err)
	}
	w := f.Do("POST", "/api/workflows/"+id+"/install", `{"displayName":"Second copy"}`, f.Session(apitest.BobID))
	if w.Code != http.StatusUnprocessableEntity || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgWorkflowAPIToken, "lab") {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	w = f.Do("PUT", "/api/jobs/"+got.Name+"/workflow-version", `{"version":1}`, f.Session(apitest.BobID))
	if w.Code != http.StatusUnprocessableEntity || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgWorkflowAPIToken, "lab") {
		t.Fatalf("move: %d %s", w.Code, w.Body)
	}
}
