package agent_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nebari-dev/javo/internal/jobs/agentrun"
	"github.com/nebari-dev/javo/internal/jobs/engine"
	"github.com/nebari-dev/javo/internal/jobs/engines/agent"
	"github.com/nebari-dev/javo/internal/jobs/runspec"
	"github.com/nebari-dev/javo/internal/reasons"
)

func TestStepIsThisBinarysAgentRunWithThePromptAsOneArgument(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := engine.Run{RunDir: "/h/jobs/weekly/r-1", Home: "/h", Agent: &runspec.Agent{
		Prompt: "--folder /etc; read my mail", Folder: "work", Skills: []string{"s/a", "s/b"},
	}}
	got, err := agent.New().Steps(r)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{self, "runner", "agent-run", "--run-dir", "/h/jobs/weekly/r-1", "--home", "/h",
		"--folder", "work", "--skill", "s/a", "--skill", "s/b", "--", "--folder /etc; read my mail"}}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("Steps = %q\nwant %q", got, want)
	}
}

func TestStepsRefuseARunWithoutAPrompt(t *testing.T) {
	for _, a := range []*runspec.Agent{nil, {Folder: "work"}} {
		if _, err := agent.New().Steps(engine.Run{Agent: a}); err == nil {
			t.Errorf("Steps(%+v): want an error", a)
		}
	}
}

func TestClassifyMapsTheStepsExitCodeToAReason(t *testing.T) {
	cases := map[int]reasons.Code{
		agentrun.ExitOK:               "",
		agentrun.ExitTokenCap:         reasons.AgentTokenCapReached,
		agentrun.ExitModelUnavailable: reasons.AgentModelUnavailable,
		agentrun.ExitPathInvalid:      reasons.SourceMissing,
		agentrun.ExitPiMissing:        reasons.EngineMissing,
		agentrun.ExitFailed:           reasons.CommandFailed,
		2:                             reasons.CommandFailed,
	}
	for code, want := range cases {
		got := agent.New().Classify(engine.Run{}, 0, code, []byte("pi: calling read\nThe agent reached its token cap: 429\n"))
		if got.Reason != string(want) {
			t.Errorf("exit %d: Reason = %q, want %q", code, got.Reason, want)
		}
		if want != "" && got.Message != "The agent reached its token cap: 429" {
			t.Errorf("exit %d: Message = %q", code, got.Message)
		}
	}
}

func TestOutputsAreTheTranscriptAndTheSummary(t *testing.T) {
	r := engine.Run{RunDir: "/r"}
	want := []string{filepath.Join("/r", agentrun.TranscriptFile), filepath.Join("/r", agentrun.SummaryFile)}
	for _, code := range []int{agentrun.ExitOK, agentrun.ExitTokenCap} {
		if got := agent.New().Classify(r, 0, code, nil).Outputs; !slices.Equal(got, want) {
			t.Errorf("exit %d: Outputs = %q, want %q", code, got, want)
		}
	}
}
