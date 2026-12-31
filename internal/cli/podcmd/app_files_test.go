package podcmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/appfiles"
	"github.com/nebari-dev/javo/internal/cli/clitest"
	"github.com/nebari-dev/javo/internal/cli/exitcode"
)

func TestAppFilesSaysWhatItCopiedOrWhyNot(t *testing.T) {
	volume, home, term := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "term")
	if err := os.MkdirAll(filepath.Join(volume, "votes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(volume, "votes/app.py"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (said string, err error) {
		var stderr bytes.Buffer
		root := clitest.Root(NewAppFiles())
		root.SetErr(&stderr)
		root.SetArgs(append([]string{"app-files", "--volume=" + volume, "--termination-log=" + term}, args...))
		err = root.Execute()
		return stderr.String(), err
	}
	if _, err := run("--store"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(volume, appfiles.Store)); err != nil {
		t.Fatal(err)
	}
	if _, err := run("--home="+home, "--app=a1", "--file=votes/app.py"); err != nil {
		t.Fatal(err)
	}
	said, err := os.ReadFile(term)
	if f, ok := appfiles.Read(string(said)); err != nil || !ok || f.Folder != "votes" {
		t.Fatalf("it said %q, %v", said, err)
	}

	why, err := run("--home="+home, "--app=a1", "--file=app.py")
	var ee exitcode.Error
	if !errors.As(err, &ee) || ee.Code != 1 || !strings.Contains(why, "app.py") {
		t.Fatalf("%v, said %q", err, why)
	}
}
