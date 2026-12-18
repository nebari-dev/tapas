package workflows_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

type fileJSON struct {
	Path   string  `json:"path"`
	Size   int64   `json:"size"`
	Digest string  `json:"digest"`
	Text   *string `json:"text"`
}

type versionDetailJSON struct {
	versionJSON
	Ref      string     `json:"ref"`
	Skill    string     `json:"skill"`
	Files    []fileJSON `json:"files"`
	Workflow struct {
		Task     string `json:"task"`
		Triggers []struct {
			Kind     string `json:"kind"`
			Cron     string `json:"cron"`
			TimeZone string `json:"timeZone"`
		} `json:"triggers"`
		Inputs []struct {
			Name    string `json:"name"`
			Type    string `json:"type"`
			Default string `json:"default"`
		} `json:"inputs"`
		Access struct {
			Calls []struct {
				Connector string `json:"connector"`
				Tool      string `json:"tool"`
			} `json:"calls"`
		} `json:"access"`
	} `json:"workflow"`
}

// publishV1 publishes alice's folder as version 1 and answers its id.
func publishV1(t *testing.T, f *apitest.Fixture) string {
	t.Helper()
	w := f.Do("POST", "/api/workflows/publish", `{"folder":"flows/sales","changes":"First cut"}`, f.Session(apitest.AliceID))
	if w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	return apitest.Decode[publishedJSON](t, w).Workflow.ID
}

// A colleague lists the workflows, reads one with its versions, and reads
// a version: its files with their digests, SKILL.md, and what
// workflow.yaml says runs, when and with what inputs.
func TestColleaguesReadAWorkflowAndItsFiles(t *testing.T) {
	t.Parallel()
	f, _, _ := published(t)
	id := publishV1(t, f)
	bob := f.Session(apitest.BobID)

	w := f.Do("GET", "/api/workflows", "", bob)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"id":"`+id+`"`) {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	w = f.Do("GET", "/api/workflows/"+id, "", bob)
	got := apitest.Decode[struct {
		workflowJSON
		Versions []versionDetailJSON `json:"versions"`
	}](t, w)
	if w.Code != http.StatusOK || got.Name != "sales-report" || len(got.Versions) != 1 || got.Versions[0].Changes != "First cut" ||
		!strings.Contains(got.Versions[0].Ref, "@sha256:") {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}

	w = f.Do("GET", "/api/workflows/"+id+"/versions/1", "", bob)
	if w.Code != http.StatusOK {
		t.Fatalf("version: %d %s", w.Code, w.Body)
	}
	v := apitest.Decode[versionDetailJSON](t, w)
	if v.Workflow.Task != "report" || len(v.Workflow.Triggers) != 1 || v.Workflow.Triggers[0].Cron != "0 6 * * *" {
		t.Errorf("workflow %+v", v.Workflow)
	}
	if !strings.Contains(v.Skill, "Run it nightly.") {
		t.Errorf("skill %q", v.Skill)
	}
	var paths []string
	for _, file := range v.Files {
		paths = append(paths, file.Path)
		if !strings.HasPrefix(file.Digest, "sha256:") {
			t.Errorf("file %s digest %q", file.Path, file.Digest)
		}
		if file.Path == "report.py" && (file.Text == nil || *file.Text != folder["report.py"]) {
			t.Errorf("report.py text %v", file.Text)
		}
	}
	for p := range folder {
		if !slices.Contains(paths, p) {
			t.Errorf("files %v lack %s", paths, p)
		}
	}
}

// Version 2 adds a file, an input and a connector call; what changed
// lists them against version 1.
func TestWhatChangedBetweenTwoVersions(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	id := publishV1(t, f)
	alice := f.Session(apitest.AliceID)
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/notes.md", []byte("new"), "")
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/report.py", []byte("print('v2')\n"), "")
	homes.RemoveFile(apitest.AliceID, "flows/sales/data/regions.csv")
	spec := folder["workflow.yaml"] + "inputs:\n  - name: region\n    type: string\n    default: eu\naccess:\n  calls: [github__create_issue]\n"
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/workflow.yaml", []byte(spec), "")
	if w := f.Do("POST", "/api/workflows/publish", `{"folder":"flows/sales"}`, alice); w.Code != http.StatusCreated {
		t.Fatalf("publish v2: %d %s", w.Code, w.Body)
	}
	w := f.Do("GET", "/api/workflows/"+id+"/versions/2/changes?from=1", "", f.Session(apitest.BobID))
	if w.Code != http.StatusOK {
		t.Fatalf("changes: %d %s", w.Code, w.Body)
	}
	got := apitest.Decode[struct {
		Files []struct {
			Path   string `json:"path"`
			Change string `json:"change"`
		} `json:"files"`
		AccessAdded struct {
			Calls []struct {
				Tool string `json:"tool"`
			} `json:"calls"`
		} `json:"accessAdded"`
		InputsAdded []struct {
			Name string `json:"name"`
		} `json:"inputsAdded"`
	}](t, w)
	changes := map[string]string{}
	for _, c := range got.Files {
		changes[c.Path] = c.Change
	}
	want := map[string]string{"notes.md": "added", "report.py": "changed", "workflow.yaml": "changed", "data/regions.csv": "removed"}
	for p, c := range want {
		if changes[p] != c {
			t.Errorf("change of %s = %q, want %q (all: %v)", p, changes[p], c, changes)
		}
	}
	if len(changes) != len(want) {
		t.Errorf("changes %v, want only %v", changes, want)
	}
	if len(got.AccessAdded.Calls) != 1 || got.AccessAdded.Calls[0].Tool != "github__create_issue" {
		t.Errorf("access added %+v", got.AccessAdded)
	}
	if len(got.InputsAdded) != 1 || got.InputsAdded[0].Name != "region" {
		t.Errorf("inputs added %+v", got.InputsAdded)
	}
}

func TestAMissingVersionIsNotFound(t *testing.T) {
	t.Parallel()
	f, _, _ := published(t)
	id := publishV1(t, f)
	bob := f.Session(apitest.BobID)
	for _, p := range []string{"/api/workflows/nope", "/api/workflows/" + id + "/versions/2", "/api/workflows/" + id + "/versions/1/changes?from=3"} {
		if w := f.Do("GET", p, "", bob); w.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d %s", p, w.Code, w.Body)
		}
	}
}

// A version of many small files costs one view a bounded number of
// registry reads: the text of at most 64 files is shown.
func TestAVersionViewReadsABoundedNumberOfFiles(t *testing.T) {
	t.Parallel()
	f, reg, homes := published(t)
	for i := range 100 {
		homes.Save(t.Context(), apitest.AliceID, fmt.Sprintf("flows/sales/notes/%03d.txt", i), []byte("x"), "")
	}
	id := publishV1(t, f)
	before := reg.Pulls()
	w := f.Do("GET", "/api/workflows/"+id+"/versions/1", "", f.Session(apitest.BobID))
	if w.Code != http.StatusOK {
		t.Fatalf("version: %d %s", w.Code, w.Body)
	}
	v := apitest.Decode[versionDetailJSON](t, w)
	texts := 0
	for _, file := range v.Files {
		if file.Text != nil {
			texts++
		}
	}
	if len(v.Files) < 100 || texts != 64 || reg.Pulls()-before > 64+2 {
		t.Fatalf("%d files, %d with text, %d reads", len(v.Files), texts, reg.Pulls()-before)
	}
}
