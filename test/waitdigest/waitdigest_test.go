// Package waitdigest tests scripts/build/wait-digest.sh, which hands the
// digest the image job pushed to a job that runs beside it: always the
// digest of the image job this attempt of the run has, never an earlier
// attempt's.
package waitdigest

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGh answers the three API calls from files, as gh api does: the jobs of
// attempt 2, the run's artifacts, and artifact <id> as a zip. Each list may
// change from call to call: <list>.<n>.json answers the nth call and those
// after it.
const fakeGh = `#!/bin/sh
[ "$1" = api ] || exit 9
url=$2 filter=
[ "${3:-}" = --jq ] && filter=$4
list() {
  echo >> "$FAKE/$1.calls"
  n=$(wc -l < "$FAKE/$1.calls")
  while [ ! -f "$FAKE/$1.$((n)).json" ]; do n=$((n - 1)); [ "$n" -gt 0 ] || exit 1; done
  jq -r "$filter" "$FAKE/$1.$((n)).json"
}
case "$url" in
  repos/o/r/actions/runs/7/attempts/2/jobs*) list jobs ;;
  repos/o/r/actions/runs/7/artifacts*) list artifacts ;;
  repos/o/r/actions/artifacts/*/zip) id=${url%/zip}; cat "$FAKE/${id##*/}.zip" ;;
  *) echo "unexpected call: $url" >&2; exit 9 ;;
esac
`

var (
	oldDigest = "sha256:" + strings.Repeat("a", 64)
	newDigest = "sha256:" + strings.Repeat("b", 64)
)

type artifact struct {
	id      int
	attempt int
	created string
	holds   string
}

type fake struct {
	t   *testing.T
	dir string
}

func newFake(t *testing.T) fake {
	t.Helper()
	f := fake{t, t.TempDir()}
	f.write("gh", fakeGh)
	f.write("sleep", "#!/bin/sh\n")
	return f
}

func (f fake) write(name, body string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(body), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

// image sets the image job's state from the nth look on.
func (f fake) image(n int, status, conclusion, started string) {
	f.write(fmt.Sprintf("jobs.%d.json", n), fmt.Sprintf(
		`{"jobs":[{"name":"Chart","status":"queued","conclusion":null,"started_at":null},{"name":"Image","status":%q,"conclusion":%s,"started_at":%q}]}`,
		status, conclusion, started))
}

// artifacts sets the run's artifacts from the nth look on.
func (f fake) artifacts(n int, as ...artifact) {
	f.t.Helper()
	list := []string{`{"id":1,"name":"video","created_at":"2027-01-01T23:00:00Z"}`}
	for _, a := range as {
		list = append(list, fmt.Sprintf(`{"id":%d,"name":"image-digest-%d","created_at":%q}`, a.id, a.attempt, a.created))
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		w, err := z.Create("image-digest")
		if err != nil {
			f.t.Fatal(err)
		}
		fmt.Fprintln(w, a.holds)
		if err := z.Close(); err != nil {
			f.t.Fatal(err)
		}
		f.write(fmt.Sprintf("%d.zip", a.id), b.String())
	}
	f.write(fmt.Sprintf("artifacts.%d.json", n), `{"artifacts":[`+strings.Join(list, ",")+`]}`)
}

func (f fake) run() (stdout, stderr string, err error) {
	f.t.Helper()
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "build", "wait-digest.sh"))
	if err != nil {
		f.t.Fatal(err)
	}
	var out, errb strings.Builder
	cmd := exec.Command(script, "Image", "5")
	cmd.Env = append(os.Environ(), "PATH="+f.dir+":"+os.Getenv("PATH"), "FAKE="+f.dir,
		"GITHUB_REPOSITORY=o/r", "GITHUB_RUN_ID=7", "GITHUB_RUN_ATTEMPT=2")
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	return out.String(), errb.String(), err
}

// Every job run again: the first attempt's digest is still listed while the
// image is built anew, and must not be taken.
func TestARerunWaitsForItsOwnImage(t *testing.T) {
	f := newFake(t)
	f.image(1, "queued", "null", "2027-01-01T11:00:00Z")
	f.image(2, "in_progress", "null", "2027-01-01T11:00:05Z")
	first := artifact{id: 11, attempt: 1, created: "2027-01-01T10:00:50Z", holds: oldDigest}
	f.artifacts(1, first)
	f.artifacts(3, first, artifact{id: 12, attempt: 2, created: "2027-01-01T11:00:55Z", holds: newDigest})
	stdout, stderr, err := f.run()
	if err != nil {
		t.Fatalf("err = %v\n%s", err, stderr)
	}
	if stdout != newDigest+"\n" {
		t.Errorf("digest = %q, want the second attempt's %q", stdout, newDigest)
	}
}

// Only the failed jobs run again: GitHub carries the image job over with the
// times it had, and its digest is the first attempt's.
func TestARerunOfThisJobAloneTakesTheImageCarriedOver(t *testing.T) {
	f := newFake(t)
	f.image(1, "completed", `"success"`, "2027-01-01T10:00:00Z")
	f.artifacts(1, artifact{id: 11, attempt: 1, created: "2027-01-01T10:00:50Z", holds: oldDigest})
	stdout, stderr, err := f.run()
	if err != nil {
		t.Fatalf("err = %v\n%s", err, stderr)
	}
	if stdout != oldDigest+"\n" {
		t.Errorf("digest = %q, want %q", stdout, oldDigest)
	}
}

func TestAnImageJobThatEndsWithoutAnImageStopsTheWait(t *testing.T) {
	for _, conclusion := range []string{"failure", "cancelled", "timed_out"} {
		f := newFake(t)
		f.image(1, "in_progress", "null", "2027-01-01T11:00:00Z")
		f.image(3, "completed", `"`+conclusion+`"`, "2027-01-01T11:00:00Z")
		f.artifacts(1, artifact{id: 11, attempt: 1, created: "2027-01-01T10:00:50Z", holds: oldDigest})
		stdout, stderr, err := f.run()
		if err == nil || stdout != "" {
			t.Errorf("%s: it went on with %q", conclusion, stdout)
		}
		if !strings.Contains(stderr, "ended ("+conclusion+")") {
			t.Errorf("%s: stderr = %q", conclusion, stderr)
		}
	}
}

func TestAnArtifactThatHoldsNoDigestIsRefused(t *testing.T) {
	f := newFake(t)
	f.image(1, "completed", `"success"`, "2027-01-01T11:00:00Z")
	f.artifacts(1, artifact{id: 12, attempt: 2, created: "2027-01-01T11:00:55Z", holds: ""})
	stdout, stderr, err := f.run()
	if err == nil || stdout != "" {
		t.Errorf("it went on with %q", stdout)
	}
	if !strings.Contains(stderr, "holds no image digest") {
		t.Errorf("stderr = %q", stderr)
	}
}
