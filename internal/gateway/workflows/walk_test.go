package workflows_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// bigFolder adds to alice's home the owner's case on PowerShift: the
// workflow folder samples/chat/pr-summary with its installed environment
// in .pixi (thousands of files, folders deep), a gitignored node_modules,
// and data/ left out by [tool.nebi.bundle] exclude.
func bigFolder(homes *apitest.MemHomes) {
	dir := apitest.AliceID + "/samples/chat/pr-summary/"
	homes.Mu.Lock()
	defer homes.Mu.Unlock()
	for p, c := range map[string]string{
		"SKILL.md":      "---\nname: pr-summary\ndescription: Sums up yesterday's pull requests.\n---\n",
		"workflow.yaml": "task: run\ntriggers:\n  - kind: schedule\n",
		"pixi.toml":     "[workspace]\nname = \"pr-summary\"\n\n[tasks]\nrun = \"python run.py\"\n\n[tool.nebi.bundle]\nexclude = [\"data/**\"]\n",
		"pixi.lock":     "version: 6\n",
		".gitignore":    "node_modules/\n",
		"run.py":        "print('pull requests opened yesterday')\n",
	} {
		homes.Files[dir+p] = c
	}
	for i := range 200 {
		for _, sub := range []string{".pixi/envs/default/lib/python3.13/site-packages/pkg%d/mod.py", "node_modules/pkg%d/index.js", "data/part-%d/rows.csv"} {
			homes.Files[dir+fmt.Sprintf(sub, i)] = "x\n"
		}
	}
	homes.Files[dir+".pixi/envs/default/bin/python"] = "binary"
}

// The walks publish and its preview make list no folder the bundle leaves
// out: .git and .pixi, what .gitignore ignores and what [tool.nebi.bundle]
// excludes are pruned before they are entered, and shown as left out.
func TestPublishNeverListsWhatTheBundleLeavesOut(t *testing.T) {
	t.Parallel()
	f, _, homes := commandJob(t, "python samples/chat/pr-summary/run.py")
	bigFolder(homes)
	homes.Mu.Lock()
	homes.Listed = nil
	homes.Mu.Unlock()
	alice := f.Session(apitest.AliceID)
	w := f.Do("GET", "/api/jobs/morning-pr-summary/publish-preview", "", alice)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[previewJSON](t, w)
	if w := f.Do("POST", "/api/jobs/morning-pr-summary/publish", fmt.Sprintf(`{"plan":%q}`, p.Plan), alice); w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	homes.Mu.Lock()
	listed := append([]string(nil), homes.Listed...)
	homes.Mu.Unlock()
	for _, l := range listed {
		for _, pruned := range []string{"/.pixi", "/node_modules", "/data"} {
			if strings.Contains(l, "pr-summary"+pruned) {
				t.Errorf("listed %s", l)
			}
		}
	}
	if len(listed) > 40 {
		t.Errorf("%d listings for a folder of 6 files", len(listed))
	}
	left := strings.Join(p.Left, " ")
	for _, want := range []string{".pixi/", "node_modules/", "data/"} {
		if !strings.Contains(left, want) {
			t.Errorf("left %v, want %s", p.Left, want)
		}
	}
	// SKILL.md, workflow.yaml, pixi.toml, pixi.lock, .gitignore, run.py and the README: nothing else.
	if len(p.Files) != 7 {
		t.Errorf("files %v", p.Files)
	}
}

// A folder whose listing does not answer stops the preview with a clear
// message within the read time, instead of hanging.
func TestAPreviewThatCannotReadTheFolderInTimeSaysSo(t *testing.T) {
	t.Parallel()
	f, _, homes := commandJob(t, "python samples/chat/pr-summary/run.py", func(o *apitest.Options) {
		o.Workflows.ReadTimeout = 200 * time.Millisecond
	})
	homes.BeforeList = func(ctx context.Context, dir string) error {
		if dir == "samples/chat/pr-summary" {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	start := time.Now()
	w := f.Do("GET", "/api/jobs/morning-pr-summary/publish-preview", "", f.Session(apitest.AliceID))
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "took longer than") {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("answered after %s", time.Since(start))
	}
}
