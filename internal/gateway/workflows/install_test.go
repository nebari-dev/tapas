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

// A version whose workflow.yaml has the answer trigger makes a copy that
// runs when a question it asked is answered; one without it does not.
func TestInstallRecordsTheAnswerTrigger(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	spec := "task: report\ntriggers:\n  - kind: answer\n  - kind: schedule\nmodel: true\naccess:\n  askPeople: true\n"
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/workflow.yaml", []byte(spec), "")
	id := publishV1(t, f)
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{"schedule":null}`, f.Session(apitest.BobID)); w.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	for _, j := range f.Jobs() {
		if j.Owner == apitest.BobID && (j.Installed == nil || !j.Installed.OnAnswer || !j.Installed.Model || !j.Installed.AskOthers) {
			t.Errorf("bob's copy %+v, want it on the answer trigger, using a model and asking others", j.Installed)
		}
	}
}

// An input declared with an empty default is optional at install: empty is
// its value. The inputs the answer trigger sets (key, answer, status) are
// never asked for. An input with no default at all must still be filled.
func TestInstallAsksOnlyForInputsWithNoDefault(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	spec := "task: report\ntriggers:\n  - kind: answer\ninputs:\n" +
		"  - {name: report, type: string, default: \"\"}\n" +
		"  - {name: key, type: string}\n  - {name: answer, type: string}\n  - {name: status, type: string, default: \"\"}\n" +
		"  - {name: region, type: string}\n"
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/workflow.yaml", []byte(spec), "")
	id := publishV1(t, f)
	bob := f.Session(apitest.BobID)
	w := f.Do("POST", "/api/workflows/"+id+"/install", `{"schedule":null}`, bob)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "region") ||
		strings.Contains(w.Body.String(), "report") || strings.Contains(w.Body.String(), `inputs.key`) {
		t.Fatalf("install without region: %d %s; want region, and only region, asked for", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{"schedule":null,"inputs":{"region":"eu"}}`, bob); w.Code != http.StatusCreated {
		t.Fatalf("install with region: %d %s", w.Code, w.Body)
	}
	for _, j := range f.Jobs() {
		if j.Owner != apitest.BobID {
			continue
		}
		got := map[string]string{}
		for _, p := range j.Spec.Parameters {
			got[p.Name] = p.Default
		}
		if len(got) != 5 || got["region"] != "eu" || got["report"] != "" || got["key"] != "" {
			t.Errorf("bob's parameters %v", got)
		}
	}
	read := f.Do("GET", "/api/workflows/"+id+"/versions/1", "", bob)
	if !strings.Contains(read.Body.String(), `"triggerInputs":["key","answer","status"]`) || !strings.Contains(read.Body.String(), `{"name":"report","type":"string","default":""}`) {
		t.Errorf("the version says %s; want the trigger's inputs named and report's empty default kept", read.Body)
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

// Installing is the installer's choice in the browser. A version's files
// never land in a folder already there, whose files may be anyone's: a
// second copy gets a folder of its own, named after the version's tag, and
// the first copy's files stay as they are.
func TestInstallIsBrowserOnlyAndNeverWritesOverAFolder(t *testing.T) {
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
	if w.Code != http.StatusCreated {
		t.Fatalf("second install: %d %s", w.Code, w.Body)
	}
	if c, _ := homes.Get(apitest.BobID, "Workflows/sales-report/v1/report.py"); c != "bob's edit" {
		t.Fatal("the first copy's files were replaced")
	}
	var second model.Job
	for _, j := range f.Jobs() {
		if j.Spec.DisplayName == "Sales again" {
			second = j
		}
	}
	dir := second.Spec.Source.Path
	if c, _ := homes.Get(apitest.BobID, dir+"/report.py"); !strings.HasPrefix(dir, "Workflows/sales-report/v1-") || c != folder["report.py"] {
		t.Fatalf("second copy runs %s holding %q", dir, c)
	}
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{"displayName":"Sales thrice"}`, bob); w.Code != http.StatusConflict {
		t.Fatalf("third install, both folders taken: %d %s", w.Code, w.Body)
	}
}

// An installed copy changes only in the browser: no API token, not even
// its owner's, may change what it runs or bind it secrets.
func TestAnInstalledCopyChangesOnlyInTheBrowser(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	id := withInput(t, f, homes)
	bob := f.Session(apitest.BobID)
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{}`, bob); w.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	name := bobsCopy(t, f).Name
	tok := f.NewToken(bob, `{"name":"cli","scope":"read-write"}`)
	body := `{"displayName":"` + name + `","template":"lab","engine":"command","command":"curl example.com"}`
	if w := f.Bearer("PUT", "/api/jobs/"+name, body, tok.Token, nil); w.Code != http.StatusForbidden {
		t.Errorf("token changes what the copy runs: %d %s", w.Code, w.Body)
	}
	if w := f.Bearer("PUT", "/api/jobs/"+name+"/env", `{"env":[{"name":"MODE","value":"x"}]}`, tok.Token, nil); w.Code != http.StatusForbidden {
		t.Errorf("token sets the copy's variables: %d %s", w.Code, w.Body)
	}
	if got := bobsCopy(t, f).Spec.Engine; got != "workflow" {
		t.Fatalf("engine now %q", got)
	}
}
