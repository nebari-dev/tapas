package workflow_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nebari-dev/javo/internal/jobs/engine"
	"github.com/nebari-dev/javo/internal/jobs/engines/workflow"
	"github.com/nebari-dev/javo/internal/reasons"
)

// A run starts the folder's pixi task with the lockfile as it is (never
// solving, so never asking a channel), in the folder itself.
func TestARunStartsThePixiTaskInTheFolder(t *testing.T) {
	r := engine.Run{Source: "/home/alice/Workflows/sales-report/v2", Command: []string{"report"}, Params: map[string]string{"region": "eu; rm -rf ~"}}
	e := workflow.New()
	got, err := e.Steps(r)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"pixi", "run", "--frozen", "--manifest-path", "/home/alice/Workflows/sales-report/v2/pixi.toml", "report"}}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("Steps = %q, want %q", got, want)
	}
	if dir := engine.WorkDir(e, r); dir != r.Source {
		t.Errorf("WorkDir = %q, want the folder %q", dir, r.Source)
	}
	if !engine.RunsFolder(e) {
		t.Error("the engine's source is a folder")
	}
}

func TestStepsNeedOneTask(t *testing.T) {
	for _, cmd := range [][]string{nil, {"a", "b"}, {""}} {
		if _, err := workflow.New().Steps(engine.Run{Source: "/h/f", Command: cmd}); err == nil {
			t.Errorf("Steps with command %q: want an error", cmd)
		}
	}
}

// Inputs reach the task as JAVO_PARAM_<NAME>, never in argv, and the task
// learns where to write what the run makes.
func TestEnvCarriesInputsAndTheRunFolder(t *testing.T) {
	r := engine.Run{RunDir: "/h/jobs/x/x-1", ParamsFile: "/h/jobs/x/x-1/params.yaml", Params: map[string]string{"region": "eu"}}
	got := workflow.New().Env(r)
	for _, want := range []string{"JAVO_PARAM_REGION=eu", "JAVO_PARAMS_FILE=/h/jobs/x/x-1/params.yaml", "JAVO_OUTPUT_DIR=/h/jobs/x/x-1"} {
		if !slices.Contains(got, want) {
			t.Errorf("Env = %q, lacks %q", got, want)
		}
	}
}

// What the task writes into the run folder is the run's output; the
// runner's own files are not.
func TestOutputsAreWhatTheTaskWroteIntoTheRunFolder(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"run.log", "params.yaml", "report.pdf"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := workflow.New().Classify(engine.Run{RunDir: dir}, 0, 0, nil)
	if got.Reason != "" || !slices.Equal(got.Outputs, []string{filepath.Join(dir, "report.pdf")}) {
		t.Errorf("Classify = %+v", got)
	}
	if got := workflow.New().Classify(engine.Run{RunDir: dir}, 0, 3, []byte("boom\n")); got.Reason != string(reasons.CommandFailed) {
		t.Errorf("a failed task: %+v", got)
	}
}
