package workflows_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
)

// withInput publishes alice's folder with an input "region" (default eu)
// and answers the workflow's id.
func withInput(t *testing.T, f *apitest.Fixture, homes *apitest.MemHomes) string {
	t.Helper()
	spec := folder["workflow.yaml"] + "inputs:\n  - name: region\n    type: string\n    default: eu\n"
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/workflow.yaml", []byte(spec), "")
	return publishV1(t, f)
}

type installedJSON struct {
	Job struct {
		Name      string `json:"name"`
		Installed *struct {
			Workflow string `json:"workflow"`
			Version  int64  `json:"version"`
		} `json:"installed"`
	} `json:"job"`
}

// bob installs alice's workflow: the version's files land in his home
// under Workflows/<name>/v<N>/, and his own job runs its pixi task there,
// with his schedule (paused) and his input values, and nothing of alice's.
func TestInstallMakesTheInstallersOwnPausedCopy(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	id := withInput(t, f, homes)
	bob := f.Session(apitest.BobID)
	w := f.Do("POST", "/api/workflows/"+id+"/install",
		`{"schedule":{"cron":"30 7 * * 1-5","timeZone":"Europe/London"},"inputs":{"region":"us"}}`, bob)
	if w.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	got := apitest.Decode[installedJSON](t, w)
	if got.Job.Installed == nil || got.Job.Installed.Workflow != id || got.Job.Installed.Version != 1 {
		t.Fatalf("installed %+v", got.Job)
	}
	files := homes.Under(apitest.BobID, "Workflows/sales-report/v1")
	if files["report.py"] != folder["report.py"] || files["SKILL.md"] != folder["SKILL.md"] || files["data/regions.csv"] != folder["data/regions.csv"] {
		t.Fatalf("bob's folder holds %v", files)
	}
	var job model.Job
	for _, j := range f.Jobs() {
		if j.Owner == apitest.BobID {
			job = j
		}
	}
	s := job.Spec
	if s.Engine != model.EngineWorkflow || s.Source.Path != "Workflows/sales-report/v1" || !slices.Equal(s.Command, []string{"report"}) {
		t.Fatalf("bob's job runs %+v", s)
	}
	if s.Schedule == nil || s.Schedule.Cron != "30 7 * * 1-5" || s.Schedule.TimeZone != "Europe/London" || !s.Schedule.Paused {
		t.Errorf("schedule %+v, want bob's, paused", s.Schedule)
	}
	if len(s.Parameters) != 1 || s.Parameters[0].Name != "region" || s.Parameters[0].Default != "us" {
		t.Errorf("parameters %+v", s.Parameters)
	}
	if len(s.Env) != 0 || job.Connectors != nil || job.Installed == nil {
		t.Errorf("job %+v", job)
	}
}

// Without a schedule the copy runs only when its owner asks.
func TestInstallWithoutAScheduleRunsOnDemand(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	id := withInput(t, f, homes)
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{"schedule":null}`, f.Session(apitest.BobID)); w.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	for _, j := range f.Jobs() {
		if j.Owner == apitest.BobID && (j.Spec.Schedule != nil || j.Spec.Parameters[0].Default != "eu") {
			t.Fatalf("job %+v", j.Spec)
		}
	}
}

// An input the workflow does not have, or a value of the wrong type, is
// refused, and nothing is written.
func TestInstallRefusesUnknownInputs(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	id := withInput(t, f, homes)
	bob := f.Session(apitest.BobID)
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{"inputs":{"nope":"x"}}`, bob); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("unknown input: %d %s", w.Code, w.Body)
	}
	if len(homes.Under(apitest.BobID, "Workflows")) != 0 {
		t.Error("files were written")
	}
}

// Installing is the installer's choice in the browser; a second copy of the
// same version would land on the first one's files and is refused.
func TestInstallIsOncePerVersionAndBrowserOnly(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	id := withInput(t, f, homes)
	bob := f.Session(apitest.BobID)
	tok := f.NewToken(bob, `{"name":"cli","scope":"read-write"}`)
	if w := f.Bearer("POST", "/api/workflows/"+id+"/install", `{}`, tok.Token, nil); w.Code != http.StatusForbidden {
		t.Errorf("token: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{}`, bob); w.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	homes.Save(t.Context(), apitest.BobID, "Workflows/sales-report/v1/report.py", []byte("bob's edit"), "")
	w := f.Do("POST", "/api/workflows/"+id+"/install", `{"displayName":"Sales again"}`, bob)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Workflows/sales-report/v1") {
		t.Fatalf("second install: %d %s", w.Code, w.Body)
	}
	if c, _ := homes.Get(apitest.BobID, "Workflows/sales-report/v1/report.py"); c != "bob's edit" {
		t.Fatal("the first copy's files were replaced")
	}
}
