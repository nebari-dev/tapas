// Package workflow runs an installed workflow: a folder of the home with a
// pixi.toml, pixi.lock and workflow.yaml (#319). A run starts the folder's
// pixi task, named in the job's command, with pixi run --frozen in the
// folder itself: the environment step installed the lockfile there before
// the run, so the run solves nothing and fetches no package.
package workflow

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/nebari-dev/javo/internal/jobs/engine"
	"github.com/nebari-dev/javo/internal/jobs/engines/command"
)

// ID is the engine's id.
const ID = "workflow"

// Engine runs a workflow folder's pixi task.
type Engine struct{ cmd command.Engine }

func New() Engine { return Engine{command.New()} }

func (Engine) ID() string           { return ID }
func (Engine) DisplayName() string  { return "Workflow (pixi task)" }
func (Engine) Extensions() []string { return nil }

// Binaries: pixi, which the environment step puts on the run's PATH.
func (Engine) Binaries() []string { return []string{"pixi"} }

// RunsFolder: the source is the workflow folder, run in place.
func (Engine) RunsFolder() bool { return true }

// Steps is pixi run --frozen of the one task in the job's command, with
// the folder's pixi.toml. The task name is never parsed by a shell.
func (Engine) Steps(r engine.Run) ([][]string, error) {
	if len(r.Command) != 1 || r.Command[0] == "" {
		return nil, errors.New("a workflow runs exactly one pixi task")
	}
	return [][]string{{"pixi", "run", "--frozen", "--manifest-path", filepath.Join(r.Source, "pixi.toml"), r.Command[0]}}, nil
}

// Env is the command engine's (JAVO_PARAMS_FILE, JAVO_PARAM_<NAME>) plus
// JAVO_OUTPUT_DIR, the run folder, where the task writes what it makes.
func (e Engine) Env(r engine.Run) []string {
	return append(e.cmd.Env(r), "JAVO_OUTPUT_DIR="+r.RunDir)
}

// runnerFiles are what the runner itself writes into the run folder.
var runnerFiles = []string{"run.log", "params.yaml", "result.json"}

// Classify is the command engine's, with the files the task wrote into the
// run folder as the run's outputs.
func (e Engine) Classify(r engine.Run, step, exitCode int, logTail []byte) engine.Result {
	res := e.cmd.Classify(r, step, exitCode, logTail)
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
