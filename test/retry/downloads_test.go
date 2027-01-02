package retry

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	// downloads matches a command that fetches from another machine: a
	// registry, a release, Go's module proxy.
	downloads = regexp.MustCompile(`\bcurl\b.*https://|\b(docker|crictl) pull\b|\bgo (install|run) \S+@|\bcorepack enable\b|\bpixi install\b|\bsetup-envtest\b.* use |\bSETUP_ENVTEST\) use `)
	// retried matches the two ways to try it again: retry.sh, or curl's own
	// where the repository's files are not there yet.
	retried = regexp.MustCompile(`retry\.sh|--retry `)
)

// One bad answer from a registry or a release page must not fail a whole
// run: whatever CI downloads, it tries again.
func TestEveryDownloadInCIIsTriedAgain(t *testing.T) {
	root := filepath.Join("..", "..")
	var files []string
	for _, glob := range []string{".github/workflows/*.y*ml", "scripts/build/*.sh", "scripts/release/*.sh", "scripts/test/cnpg-move.sh", "scripts/test/postgres-test.sh", "scripts/test/render-video.sh", "Makefile"} {
		found, err := filepath.Glob(filepath.Join(root, glob))
		if err != nil || len(found) == 0 {
			t.Fatalf("no files for %s: %v", glob, err)
		}
		files = append(files, found...)
	}
	seen := 0
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		// A command that goes on over several lines is one.
		for _, line := range strings.Split(strings.ReplaceAll(string(src), "\\\n", " "), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "#") || !downloads.MatchString(line) {
				continue
			}
			seen++
			if !retried.MatchString(line) {
				t.Errorf("%s: not tried again when it fails: %s", strings.TrimPrefix(f, root+"/"), line)
			}
		}
	}
	if seen < 10 {
		t.Errorf("only %d downloads found; does the check still know them?", seen)
	}
}

// A docker whose registry answers 502 to the first pulls, and which cannot
// run an image it does not have.
const registry502 = `#!/bin/sh
case "$1" in
  pull)
    echo >> "$FAKE/pulls"
    if [ "$(wc -l < "$FAKE/pulls")" -le "$FAILURES" ]; then
      echo "received unexpected HTTP status: 502 Bad Gateway" >&2
      exit 1
    fi
    touch "$FAKE/here" ;;
  run)
    [ -f "$FAKE/here" ] || { echo "502 Bad Gateway" >&2; exit 125; } ;;
  port) echo 127.0.0.1:5432 ;;
esac
`

func TestThePostgresTestsOutliveARegistryThatIsBrieflyDown(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(registry502), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join("..", "..", "scripts", "test", "postgres-test.sh"), "echo", "the tests ran")
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "FAKE="+dir, "FAILURES=2", "RETRY_DELAY=0")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "the tests ran") {
		t.Fatalf("err = %v\n%s", err, out)
	}
}
