// Package sqlitetopostgres tests scripts/install/sqlite-to-postgres.sh
// against a fake kubectl. The move on a real cluster is
// scripts/test/cnpg-move.sh.
package sqlitetopostgres

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A kubectl of an install on SQLite. It notes each call in $FAKE/calls, and
// refuses the connection for the first $REFUSED times it is asked how the
// job is and the first $NO_LOG times for its log. After that the job's state
// is $STATE (succeeded/failed).
const kubectl = `#!/bin/sh
shift 2 # -n <namespace>
echo "$*" >> "$FAKE/calls"
refuse() {
  n=$(grep -c "^$1" "$FAKE/calls")
  [ "$n" -gt "$2" ] && return
  echo "refused, time $n: connection refused" >&2
  exit 1
}
case "$*" in
  "get job "*) refuse "get job" "$REFUSED"; printf %s "$STATE" ;;
  "logs "*) refuse logs "$NO_LOG"; echo "the job's log" ;;
  "get deploy javo "*args*) echo --database-path=/var/lib/javo/javo.db ;;
  "create "*) cat > /dev/null ;;
esac
`

// restore runs a restore, the shortest command that stops Tapas, runs a job
// and starts it again. It returns the output and the calls of kubectl.
func restore(t *testing.T, env ...string) (out, calls string, ok bool) {
	t.Helper()
	dir := t.TempDir()
	fake := filepath.Join(dir, "kubectl")
	if err := os.WriteFile(fake, []byte(kubectl), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join("..", "..", "scripts", "install", "sqlite-to-postgres.sh"), "restore", "before.db")
	cmd.Env = append(os.Environ(), "KUBECTL="+fake, "FAKE="+dir, "CONTEXT=", "WAIT=1m", "REFUSED=0", "NO_LOG=0", "STATE=1/")
	cmd.Env = append(cmd.Env, env...)
	o, err := cmd.CombinedOutput()
	c, rerr := os.ReadFile(filepath.Join(dir, "calls"))
	if rerr != nil {
		t.Fatalf("%v\n%s", rerr, o)
	}
	return string(o), string(c), err == nil
}

func asked(calls string) int { return strings.Count(calls, "get job ") }

func TestAJobIsAskedAboutAgainWhenTheClusterDoesNotAnswer(t *testing.T) {
	t.Parallel()
	out, calls, ok := restore(t, "REFUSED=3")
	if !ok || asked(calls) != 4 || !strings.Contains(out, "the job's log") {
		t.Fatalf("ok = %v, asked %d times, want 4:\n%s", ok, asked(calls), out)
	}
	if strings.Contains(out, "refused") {
		t.Errorf("shows errors it got over:\n%s", out)
	}
}

func TestTheLogOfAJobThatSucceededIsAskedForAgain(t *testing.T) {
	t.Parallel()
	out, _, ok := restore(t, "NO_LOG=2")
	if !ok || strings.Count(out, "the job's log") != 1 {
		t.Fatalf("ok = %v, want the log once:\n%s", ok, out)
	}
}

func TestAClusterThatNeverAnswersEndsAtTheLimitWithItsLastError(t *testing.T) {
	t.Parallel()
	out, calls, ok := restore(t, "REFUSED=1000", "WAIT=0m")
	last := fmt.Sprintf("refused, time %d:", asked(calls))
	if ok || asked(calls) == 0 || strings.Count(out, "connection refused") != 1 || !strings.Contains(out, last) {
		t.Fatalf("ok = %v, want it to fail with %q:\n%s", ok, last, out)
	}
	// It tried to say why, then started Tapas again.
	if !strings.Contains(calls, "describe pod") || !strings.Contains(calls, "scale deploy/javo --replicas=1") {
		t.Errorf("calls:\n%s", calls)
	}
}

func TestAJobThatFailedStopsAtOnce(t *testing.T) {
	t.Parallel()
	out, calls, ok := restore(t, "STATE=/1")
	if ok || asked(calls) != 1 || !strings.Contains(out, "the job's log") {
		t.Fatalf("ok = %v, asked %d times, want a failure after 1:\n%s", ok, asked(calls), out)
	}
	if !strings.Contains(calls, "scale deploy/javo --replicas=1") {
		t.Errorf("Tapas was not started again:\n%s", calls)
	}
}
