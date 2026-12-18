package workflow_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/jobs/engine"
	"github.com/nebari-dev/javo/internal/jobs/engines/workflow"
)

// folderRun is a run of a workflow folder whose workflow.yaml is manifest,
// copied into the run folder as the runner does.
func folderRun(t *testing.T, manifest string) engine.Run {
	t.Helper()
	runDir := t.TempDir()
	folder := filepath.Join(runDir, "workflow")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "workflow.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	return engine.Run{
		Source: folder, RunDir: runDir, Home: t.TempDir(), ParamsFile: filepath.Join(runDir, "params.yaml"),
		Params: map[string]string{"org": "example"},
	}
}

// A script workflow runs its run argv in the folder, with each input as a
// variable and the run folder named for its outputs.
func TestAScriptWorkflowRunsItsCommandInTheFolder(t *testing.T) {
	t.Parallel()
	r := folderRun(t, "kind: script\nrun: [python, scripts/digest.py, --weekly]\ntriggers: [manual]\n")
	e := workflow.New()
	steps, err := e.Steps(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || strings.Join(steps[0], " ") != "python scripts/digest.py --weekly" {
		t.Fatalf("steps = %q", steps)
	}
	if engine.WorkDir(e, r) != r.Source {
		t.Fatalf("work dir %s, want the folder %s", engine.WorkDir(e, r), r.Source)
	}
	env := e.Env(r)
	for _, want := range []string{"JAVO_PARAM_ORG=example", "JAVO_OUTPUT_DIR=" + r.RunDir, "JAVO_PARAMS_FILE=" + r.ParamsFile} {
		if !slices.Contains(env, want) {
			t.Fatalf("env %q has no %s", env, want)
		}
	}
}

// An agent workflow runs the template's coding agent once, without a
// terminal, on its prompt, pointed at SKILL.md.
func TestAnAgentWorkflowRunsTheTemplatesAgentHeadless(t *testing.T) {
	t.Parallel()
	r := folderRun(t, "kind: agent\nprompt: Write this week's digest.\ntriggers: [manual]\n")
	r.Agent = "pi"
	steps, err := workflow.New().Steps(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || len(steps[0]) != 3 || steps[0][0] != "pi" || steps[0][1] != "-p" ||
		!strings.Contains(steps[0][2], "Write this week's digest.") || !strings.Contains(steps[0][2], "SKILL.md") {
		t.Fatalf("steps = %q", steps)
	}
	r.Agent = ""
	if _, err := workflow.New().Steps(r); err == nil || !strings.Contains(err.Error(), "agent") {
		t.Fatalf("Steps on a template with no agent = %v, want it refused", err)
	}
}

// A folder whose workflow.yaml is missing or invalid fails the run saying
// so.
func TestABrokenManifestFailsTheRun(t *testing.T) {
	t.Parallel()
	r := folderRun(t, "kind: dag\n")
	if _, err := workflow.New().Steps(r); err == nil || !strings.Contains(err.Error(), "workflow.yaml") {
		t.Fatalf("Steps = %v, want an error naming workflow.yaml", err)
	}
}

// The files a run writes into its run folder are its outputs; the
// runner's own files and the folder copy are not.
func TestOutputsAreTheFilesTheRunWrote(t *testing.T) {
	t.Parallel()
	r := folderRun(t, "kind: script\nrun: [python, a.py]\ntriggers: [manual]\n")
	for _, f := range []string{"digest.html", "run.log", "params.yaml"} {
		if err := os.WriteFile(filepath.Join(r.RunDir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res := workflow.New().Classify(r, 0, 0, nil)
	if res.Reason != "" || len(res.Outputs) != 1 || res.Outputs[0] != filepath.Join(r.RunDir, "digest.html") {
		t.Fatalf("Classify = %+v", res)
	}
	if res := workflow.New().Classify(r, 0, 2, []byte("boom\n")); res.Reason == "" || !strings.Contains(res.Message, "boom") {
		t.Fatalf("Classify of exit 2 = %+v", res)
	}
}
