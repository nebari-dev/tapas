package workflows_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// A notebook, marimo or Quarto job publishes its file's folder, and Tapas
// writes the workflow files it lacks as for a command job: the task runs
// the file as the job's engine does, writing what it makes to the run's
// output folder.
func TestPublishingAFileJob(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ engine, source, extra, task string }{
		{"papermill", "flows/report/report.ipynb", `,"kernel":"python3"`,
			`papermill report.ipynb "$JAVO_OUTPUT_DIR/output.ipynb" -k python3 -f "$JAVO_PARAMS_FILE" --log-output && jupyter nbconvert --to html "$JAVO_OUTPUT_DIR/output.ipynb"`},
		{"marimo", "flows/report/report.py", "", `marimo export html report.py -o "$JAVO_OUTPUT_DIR/output.html"`},
		{"quarto", "flows/report/report.qmd", "", `quarto render report.qmd --execute --output-dir "$JAVO_OUTPUT_DIR" --execute-params "$JAVO_PARAMS_FILE"`},
	} {
		t.Run(tt.engine, func(t *testing.T) {
			t.Parallel()
			body := fmt.Sprintf(`{"displayName":"Weekly report","template":"jobs","engine":%q,"source":%q%s}`, tt.engine, tt.source, tt.extra)
			f, reg, _ := jobsFixture(t, body)
			alice := f.Session(apitest.AliceID)
			w := f.Do("GET", "/api/jobs/weekly-report/publish-preview", "", alice)
			p := apitest.Decode[commandPreviewJSON](t, w)
			gen, manifest, _ := p.file("pixi.toml")
			if w.Code != http.StatusOK || p.Folder != "flows/report" || !gen || !strings.Contains(manifest, fmt.Sprintf("run = %q\n", tt.task)) {
				t.Fatalf("%d %s folder %q:\n%s", w.Code, w.Body, p.Folder, manifest)
			}
			if gen, spec, _ := p.file("workflow.yaml"); !gen || !strings.Contains(spec, "task: run") {
				t.Fatalf("workflow.yaml generated %v:\n%s", gen, spec)
			}
			if w := f.Do("POST", "/api/jobs/weekly-report/publish", fmt.Sprintf(`{"plan":%q}`, p.Plan), alice); w.Code != http.StatusCreated || reg.Count() != 1 {
				t.Fatalf("publish: %d %s", w.Code, w.Body)
			}
		})
	}
}
