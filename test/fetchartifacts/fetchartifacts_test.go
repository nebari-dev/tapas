// Package fetchartifacts tests scripts/release/fetch-artifacts.sh, with
// which a job of the release workflow waits for the artifacts other jobs of
// the same run upload (the compiled binaries, the build caches of the
// compile runners) while it does its own work, then downloads them. GitHub's
// API is a fake gh on the PATH: its n-th listing of the run's artifacts is
// <dir>/answer.<n>.json, or the last one there is, and artifact <id>'s zip
// is <dir>/<id>.zip.
package fetchartifacts

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const fakeGH = `#!/bin/sh
[ "$1" = api ] || { echo "unexpected gh $*" >&2; exit 2; }
case "$2" in
  */actions/artifacts/*/zip)
    id=${2%/zip}; id=${id##*/}
    # A listed artifact's zip can be Not Found for a moment.
    if [ -f "$FAKE/$id.notyet" ] && [ "$(cat "$FAKE/$id.notyet")" -gt 0 ]; then
      echo $(($(cat "$FAKE/$id.notyet") - 1)) > "$FAKE/$id.notyet"
      echo "gh: Not Found (HTTP 404)" >&2
      exit 1
    fi
    cat "$FAKE/$id.zip"
    exit
    ;;
esac
echo "$2" >> "$FAKE/calls"
n=$(wc -l < "$FAKE/calls" | tr -d ' ')
while [ "$n" -gt 1 ] && [ ! -f "$FAKE/answer.$n.json" ]; do n=$((n - 1)); done
cat "$FAKE/answer.$n.json"
`

// artifact is one artifact of the run: its name and the files in its zip.
type artifact struct {
	name  string
	files map[string]string
}

type fake struct {
	dir string
	ids map[string]int
}

func newFake(t *testing.T, all ...artifact) *fake {
	t.Helper()
	f := &fake{dir: t.TempDir(), ids: map[string]int{}}
	if err := os.MkdirAll(filepath.Join(f.dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "bin", "gh"), []byte(fakeGH), 0o755); err != nil {
		t.Fatal(err)
	}
	for i, a := range all {
		id := i + 1
		f.ids[a.name] = id
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for name, content := range a.files {
			w, err := zw.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte(content)); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.dir, fmt.Sprintf("%d.zip", id)), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// listing is the API's list of the named artifacts, with each zip's digest.
func (f *fake) listing(t *testing.T, names ...string) string {
	t.Helper()
	var items []string
	for _, n := range names {
		id := f.ids[n]
		zipped, err := os.ReadFile(filepath.Join(f.dir, fmt.Sprintf("%d.zip", id)))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(zipped)
		items = append(items, fmt.Sprintf(`{"id":%d,"name":%q,"expired":false,"digest":"sha256:%s"}`, id, n, hex.EncodeToString(sum[:])))
	}
	return fmt.Sprintf(`{"total_count":%d,"artifacts":[%s]}`, len(names), strings.Join(items, ","))
}

// run runs the script with the fake gh listing answers in turn; it returns
// the output, the listing paths asked for, and the error.
func (f *fake) run(t *testing.T, answers []string, args ...string) (string, []string, error) {
	t.Helper()
	_ = os.Remove(filepath.Join(f.dir, "calls"))
	for i, a := range answers {
		if err := os.WriteFile(filepath.Join(f.dir, fmt.Sprintf("answer.%d.json", i+1)), []byte(a), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "release", "fetch-artifacts.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(script, args...)
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(f.dir, "bin")+":"+os.Getenv("PATH"), "FAKE="+f.dir,
		"GITHUB_REPOSITORY=org/javo", "GITHUB_RUN_ID=42", "FETCH_ARTIFACTS_INTERVAL=0")
	out, err := cmd.CombinedOutput()
	calls, _ := os.ReadFile(filepath.Join(f.dir, "calls"))
	return string(out), strings.Fields(string(calls)), err
}

func TestDownloadsOnceEveryArtifactIsThere(t *testing.T) {
	f := newFake(t,
		artifact{"bin-amd64", map[string]string{"bin.tar": "amd64 binaries"}},
		artifact{"other", map[string]string{"x": "x"}},
		artifact{"bin-arm64", map[string]string{"bin.tar": "arm64 binaries"}},
	)
	into := t.TempDir()
	out, calls, err := f.run(t, []string{
		f.listing(t),
		f.listing(t, "bin-amd64"),
		f.listing(t, "bin-amd64", "other", "bin-arm64"),
	}, "60", into, "bin-amd64", "bin-arm64")
	if err != nil {
		t.Fatalf("fetch failed: %v\n%s", err, out)
	}
	if len(calls) != 3 {
		t.Fatalf("listed %d times, want 3 (the third listing has both): %v", len(calls), calls)
	}
	for arch, want := range map[string]string{"amd64": "amd64 binaries", "arm64": "arm64 binaries"} {
		got, err := os.ReadFile(filepath.Join(into, "bin-"+arch, "bin.tar"))
		if err != nil || string(got) != want {
			t.Errorf("bin-%s/bin.tar = %q, %v; want %q", arch, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(into, "other")); err == nil {
		t.Errorf("downloaded the artifact other, which was not asked for")
	}
}

func TestListsThisRunsArtifactsOnly(t *testing.T) {
	f := newFake(t, artifact{"a", map[string]string{"f": "1"}})
	_, calls, err := f.run(t, []string{f.listing(t, "a")}, "60", t.TempDir(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "repos/org/javo/actions/runs/42/artifacts") {
		t.Fatalf("listed %v, want this run's artifacts (repos/org/javo/actions/runs/42/artifacts)", calls)
	}
}

func TestGivesUpAfterTheTimeoutNamingWhatIsMissing(t *testing.T) {
	f := newFake(t, artifact{"bin-amd64", map[string]string{"f": "1"}}, artifact{"bin-arm64", map[string]string{"f": "2"}})
	out, _, err := f.run(t, []string{f.listing(t, "bin-amd64")}, "0", t.TempDir(), "bin-amd64", "bin-arm64")
	if err == nil {
		t.Fatalf("returned success without bin-arm64:\n%s", out)
	}
	var missing string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "::error::") {
			missing = line
		}
	}
	if !strings.Contains(missing, "bin-arm64") || strings.Contains(missing, "bin-amd64") {
		t.Fatalf("the error should name bin-arm64 as missing, and only it:\n%s", out)
	}
}

func TestAnExpiredArtifactIsNotThere(t *testing.T) {
	f := newFake(t, artifact{"a", map[string]string{"f": "1"}})
	expired := strings.Replace(f.listing(t, "a"), `"expired":false`, `"expired":true`, 1)
	if out, _, err := f.run(t, []string{expired}, "0", t.TempDir(), "a"); err == nil {
		t.Fatalf("an expired artifact counted:\n%s", out)
	}
}

func TestAZipThatIsNotTheOneListedIsRefused(t *testing.T) {
	f := newFake(t, artifact{"a", map[string]string{"f": "what was uploaded"}})
	listing := f.listing(t, "a")
	// The zip served differs from the one whose digest the listing names.
	other := newFake(t, artifact{"a", map[string]string{"f": "something else"}})
	swapped, err := os.ReadFile(filepath.Join(other.dir, "1.zip"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "1.zip"), swapped, 0o644); err != nil {
		t.Fatal(err)
	}
	into := t.TempDir()
	out, _, err := f.run(t, []string{listing}, "60", into, "a")
	if err == nil {
		t.Fatalf("a zip with another digest was accepted:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(into, "a", "f")); err == nil {
		t.Fatalf("the refused zip was unpacked")
	}
}

func TestAZipNotYetThereIsAskedForAgain(t *testing.T) {
	f := newFake(t, artifact{"a", map[string]string{"f": "content"}})
	if err := os.WriteFile(filepath.Join(f.dir, "1.notyet"), []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}
	into := t.TempDir()
	out, _, err := f.run(t, []string{f.listing(t, "a")}, "60", into, "a")
	if err != nil {
		t.Fatalf("fetch failed on a zip that was Not Found twice: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(filepath.Join(into, "a", "f")); err != nil || string(got) != "content" {
		t.Fatalf("a/f = %q, %v", got, err)
	}
}
