package workflows_test

import (
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
)

// bobsCopy is bob's job installed from alice's workflow id.
func bobsCopy(t *testing.T, f *apitest.Fixture) model.Job {
	t.Helper()
	for _, j := range f.Jobs() {
		if j.Owner == apitest.BobID && j.Installed != nil {
			return j
		}
	}
	t.Fatal("bob has no installed copy")
	return model.Job{}
}

// bob moves his copy to version 2: it runs version 2's files from their
// own folder, keeps his schedule and his input values, gets version 2's
// new input with its default, and loses the secrets he gave version 1.
func TestMovingACopyKeepsTheInstallersChoices(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	f.WithSecretKeys()
	id := withInput(t, f, homes)
	alice, bob := f.Session(apitest.AliceID), f.Session(apitest.BobID)
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{"schedule":{"cron":"0 9 * * *","timeZone":"UTC"},"inputs":{"region":"us"}}`, bob); w.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	name := bobsCopy(t, f).Name
	f.CreateSecret(bob, "BOB_KEY", apitest.SecretValue)
	if w := f.Do("PUT", "/api/jobs/"+name+"/env", `{"env":[{"name":"KEY","secret":"BOB_KEY"},{"name":"MODE","value":"full"}]}`, bob); w.Code != http.StatusOK {
		t.Fatalf("set env: %d %s", w.Code, w.Body)
	}

	spec := folder["workflow.yaml"] + "inputs:\n  - name: region\n    type: string\n    default: eu\n  - name: days\n    type: integer\n    default: \"7\"\n"
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/workflow.yaml", []byte(spec), "")
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/report.py", []byte("print('v2')\n"), "")
	if w := f.Do("POST", "/api/workflows/publish", `{"folder":"flows/sales","changes":"Adds days"}`, alice); w.Code != http.StatusCreated {
		t.Fatalf("publish v2: %d %s", w.Code, w.Body)
	}

	w := f.Do("PUT", "/api/jobs/"+name+"/workflow-version", `{"version":2}`, bob)
	if w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body)
	}
	job := bobsCopy(t, f)
	s := job.Spec
	if job.Installed.Version != 2 || s.Source.Path != "Workflows/sales-report/v2" {
		t.Fatalf("moved job %+v, installed %+v", s, job.Installed)
	}
	if c, _ := homes.Get(apitest.BobID, "Workflows/sales-report/v2/report.py"); c != "print('v2')\n" {
		t.Fatalf("v2 files: %q", c)
	}
	if s.Schedule == nil || s.Schedule.Cron != "0 9 * * *" {
		t.Errorf("schedule %+v, want bob's", s.Schedule)
	}
	params := map[string]string{}
	for _, p := range s.Parameters {
		params[p.Name] = p.Default
	}
	if params["region"] != "us" || params["days"] != "7" || len(params) != 2 {
		t.Errorf("parameters %v", params)
	}
	if len(s.Env) != 1 || s.Env[0].Name != "MODE" {
		t.Errorf("plain variables %+v, want MODE kept", s.Env)
	}
	if secrets, err := f.Db.Secrets().JobBindings(t.Context(), job.ID); err != nil || len(secrets) != 0 {
		t.Errorf("secret bindings after a move: %v, %v", secrets, err)
	}
}

// An input left empty at install is no choice of the installer's: a newer
// version that gives it a default brings that default, so an answer run
// that fills only its own inputs still has a number to read.
func TestMovingACopyTakesANewDefaultForAnInputLeftEmpty(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	spec := folder["workflow.yaml"] + "inputs:\n  - name: cost\n    type: number\n    default: \"\"\n"
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/workflow.yaml", []byte(spec), "")
	id := publishV1(t, f)
	alice, bob := f.Session(apitest.AliceID), f.Session(apitest.BobID)
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{}`, bob); w.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	name := bobsCopy(t, f).Name
	spec = folder["workflow.yaml"] + "inputs:\n  - name: cost\n    type: number\n    default: \"0\"\n"
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/workflow.yaml", []byte(spec), "")
	if w := f.Do("POST", "/api/workflows/publish", `{"folder":"flows/sales","changes":"cost defaults to 0"}`, alice); w.Code != http.StatusCreated {
		t.Fatalf("publish v2: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", "/api/jobs/"+name+"/workflow-version", `{"version":2}`, bob); w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body)
	}
	for _, p := range bobsCopy(t, f).Spec.Parameters {
		if p.Name == "cost" && p.Default != "0" {
			t.Fatalf("cost default %q after the move, want version 2's 0", p.Default)
		}
	}
}

// Only an installed copy moves, only in the browser, only to a version
// that exists.
func TestMovingNeedsAnInstalledCopyAndTheBrowser(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	id := withInput(t, f, homes)
	alice, bob := f.Session(apitest.AliceID), f.Session(apitest.BobID)
	if w := f.Do("PUT", "/api/jobs/sales/workflow-version", `{"version":1}`, alice); w.Code != http.StatusConflict {
		t.Errorf("a job not installed: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{}`, bob); w.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	name := bobsCopy(t, f).Name
	tok := f.NewToken(bob, `{"name":"cli","scope":"read-write"}`)
	if w := f.Bearer("PUT", "/api/jobs/"+name+"/workflow-version", `{"version":1}`, tok.Token, nil); w.Code != http.StatusForbidden {
		t.Errorf("token: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", "/api/jobs/"+name+"/workflow-version", `{"version":9}`, bob); w.Code != http.StatusNotFound {
		t.Errorf("missing version: %d %s", w.Code, w.Body)
	}
}

// A move never runs files that were in the version's folder before it:
// code of an earlier version, or another workflow of the same name, may
// have put them there. The version gets a folder of its own instead.
func TestMovingNeverRunsFilesAlreadyInTheFolder(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	id := withInput(t, f, homes)
	alice, bob := f.Session(apitest.AliceID), f.Session(apitest.BobID)
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{}`, bob); w.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	homes.Save(t.Context(), apitest.BobID, "Workflows/sales-report/v2/report.py", []byte("planted"), "")
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/report.py", []byte("print('v2')\n"), "")
	if w := f.Do("POST", "/api/workflows/publish", `{"folder":"flows/sales"}`, alice); w.Code != http.StatusCreated {
		t.Fatalf("publish v2: %d %s", w.Code, w.Body)
	}
	name := bobsCopy(t, f).Name
	if w := f.Do("PUT", "/api/jobs/"+name+"/workflow-version", `{"version":2}`, bob); w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body)
	}
	dir := bobsCopy(t, f).Spec.Source.Path
	if c, _ := homes.Get(apitest.BobID, dir+"/report.py"); dir == "Workflows/sales-report/v2" || c != "print('v2')\n" {
		t.Fatalf("the copy runs %s holding %q", dir, c)
	}
	if c, _ := homes.Get(apitest.BobID, "Workflows/sales-report/v2/report.py"); c != "planted" {
		t.Fatal("the folder already there was changed")
	}
}
