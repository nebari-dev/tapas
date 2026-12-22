package oci_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"

	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// nebiBin is the nebi CLI the interop tests run: $JAVO_TEST_NEBI, else
// bin/nebi (make bin/nebi), the release the Tapas image carries.
func nebiBin(t *testing.T) string {
	t.Helper()
	if b := os.Getenv("JAVO_TEST_NEBI"); b != "" {
		return b
	}
	_, here, _, _ := runtime.Caller(0)
	b := filepath.Join(filepath.Dir(here), "..", "..", "..", "bin", "nebi")
	if _, err := os.Stat(b); err != nil {
		t.Fatalf("no nebi at %s: run make bin/nebi or set JAVO_TEST_NEBI", b)
	}
	return b
}

// nebi runs the nebi CLI in dir with state as its home and data folder,
// and returns what it printed.
func nebi(t *testing.T, state, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(nebiBin(t), args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "NEBI_DATA_DIR="+filepath.Join(state, "data"), "HOME="+state)
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stderr, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("nebi %v: %v\n%s", args, err, stderr.String())
	}
	return stderr.String()
}

func TestNebiImportRestoresWhatTapasPublished(t *testing.T) {
	host := startRegistry(t)
	c := oci.New(oci.Registry{Host: host, Namespace: "tapas", PlainHTTP: true}, oci.DefaultLimits)
	files := workflowFolder()
	published, err := c.Publish(context.Background(), "workflows/report", folder(t, writeTree(t, files)).FS())
	if err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "restored")
	nebi(t, t.TempDir(), t.TempDir(), "import", "http://"+published.Ref.Repository+":"+published.Ref.Tag, "-o", out)

	for _, f := range published.Files {
		got, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(f.Path)))
		if err != nil {
			t.Fatalf("nebi did not restore %s: %v", f.Path, err)
		}
		if string(got) != files[f.Path] {
			t.Errorf("%s restored as %q, want %q", f.Path, got, files[f.Path])
		}
	}
}

var nebiPublished = regexp.MustCompile(`Published (\S+):(sha-[0-9a-f]{12}) \(digest: (sha256:[0-9a-f]{64})\)`)

func TestTapasPullsWhatNebiPublishedUnderTheSameTag(t *testing.T) {
	host := startRegistry(t)
	files := workflowFolder()
	dir := writeTree(t, files)

	state := t.TempDir()
	nebi(t, state, dir, "registry", "add", "--local", "--name", "test", "--url", "http://"+host, "--namespace", "tapas", "--default")
	nebi(t, state, dir, "init")
	m := nebiPublished.FindStringSubmatch(nebi(t, state, dir, "publish", "--local", "--repo", "workflows/report"))
	if m == nil {
		t.Fatal("nebi publish printed no published reference")
	}

	plan, err := oci.Preview(folder(t, dir).FS(), oci.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Tag != m[2] {
		t.Fatalf("Tapas tags the folder %s, nebi tagged it %s", plan.Tag, m[2])
	}

	c := oci.New(oci.Registry{Host: host, Namespace: "tapas", PlainHTTP: true}, oci.DefaultLimits)
	var buf bytes.Buffer
	got, err := c.Archive(context.Background(), oci.Ref{Repository: m[1], Digest: m[3]}, &buf)
	if err != nil {
		t.Fatalf("archive nebi's bundle: %v", err)
	}
	pulled := untar(t, buf.Bytes())
	if len(pulled) != len(plan.Files) || len(got.Files) != len(plan.Files) {
		t.Fatalf("pulled %v, want the %d files Tapas would publish", keys(pulled), len(plan.Files))
	}
	for _, f := range plan.Files {
		if pulled[f.Path] != files[f.Path] {
			t.Errorf("%s pulled as %q, want %q", f.Path, pulled[f.Path], files[f.Path])
		}
	}
}
