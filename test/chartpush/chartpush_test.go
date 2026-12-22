// Package chartpush tests scripts/release/push-chart.sh, which pushes the
// chart for the release and branch image workflows. helm is a fake on the
// PATH that fails as many times as a test asks.
package chartpush

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// fakeHelm logs its arguments to $FAKE/calls. It fails the first $FAILURES
// calls as ghcr.io does when it cannot yet find the manifest it was just
// sent, then prints $OUTPUT on stderr, where helm push writes.
const fakeHelm = `#!/bin/sh
echo "$*" >> "$FAKE/calls"
if [ "$(wc -l < "$FAKE/calls")" -le "$FAILURES" ]; then
  echo 'Error: failed to perform "Tag" on destination: sha256:feed: not found' >&2
  exit 1
fi
printf '%s\n' "$OUTPUT" >&2
`

func TestPushChart(t *testing.T) {
	const pushed = "Pushed: registry.example/charts/javo:1.2.3\nDigest: " + digest
	for _, tc := range []struct {
		name     string
		failures int
		output   string
		calls    int
		stdout   string // "" means the script must fail
		stderr   string
	}{
		{"the first push works", 0, pushed, 1, digest + "\n", "Pushed: registry.example"},
		{"a push that fails is tried again", 2, pushed, 3, digest + "\n", `failed to perform "Tag"`},
		{"the last attempt counts", 4, pushed, 5, digest + "\n", "attempt 4 of 5 failed"},
		{"a push that keeps failing fails the job", 5, pushed, 5, "", "helm push failed 5 times"},
		{"a push that prints no digest is not repeated", 0, "Pushed: somewhere", 1, "", "helm push printed no digest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "helm"), []byte(fakeHelm), 0o755); err != nil {
				t.Fatal(err)
			}
			script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "release", "push-chart.sh"))
			if err != nil {
				t.Fatal(err)
			}
			var stdout, stderr strings.Builder
			cmd := exec.Command(script, "javo-1.2.3.tgz", "oci://registry.example/charts")
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "FAKE="+dir,
				"FAILURES="+strconv.Itoa(tc.failures), "OUTPUT="+tc.output, "PUSH_RETRY_DELAY=0")
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err = cmd.Run()
			if (err == nil) != (tc.stdout != "") {
				t.Errorf("err = %v, want failure %v\n%s", err, tc.stdout == "", stderr.String())
			}
			if stdout.String() != tc.stdout {
				t.Errorf("stdout = %q, want %q", stdout.String(), tc.stdout)
			}
			if !strings.Contains(stderr.String(), tc.stderr) {
				t.Errorf("stderr has no %q:\n%s", tc.stderr, stderr.String())
			}
			calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
			want := strings.Repeat("push javo-1.2.3.tgz oci://registry.example/charts\n", tc.calls)
			if string(calls) != want {
				t.Errorf("helm calls:\n%swant:\n%s", calls, want)
			}
		})
	}
}
