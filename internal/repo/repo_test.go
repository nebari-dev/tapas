package repo_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nebari-dev/javo/internal/repo"
)

var alice = repo.Signature{Person: "alice-1a2b3c4d", Name: "Alice", When: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}

func sampleFiles() fstest.MapFS {
	return fstest.MapFS{
		"app.py":                  {Data: []byte("print('hello')\n")},
		"lib/helpers.py":          {Data: []byte("X = 1\n")},
		"run.sh":                  {Data: []byte("#!/bin/sh\n"), Mode: 0o755},
		".git/config":             {Data: []byte("[core]\n")},
		".env":                    {Data: []byte("TOKEN=secret\n")},
		".streamlit/secrets.toml": {Data: []byte("key = 1\n")},
		"lib/.git/objects":        {Data: []byte("x")},
	}
}

// git runs the git client in dir and fails the test on an error.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// A folder becomes the first version on the live branch: every file, kept
// executable where it was, nothing of a .git folder inside it. A clone over
// the read-only handler gets exactly that.
func TestImportThenCloneOverHTTP(t *testing.T) {
	r := repo.New()
	commit, err := r.Import(sampleFiles(), alice, "First version")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.Head(repo.Live); err != nil || got != commit {
		t.Fatalf("live = %s %v, want %s", got, err, commit)
	}
	srv := httptest.NewServer(http.StripPrefix("/repo.git", repo.UploadOnly(func(*http.Request) (*repo.Repo, error) { return r, nil })))
	defer srv.Close()

	dir := t.TempDir()
	git(t, dir, "clone", "--branch", "live", srv.URL+"/repo.git", "out")
	for name, want := range map[string]string{"app.py": "print('hello')\n", "lib/helpers.py": "X = 1\n"} {
		got, err := os.ReadFile(filepath.Join(dir, "out", name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q %v", name, got, err)
		}
	}
	if info, err := os.Stat(filepath.Join(dir, "out", "run.sh")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("run.sh mode %v %v", info, err)
	}
	for _, hidden := range []string{"lib/.git", ".env", ".streamlit"} {
		if _, err := os.Stat(filepath.Join(dir, "out", hidden)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("hidden %s came along: %v", hidden, err)
		}
	}
	if got := git(t, filepath.Join(dir, "out"), "log", "-1", "--format=%an|%s"); got != "Alice|First version\n" {
		t.Errorf("commit %q", got)
	}
}

// The read-only handler never takes a push.
func TestUploadOnlyRefusesPushes(t *testing.T) {
	r := repo.New()
	if _, err := r.Import(sampleFiles(), alice, "First version"); err != nil {
		t.Fatal(err)
	}
	h := repo.UploadOnly(func(*http.Request) (*repo.Repo, error) { return r, nil })
	for _, target := range []string{"/info/refs?service=git-receive-pack", "/git-receive-pack"} {
		w := httptest.NewRecorder()
		method := http.MethodGet
		if target == "/git-receive-pack" {
			method = http.MethodPost
		}
		h.ServeHTTP(w, httptest.NewRequest(method, target, nil))
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d", method, target, w.Code)
		}
	}
}

// What a repository holds survives a save and a load, and only what changed
// since the load is saved again.
func TestChangesRoundTrip(t *testing.T) {
	r := repo.New()
	commit, err := r.Import(sampleFiles(), alice, "First version")
	if err != nil {
		t.Fatal(err)
	}
	objects, refs := r.Changes()
	if len(objects) == 0 || len(refs) != 1 || refs[0].Name != "refs/heads/live" || refs[0].Old != "" || refs[0].New != commit {
		t.Fatalf("changes %d objects, refs %+v", len(objects), refs)
	}
	loaded, err := repo.Load(objects, map[string]string{"refs/heads/live": commit})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := loaded.Head(repo.Live); got != commit {
		t.Fatalf("loaded live %s", got)
	}
	if o, r := loaded.Changes(); len(o) != 0 || len(r) != 0 {
		t.Fatalf("a loaded repository has changes: %d %+v", len(o), r)
	}
	if got, err := loaded.ReadFile(repo.Live, "lib/helpers.py"); err != nil || string(got) != "X = 1\n" {
		t.Fatalf("read %q %v", got, err)
	}
}

// A folder too big for a repository is refused whole.
func TestImportLimits(t *testing.T) {
	big := fstest.MapFS{"data.bin": {Data: make([]byte, repo.MaxFileBytes+1)}}
	if _, err := repo.New().Import(big, alice, "x"); !errors.Is(err, repo.ErrTooLarge) {
		t.Fatalf("big file: %v", err)
	}
	if _, err := repo.New().Import(fstest.MapFS{}, alice, "x"); !errors.Is(err, repo.ErrEmpty) {
		t.Fatalf("empty folder: %v", err)
	}
}
