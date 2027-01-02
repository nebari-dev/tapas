package workflows

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// The CloudNativePG job is green whether or not its test ran: its summary
// says when it did not.
func TestTheCnpgJobSaysWhenItsTestWasNotRun(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "branch-image.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w workflow
	if err := yaml.Unmarshal(src, &w); err != nil {
		t.Fatal(err)
	}
	var j job
	if err := json.Unmarshal(w.Jobs["cnpg"], &j); err != nil {
		t.Fatal(err)
	}
	script := ""
	for _, s := range j.Steps {
		if s.Name == "Changed paths" {
			script = s.Run
		}
	}
	if script == "" {
		t.Fatal("the cnpg job has no step Changed paths")
	}
	for changed, runs := range map[string]bool{"ui/src/main.tsx": false, "internal/store/jobs.go": true} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\necho "+changed+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		output, summary := filepath.Join(dir, "output"), filepath.Join(dir, "summary")
		cmd := exec.Command("bash", "-e", "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "GITHUB_OUTPUT="+output, "GITHUB_STEP_SUMMARY="+summary,
			"GITHUB_REPOSITORY=o/r", "GITHUB_SHA=abc", "BASE=main")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", changed, err, out)
		}
		o, _ := os.ReadFile(output)
		s, _ := os.ReadFile(summary)
		if got := strings.Contains(string(o), "cnpg=true"); got != runs {
			t.Errorf("%s changed: runs = %v, want %v", changed, got, runs)
		}
		if got := strings.Contains(string(s), "not run: nothing it tests changed"); got == runs {
			t.Errorf("%s changed: summary %q", changed, s)
		}
	}
}
