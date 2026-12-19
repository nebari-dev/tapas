package repo_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nebari-dev/javo/internal/repo"
)

// pushServer serves r for fetch and push; a push is allowed only to
// branches allow accepts, and saved changes are kept in saved.
type pushServer struct {
	mu    sync.Mutex
	r     *repo.Repo
	saved [][]repo.RefUpdate
}

func (p *pushServer) handler(allow func([]repo.RefUpdate) error) http.Handler {
	return repo.Serve(repo.Service{
		Open: func(*http.Request) (*repo.Repo, error) { return p.r, nil },
		Push: func(_ *http.Request, upd []repo.RefUpdate) error { return allow(upd) },
		Save: func(_ *http.Request, r *repo.Repo) error {
			p.mu.Lock()
			defer p.mu.Unlock()
			_, refs := r.Changes()
			p.saved = append(p.saved, refs)
			return nil
		},
	})
}

func gitTry(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir(),
		"GIT_AUTHOR_NAME=Bob", "GIT_AUTHOR_EMAIL=bob@example.com", "GIT_COMMITTER_NAME=Bob", "GIT_COMMITTER_EMAIL=bob@example.com")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// A person clones, commits on a branch and pushes it: the server takes the
// objects and the new branch, as its allow rule lets it, and the live branch
// does not move.
func TestPushADraft(t *testing.T) {
	r := repo.New()
	live, err := r.Import(sampleFiles(), alice, "First version")
	if err != nil {
		t.Fatal(err)
	}
	ps := &pushServer{r: r}
	var asked []repo.RefUpdate
	srv := httptest.NewServer(ps.handler(func(upd []repo.RefUpdate) error { asked = upd; return nil }))
	defer srv.Close()

	dir := t.TempDir()
	work := filepath.Join(dir, "out")
	git(t, dir, "clone", "--branch", "live", srv.URL+"/x.git", "out")
	git(t, work, "switch", "-c", "drafts/bob/dark")
	if err := os.WriteFile(filepath.Join(work, "app.py"), []byte("print('dark')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, work, "-c", "user.name=Bob", "-c", "user.email=bob@example.com", "commit", "-am", "Dark mode")
	if out, err := gitTry(t, work, "push", "origin", "HEAD"); err != nil {
		t.Fatalf("push: %v\n%s", err, out)
	}
	if len(asked) != 1 || asked[0].Name != "refs/heads/drafts/bob/dark" || asked[0].Old != "" || asked[0].New == "" {
		t.Fatalf("asked %+v", asked)
	}
	if got, _ := r.Head("drafts/bob/dark"); got != asked[0].New {
		t.Fatalf("draft head %s", got)
	}
	if got, _ := r.Head(repo.Live); got != live {
		t.Fatalf("live moved to %s", got)
	}
	if got, err := r.ReadFile("drafts/bob/dark", "app.py"); err != nil || string(got) != "print('dark')\n" {
		t.Fatalf("draft app.py %q %v", got, err)
	}
	if len(ps.saved) != 1 {
		t.Fatalf("saved %d times", len(ps.saved))
	}
}

// A push the allow rule refuses changes nothing and the person reads why.
func TestPushRefused(t *testing.T) {
	r := repo.New()
	live, err := r.Import(sampleFiles(), alice, "First version")
	if err != nil {
		t.Fatal(err)
	}
	ps := &pushServer{r: r}
	srv := httptest.NewServer(ps.handler(func([]repo.RefUpdate) error {
		return &repo.HTTPError{Status: http.StatusForbidden, Text: "you may only push your own drafts"}
	}))
	defer srv.Close()
	dir := t.TempDir()
	work := filepath.Join(dir, "out")
	git(t, dir, "clone", "--branch", "live", srv.URL+"/x.git", "out")
	if err := os.WriteFile(filepath.Join(work, "app.py"), []byte("evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, work, "-c", "user.name=Bob", "-c", "user.email=bob@example.com", "commit", "-am", "Change live")
	out, err := gitTry(t, work, "push", "origin", "live")
	if err == nil || !strings.Contains(out, "you may only push your own drafts") {
		t.Fatalf("push to live: %v\n%s", err, out)
	}
	if got, _ := r.Head(repo.Live); got != live || len(ps.saved) != 0 {
		t.Fatalf("live %s, saved %d", got, len(ps.saved))
	}
}

// Pushes() reads what a request asks without applying it.
func TestPushWithoutPushRuleIsRefused(t *testing.T) {
	r := repo.New()
	if _, err := r.Import(sampleFiles(), alice, "First version"); err != nil {
		t.Fatal(err)
	}
	h := repo.Serve(repo.Service{Open: func(*http.Request) (*repo.Repo, error) { return r, nil }})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/info/refs?service=git-receive-pack", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("code %d", w.Code)
	}
	_ = errors.New
}
