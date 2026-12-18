package workflows_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

type previewJSON struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Tag         string `json:"tag"`
	Plan        string `json:"plan"`
	Files       []struct {
		Path   string `json:"path"`
		Digest string `json:"digest"`
	} `json:"files"`
	Left []string `json:"left"`
}

// Before publishing, the owner sees every file that would go out, with
// its digest, and the paths left out: .gitignore'd files and .git.
func TestPreviewListsWhatGoesOutAndWhatIsLeft(t *testing.T) {
	t.Parallel()
	f, reg, _, homes := published(t)
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/.gitignore", []byte("scratch.csv\n"), "")
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/scratch.csv", []byte("private"), "")
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/.git/HEAD", []byte("ref: main"), "")
	alice := f.Session(apitest.AliceID)
	for _, req := range []struct{ method, path, body string }{
		{"GET", "/api/jobs/sales/publish-preview", ""},
		{"POST", "/api/workflows/publish-preview", `{"folder":"flows/sales"}`},
	} {
		w := f.Do(req.method, req.path, req.body, alice)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", req.method, req.path, w.Code, w.Body)
		}
		p := apitest.Decode[previewJSON](t, w)
		var paths []string
		for _, file := range p.Files {
			paths = append(paths, file.Path)
		}
		if p.Name != "sales-report" || p.Tag == "" || p.Plan == "" || !slices.Contains(paths, "report.py") || slices.Contains(paths, "scratch.csv") {
			t.Fatalf("preview %+v", p)
		}
		if !slices.Contains(p.Left, "scratch.csv") || !slices.Contains(p.Left, ".git/") {
			t.Errorf("left %v", p.Left)
		}
	}
	if reg.Count() != 0 {
		t.Fatal("a preview pushed")
	}
}

// Publishing the plan a preview showed sends exactly those files; once the
// folder changed, the plan is refused and nothing goes out.
func TestPublishingAPlanRefusesAChangedFolder(t *testing.T) {
	t.Parallel()
	f, reg, _, homes := published(t)
	alice := f.Session(apitest.AliceID)
	p := apitest.Decode[previewJSON](t, f.Do("GET", "/api/jobs/sales/publish-preview", "", alice))
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/report.py", []byte("print('changed')\n"), "")
	if w := f.Do("POST", "/api/jobs/sales/publish", `{"plan":"`+p.Plan+`"}`, alice); w.Code != http.StatusConflict {
		t.Fatalf("publish a stale plan: %d %s", w.Code, w.Body)
	}
	if reg.Count() != 0 {
		t.Fatal("a stale plan pushed")
	}
	p = apitest.Decode[previewJSON](t, f.Do("GET", "/api/jobs/sales/publish-preview", "", alice))
	w := f.Do("POST", "/api/jobs/sales/publish", `{"plan":"`+p.Plan+`"}`, alice)
	if w.Code != http.StatusCreated || apitest.Decode[publishedJSON](t, w).Version.Digest == "" {
		t.Fatalf("publish the plan: %d %s", w.Code, w.Body)
	}
}
