package retry

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// copyStep is the script of branch-image.yml's copy to Quay, which tries
// again in the workflow itself: no file of the branch may run there.
func copyStep(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "branch-image.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]struct {
			Steps []struct{ Name, Run string }
		}
	}
	if err := yaml.Unmarshal(src, &w); err != nil {
		t.Fatal(err)
	}
	for _, s := range w.Jobs["quay"].Steps {
		if s.Run != "" {
			return s.Run
		}
	}
	t.Fatal("the job quay runs no script")
	return ""
}

// runCopy runs the step as GitHub does (bash -e), with a docker that fails
// its first calls and a sleep that only notes how long it was asked for.
func runCopy(t *testing.T, failures int) (out, summary, sleeps string, calls int, err error) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"docker": flaky, "sleep": "#!/bin/sh\necho \"$1\" >> \"$FAKE/sleeps\"\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "-e", "-c", copyStep(t))
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "FAKE="+dir, "FAILURES="+strconv.Itoa(failures),
		"IMAGE=ghcr.io/o/r", "QUAY_IMAGE=quay.io/o/r", "DIGEST=sha256:feed", "COMMIT_TAG=b-1", "BRANCH_TAG=b",
		"GITHUB_STEP_SUMMARY="+filepath.Join(dir, "summary"))
	b, err := cmd.CombinedOutput()
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(dir, name)); return string(b) }
	return string(b), read("summary"), strings.Join(strings.Fields(read("sleeps")), " "), strings.Count(read("calls"), "\n"), err
}

func TestTheCopyToQuayIsTriedAgain(t *testing.T) {
	out, summary, sleeps, calls, err := runCopy(t, 2)
	if err != nil || calls != 3 || sleeps != "2 4" {
		t.Fatalf("err = %v, %d calls, waits %q; want none, 3 and \"2 4\"\n%s", err, calls, sleeps, out)
	}
	if !strings.Contains(out, "copied buildx imagetools create --tag quay.io/o/r:b-1 --tag quay.io/o/r:b ghcr.io/o/r@sha256:feed") {
		t.Errorf("the copy's arguments are wrong:\n%s", out)
	}
	if !strings.Contains(summary, "quay.io/o/r@sha256:feed") {
		t.Errorf("summary = %q", summary)
	}
}

func TestACopyToQuayThatKeepsFailingFailsTheJob(t *testing.T) {
	out, summary, sleeps, calls, err := runCopy(t, 99)
	if err == nil || calls != 5 || sleeps != "2 4 8 16" {
		t.Fatalf("err = %v, %d calls, waits %q; want a failure, 5 and \"2 4 8 16\"\n%s", err, calls, sleeps, out)
	}
	if !strings.Contains(out, "::error::the copy to Quay failed 5 times") || summary != "" {
		t.Errorf("out:\n%s\nsummary = %q", out, summary)
	}
}
