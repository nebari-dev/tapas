package podcmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/cli/clitest"
	"github.com/nebari-dev/javo/internal/cli/exitcode"
	"github.com/nebari-dev/javo/internal/cli/wiring"
	"github.com/nebari-dev/javo/internal/jobs/agentrun"
	"github.com/nebari-dev/javo/internal/jobs/engine"
	"github.com/nebari-dev/javo/internal/jobs/engines/agent"
	"github.com/nebari-dev/javo/internal/jobs/runspec"
)

// The agent engine's step is this binary's "runner agent-run": its argv
// reaches the run with the prompt, folder and skills intact, and the run's
// exit code is the command's.
func TestTheAgentEnginesStepRunsAgentRun(t *testing.T) {
	home, fake, bin := t.TempDir(), t.TempDir(), t.TempDir()
	runDir := filepath.Join(home, "jobs", "weekly", "r-1")
	for _, d := range []string{runDir, filepath.Join(home, "work", "skills", "triage")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	scripts := map[string]string{
		"node": "#!/bin/sh\n",
		"pi":   "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$FAKE_DIR/pi.argv\"\necho '{\"type\":\"message_end\",\"message\":{\"role\":\"assistant\",\"content\":[],\"stopReason\":\"error\",\"errorMessage\":\"503 status code (no body)\"}}'\n",
	}
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DIR", fake)
	t.Setenv("JAVO_FILES_DIR", t.TempDir())
	t.Setenv(agentrun.EnvModel, "model-a")
	t.Setenv(agentrun.EnvModelURL, "http://127.0.0.1:7690/model")

	steps, err := agent.New().Steps(engine.Run{RunDir: runDir, Home: home, Agent: &runspec.Agent{
		Prompt: "--help me", Folder: "work", Skills: []string{"work/skills/triage"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	root := clitest.Root(NewRunner(wiring.Engines()))
	root.SetArgs(steps[0][1:])
	err = root.Execute()
	var ee exitcode.Error
	if !errors.As(err, &ee) || ee.Code != agentrun.ExitModelUnavailable {
		t.Fatalf("err = %v, want exit code %d", err, agentrun.ExitModelUnavailable)
	}
	b, err := os.ReadFile(filepath.Join(fake, "pi.argv"))
	if err != nil {
		t.Fatal(err)
	}
	argv := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if last := argv[len(argv)-1]; last != "--help me" {
		t.Errorf("prompt argument = %q", last)
	}
	if !strings.Contains(string(b), filepath.Join("work", "skills", "triage")) {
		t.Errorf("pi argv has no skill: %q", argv)
	}
	if _, err := os.Stat(filepath.Join(runDir, agentrun.TranscriptFile)); err != nil {
		t.Errorf("no transcript: %v", err)
	}
}
