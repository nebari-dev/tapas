// Package agent runs a job's headless coding agent: one pi run with the
// job's prompt, in its folder, on the platform model. The step is this
// binary's "runner agent-run" (internal/jobs/agentrun), which keeps pi's
// events and final answer in the run folder.
package agent

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/nebari-dev/javo/internal/jobs/agentrun"
	"github.com/nebari-dev/javo/internal/jobs/engine"
	"github.com/nebari-dev/javo/internal/reasons"
)

// ID is the engine's id, a job's spec.engine.
const ID = "agent"

type Engine struct{}

func New() Engine { return Engine{} }

func (Engine) ID() string           { return ID }
func (Engine) DisplayName() string  { return "Coding agent (pi)" }
func (Engine) Extensions() []string { return nil }
func (Engine) Binaries() []string   { return []string{"node", "pi"} }

// Steps is one step: this binary's agent-run, never a shell, with the
// prompt as the one argument after --.
func (Engine) Steps(r engine.Run) ([][]string, error) {
	a := r.Agent
	if a == nil || a.Prompt == "" {
		return nil, errors.New("the job has no prompt for its agent")
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	argv := []string{self, "runner", "agent-run", "--run-dir", r.RunDir, "--home", r.Home}
	if a.Folder != "" {
		argv = append(argv, "--folder", a.Folder)
	}
	for _, s := range a.Skills {
		argv = append(argv, "--skill", s)
	}
	return [][]string{append(argv, "--", a.Prompt)}, nil
}

func (Engine) Env(engine.Run) []string { return nil }

// Classify maps agent-run's exit code to a reason; its last log line says
// why. The transcript and the summary are outputs whenever they exist.
func (Engine) Classify(r engine.Run, _ int, exitCode int, logTail []byte) engine.Result {
	res := engine.Result{Outputs: []string{
		filepath.Join(r.RunDir, agentrun.TranscriptFile), filepath.Join(r.RunDir, agentrun.SummaryFile),
	}}
	var reason reasons.Code
	switch exitCode {
	case agentrun.ExitOK:
		return res
	case agentrun.ExitTokenCap:
		reason = reasons.AgentTokenCapReached
	case agentrun.ExitModelUnavailable:
		reason = reasons.AgentModelUnavailable
	case agentrun.ExitPathInvalid:
		reason = reasons.SourceMissing
	case agentrun.ExitPiMissing:
		reason = reasons.EngineMissing
	default:
		reason = reasons.CommandFailed
	}
	res.Reason, res.Message = string(reason), engine.LastLine(logTail)
	return res
}
