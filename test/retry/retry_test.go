// Package retry tests scripts/build/retry.sh, which runs a registry command
// again when the registry has not yet caught up with what was just pushed.
package retry

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// flaky counts its calls in $FAKE/calls and fails the first $FAILURES of
// them as a registry does when a layer it was just sent is not found yet.
const flaky = `#!/bin/sh
echo "$*" >> "$FAKE/calls"
if [ "$(wc -l < "$FAKE/calls")" -le "$FAILURES" ]; then
  echo "blob sha256:feed: not found" >&2
  exit 1
fi
echo "copied $*"
`

func run(t *testing.T, failures int) (stdout, stderr string, calls int, err error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "flaky"), []byte(flaky), 0o755); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "build", "retry.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var out, errb strings.Builder
	cmd := exec.Command(script, "copy the image", filepath.Join(dir, "flaky"), "a b", "c")
	cmd.Env = append(os.Environ(), "FAKE="+dir, "FAILURES="+strconv.Itoa(failures), "RETRY_DELAY=0")
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	b, _ := os.ReadFile(filepath.Join(dir, "calls"))
	return out.String(), errb.String(), strings.Count(string(b), "\n"), err
}

func TestARegistryThatCatchesUpPasses(t *testing.T) {
	stdout, stderr, calls, err := run(t, 2)
	if err != nil {
		t.Fatalf("err = %v\n%s", err, stderr)
	}
	if calls != 3 {
		t.Errorf("%d calls, want 3", calls)
	}
	if stdout != "copied a b c\n" {
		t.Errorf("stdout = %q", stdout)
	}
	if !strings.Contains(stderr, "not found") || !strings.Contains(stderr, "copy the image: attempt 2 of 5 failed") {
		t.Errorf("the failures are not shown:\n%s", stderr)
	}
}

func TestACommandThatKeepsFailingFailsAfterFiveAttempts(t *testing.T) {
	stdout, stderr, calls, err := run(t, 99)
	if err == nil {
		t.Fatalf("it passed:\n%s", stderr)
	}
	if calls != 5 {
		t.Errorf("%d calls, want 5", calls)
	}
	if stdout != "" {
		t.Errorf("stdout = %q", stdout)
	}
	if !strings.Contains(stderr, "::error::copy the image failed 5 times") {
		t.Errorf("no final error:\n%s", stderr)
	}
	if strings.Contains(stderr, "attempt 5 of 5 failed, trying again") {
		t.Errorf("it said it would try a sixth time:\n%s", stderr)
	}
}
