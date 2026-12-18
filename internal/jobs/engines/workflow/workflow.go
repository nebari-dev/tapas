// Package workflow is the engine of a workflow folder (model.WorkflowManifest):
// a script workflow runs its run argv in the folder, an agent workflow runs
// the template's coding agent once, headless, on its prompt with SKILL.md as
// its instructions. Either runs in the folder's own pixi environment.
package workflow

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/nebari-dev/javo/internal/jobs/engine"
	"github.com/nebari-dev/javo/internal/jobs/engines/command"
	"github.com/nebari-dev/javo/internal/model"
)

// ID is the engine's id.
const ID = "workflow"

// FolderName is the folder of the run folder the workflow is copied into.
const FolderName = "workflow"

// Engine runs a workflow folder.
type Engine struct{ command.Engine }

func New() Engine { return Engine{command.New()} }

func (Engine) ID() string           { return ID }
func (Engine) DisplayName() string  { return "Workflow folder" }
func (Engine) Extensions() []string { return nil }
func (Engine) Binaries() []string   { return nil }

// RunsInHome is false: a workflow runs in its folder's copy.
func (Engine) RunsInHome() bool { return false }

// RunsFolder is true: the source is a folder.
func (Engine) RunsFolder() bool { return true }

// headless is how each template agent runs once on a prompt and exits.
var headless = map[string]func(prompt string) []string{
	"pi":          func(p string) []string { return []string{"pi", "-p", p} },
	"claude-code": func(p string) []string { return []string{"claude", "-p", p} },
}

// Steps reads the folder's workflow.yaml: one step, its run argv or the
// agent on its prompt.
func (Engine) Steps(r engine.Run) ([][]string, error) {
	b, err := os.ReadFile(filepath.Join(r.Source, model.WorkflowManifestFile))
	if err != nil {
		return nil, fmt.Errorf("the workflow folder has no readable %s: %w", model.WorkflowManifestFile, err)
	}
	m, err := model.ParseWorkflowManifest(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", model.WorkflowManifestFile, err)
	}
	if m.Kind == model.WorkflowScript {
		return [][]string{slices.Clone(m.Run)}, nil
	}
	run, ok := headless[r.Agent]
	if !ok {
		if r.Agent == "" {
			return nil, fmt.Errorf("an agent workflow runs on a template with a coding agent; this template has none")
		}
		return nil, fmt.Errorf("the template's agent %q cannot run a workflow without a terminal", r.Agent)
	}
	prompt := m.Prompt + "\n\nYour instructions are in SKILL.md in the current folder. " +
		"The run's inputs are in the JAVO_PARAM_<NAME> variables and the file JAVO_PARAMS_FILE names; " +
		"write any file the run produces into the folder JAVO_OUTPUT_DIR names."
	return [][]string{run(prompt)}, nil
}

// Env is the command engine's (JAVO_PARAMS_FILE, JAVO_PARAM_<NAME>) plus
// JAVO_OUTPUT_DIR, the run folder.
func (e Engine) Env(r engine.Run) []string {
	return append(e.Engine.Env(r), "JAVO_OUTPUT_DIR="+r.RunDir)
}

// runnerFiles are what the runner writes into the run folder itself.
var runnerFiles = []string{"run.log", "params.yaml", "result.json"}

// Classify is the command engine's, with the files the run wrote directly
// into the run folder as its outputs.
func (e Engine) Classify(r engine.Run, step, exitCode int, logTail []byte) engine.Result {
	res := e.Engine.Classify(r, step, exitCode, logTail)
	entries, err := os.ReadDir(r.RunDir)
	if err != nil {
		return res
	}
	for _, d := range entries {
		if d.Type().IsRegular() && !slices.Contains(runnerFiles, d.Name()) {
			res.Outputs = append(res.Outputs, filepath.Join(r.RunDir, d.Name()))
		}
	}
	return res
}
