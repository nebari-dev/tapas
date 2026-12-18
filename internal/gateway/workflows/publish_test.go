package workflows_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/workflows"
	"github.com/nebari-dev/javo/internal/gateway/workflows/workflowstest"
)

// folder is a workflow folder in alice's home: what her job runs.
var folder = map[string]string{
	"SKILL.md":         "---\nname: sales-report\ndescription: Sums the day's sales.\n---\nRun it nightly.\n",
	"workflow.yaml":    "task: report\ntriggers:\n  - kind: schedule\n    cron: \"0 6 * * *\"\n    timeZone: Europe/Berlin\n",
	"pixi.toml":        "[workspace]\nname = \"sales-report\"\n[tasks]\nreport = \"python report.py\"\n",
	"pixi.lock":        "version: 6\n",
	"report.py":        "print('sales')\n",
	"report.ipynb":     `{"cells":[{"cell_type":"code","source":"print(1)","outputs":[{"text":"customer list"}],"execution_count":3}],"metadata":{}}`,
	"data/regions.csv": "eu\nus\n",
}

// published is a gateway with sharing on, alice's home holding folder
// under flows/sales, her job running its report.py, and an empty registry
// and catalogue.
func published(t *testing.T) (*apitest.Fixture, *workflowstest.Registry, *workflowstest.Catalogue, *apitest.MemHomes) {
	t.Helper()
	home := map[string]string{}
	for p, c := range folder {
		home[apitest.AliceID+"/flows/sales/"+p] = c
	}
	homes := apitest.NewMemHomes(home)
	reg, cat := workflowstest.NewRegistry(), workflowstest.NewCatalogue()
	o := apitest.Options{Homes: homes, Workflows: workflows.Options{Enabled: true, Bundles: reg, Catalogue: cat}}
	o.People = []apitest.TestPerson{apitest.SignedIn("alice", time.Time{}), apitest.SignedIn("bob", time.Time{})}
	f := apitest.JobFixture(t, o)
	job := `{"displayName":"Sales","template":"lab","engine":"papermill","source":"flows/sales/report.ipynb"}`
	if w := f.Do("POST", "/api/jobs", job, f.Session(apitest.AliceID)); w.Code != http.StatusCreated {
		t.Fatalf("create job: %d %s", w.Code, w.Body)
	}
	return f, reg, cat, homes
}

type workflowJSON struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Publisher   string `json:"publisher"`
	Latest      int64  `json:"latest"`
}

type versionJSON struct {
	Version    int64  `json:"version"`
	Repository string `json:"repository"`
	Digest     string `json:"digest"`
	Changes    string `json:"changes"`
}

type publishedJSON struct {
	Workflow workflowJSON `json:"workflow"`
	Version  versionJSON  `json:"version"`
}

// The owner publishes the folder their job runs from: every file goes to
// the registry, notebooks without their outputs, and the catalogue keeps
// the version as a reference pinned by digest.
func TestPublishPushesTheJobsFolderAndRecordsTheVersion(t *testing.T) {
	t.Parallel()
	f, reg, cat, _ := published(t)
	w := f.Do("POST", "/api/jobs/sales/publish", `{"changes":"First cut"}`, f.Session(apitest.AliceID))
	if w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	pub := apitest.Decode[publishedJSON](t, w)
	got := struct {
		workflowJSON
		Version versionJSON
	}{pub.Workflow, pub.Version}
	if got.Name != "sales-report" || got.Description != "Sums the day's sales." || got.Publisher != apitest.AliceID || got.Latest != 1 {
		t.Fatalf("published %+v", pub)
	}
	pushed := reg.Pushed(got.Version.Repository, got.Version.Digest)
	if pushed == nil || got.Version.Changes != "First cut" {
		t.Fatalf("no bundle at %s@%s, or changes %q", got.Version.Repository, got.Version.Digest, got.Version.Changes)
	}
	for p, c := range folder {
		if p == "report.ipynb" {
			continue
		}
		if pushed[p] != c {
			t.Errorf("pushed %s = %q, want %q", p, pushed[p], c)
		}
	}
	nb := pushed["report.ipynb"]
	if strings.Contains(nb, "customer list") || strings.Contains(nb, `"execution_count":3`) || !strings.Contains(nb, "print(1)") {
		t.Errorf("pushed notebook %s, want its code without outputs", nb)
	}
	if vs := cat.Versions(got.ID); len(vs) != 1 || vs[0].Digest != got.Version.Digest {
		t.Errorf("catalogue versions %+v", vs)
	}
}

// The same files again are no new version.
func TestPublishingUnchangedFilesIsRefused(t *testing.T) {
	t.Parallel()
	f, _, _, _ := published(t)
	alice := f.Session(apitest.AliceID)
	if w := f.Do("POST", "/api/jobs/sales/publish", `{}`, alice); w.Code != http.StatusCreated {
		t.Fatalf("first publish: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/jobs/sales/publish", `{}`, alice); w.Code != http.StatusConflict {
		t.Fatalf("second publish: %d %s", w.Code, w.Body)
	}
}

// A file that holds credentials is never pushed: the whole publish is
// refused, saying which file.
func TestPublishRefusesAFolderWithACredentialFile(t *testing.T) {
	t.Parallel()
	f, reg, _, homes := published(t)
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/.env", []byte("TOKEN=s3cret"), "")
	w := f.Do("POST", "/api/jobs/sales/publish", `{}`, f.Session(apitest.AliceID))
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), ".env") {
		t.Fatalf("publish with .env: %d %s", w.Code, w.Body)
	}
	if reg.Count() != 0 {
		t.Fatal("a bundle was pushed")
	}
}

// Publishing is the owner's choice in the browser: no API token may, not
// even the owner's; nobody else reaches the job.
func TestOnlyTheOwnerInTheBrowserPublishes(t *testing.T) {
	t.Parallel()
	f, reg, _, _ := published(t)
	alice := f.Session(apitest.AliceID)
	tok := f.NewToken(alice, `{"name":"cli","scope":"read-write"}`)
	if w := f.Bearer("POST", "/api/jobs/sales/publish", `{}`, tok.Token, nil); w.Code != http.StatusForbidden {
		t.Errorf("owner's token: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/jobs/sales/publish", `{}`, f.Session(apitest.BobID)); w.Code != http.StatusNotFound {
		t.Errorf("bob: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/jobs/sales/publish?owner="+apitest.AliceID, `{}`, f.Session(apitest.BobID)); w.Code == http.StatusCreated {
		t.Errorf("bob naming alice: %d %s", w.Code, w.Body)
	}
	if reg.Count() != 0 {
		t.Fatal("a bundle was pushed")
	}
}

// A folder the owner names publishes the same way, without a job.
func TestPublishAFolder(t *testing.T) {
	t.Parallel()
	f, reg, _, _ := published(t)
	w := f.Do("POST", "/api/workflows/publish", `{"folder":"flows/sales","changes":"First cut"}`, f.Session(apitest.AliceID))
	if w.Code != http.StatusCreated || reg.Count() != 1 || apitest.Decode[publishedJSON](t, w).Version.Changes != "First cut" {
		t.Fatalf("publish folder: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/workflows/publish", `{"folder":"../bob"}`, f.Session(apitest.AliceID)); w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
		t.Fatalf("publish a folder outside the home: %d %s", w.Code, w.Body)
	}
}

func TestPublishIsOffByDefault(t *testing.T) {
	t.Parallel()
	f := apitest.JobFixture(t, apitest.Options{})
	if w := f.Do("POST", "/api/workflows/publish", `{"folder":"flows/sales"}`, f.Session(apitest.AliceID)); w.Code != http.StatusNotFound {
		t.Fatalf("publish with sharing off: %d %s", w.Code, w.Body)
	}
}

// More files that usually hold credentials are refused, and a notebook
// goes out without outputs, attachments and widget state whatever the case
// of its extension.
func TestPublishLeavesOutMoreOfThePublishersData(t *testing.T) {
	t.Parallel()
	for _, name := range []string{".Renviron", "token.json", "token.pickle", ".s3cfg", ".boto", "rclone.conf", "secrets.toml", ".databrickscfg", "key.ppk", ".ssh/known_hosts"} {
		f, reg, _, homes := published(t)
		homes.Save(t.Context(), apitest.AliceID, "flows/sales/"+name, []byte("x"), "")
		if w := f.Do("POST", "/api/jobs/sales/publish", `{}`, f.Session(apitest.AliceID)); w.Code != http.StatusUnprocessableEntity || reg.Count() != 0 {
			t.Errorf("publish with %s: %d %s", name, w.Code, w.Body)
		}
	}
	f, reg, _, homes := published(t)
	nb := `{"cells":[{"cell_type":"markdown","source":"x","attachments":{"a.png":{"image/png":"c2VjcmV0"}}},` +
		`{"cell_type":"code","source":"1","outputs":[{"text":"customer list"}],"execution_count":1}],"metadata":{"widgets":{"state":"secret"}}}`
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/Upper.IPYNB", []byte(nb), "")
	w := f.Do("POST", "/api/jobs/sales/publish", `{}`, f.Session(apitest.AliceID))
	if w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	v := apitest.Decode[publishedJSON](t, w).Version
	got := reg.Pushed(v.Repository, v.Digest)["Upper.IPYNB"]
	for _, leak := range []string{"customer list", "c2VjcmV0", "secret"} {
		if strings.Contains(got, leak) {
			t.Errorf("pushed notebook holds %q: %s", leak, got)
		}
	}
}
