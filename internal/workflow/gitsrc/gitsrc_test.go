package gitsrc_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/httpx"
	"github.com/nebari-dev/javo/internal/workflow/gitsrc"
)

// repo is a bare repository on disk, served over https by git http-backend.
type repo struct {
	t    *testing.T
	work string // a clone to commit in
	bare string
	url  string
	srv  *httptest.Server
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=alice", "GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_COMMITTER_NAME=alice", "GIT_COMMITTER_EMAIL=alice@example.com", "GIT_CONFIG_NOSYSTEM=1", "HOME="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepo makes a repository whose server allows a partial fetch (filter)
// and wants by SHA when partial is true, and neither otherwise. auth, when
// set, wraps the handler.
func newRepo(t *testing.T, partial bool, auth func(http.Handler) http.Handler) *repo {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	r := &repo{t: t, work: filepath.Join(root, "work"), bare: filepath.Join(root, "srv", "flows.git")}
	git(t, root, "init", "-q", "--bare", "-b", "main", r.bare)
	if partial {
		git(t, r.bare, "config", "uploadpack.allowFilter", "true")
		git(t, r.bare, "config", "uploadpack.allowAnySHA1InWant", "true")
	}
	git(t, root, "clone", "-q", r.bare, r.work)
	execPath := git(t, root, "--exec-path")
	var h http.Handler = &cgi.Handler{
		Path: gitPath, Args: []string{"http-backend"}, Dir: root,
		Env: []string{"GIT_PROJECT_ROOT=" + filepath.Join(root, "srv"), "GIT_HTTP_EXPORT_ALL=1", "GIT_EXEC_PATH=" + execPath, "GIT_CONFIG_NOSYSTEM=1", "HOME=" + root},
	}
	if auth != nil {
		h = auth(h)
	}
	r.srv = httptest.NewTLSServer(h)
	t.Cleanup(r.srv.Close)
	r.url = r.srv.URL + "/flows.git"
	return r
}

// commit writes files (path to content; "" removes it) and pushes main.
func (r *repo) commit(files map[string]string) string {
	r.t.Helper()
	for p, content := range files {
		full := filepath.Join(r.work, p)
		if content == "" {
			git(r.t, r.work, "rm", "-q", p)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			r.t.Fatal(err)
		}
		git(r.t, r.work, "add", p)
	}
	git(r.t, r.work, "commit", "-q", "-m", "change")
	git(r.t, r.work, "push", "-q", "origin", "HEAD:main")
	return git(r.t, r.work, "rev-parse", "HEAD")
}

func (r *repo) fetcher(l gitsrc.Limits) *gitsrc.Fetcher {
	if l.Files == 0 {
		l = gitsrc.Limits{Files: 100, FileBytes: 1 << 20, TotalBytes: 4 << 20, PackBytes: 16 << 20, Time: time.Minute}
	}
	return &gitsrc.Fetcher{Client: r.srv.Client(), Limits: l}
}

func names(fsys fs.FS) []string {
	var out []string
	_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, _ error) error {
		if !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

var talks = map[string]string{
	"workflows/talks/SKILL.md":   "---\nname: talks\ndescription: Lists talks.\n---\n",
	"workflows/talks/pixi.toml":  "[tasks]\nrun = \"python run.py\"\n",
	"workflows/talks/pixi.lock":  "version: 6\n",
	"workflows/talks/lib/run.py": "print('talks')\n",
	"workflows/other/SKILL.md":   "---\nname: other\n---\n",
	"README.md":                  "flows\n",
}

// A folder is fetched at the commit its branch names: only its own files,
// by paths relative to it, and the commit's full SHA.
func TestFetchesAFolderAtABranch(t *testing.T) {
	t.Parallel()
	for name, partial := range map[string]bool{"partial": true, "whole commit": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t, partial, nil)
			sha := r.commit(talks)
			got, err := r.fetcher(gitsrc.Limits{}).Fetch(context.Background(), gitsrc.Source{URL: r.url, Ref: "main", Path: "workflows/talks"}, "")
			if err != nil {
				t.Fatal(err)
			}
			if got.Commit != sha {
				t.Errorf("commit %s, want %s", got.Commit, sha)
			}
			if n := strings.Join(names(got.Files), ","); n != "SKILL.md,lib/run.py,pixi.lock,pixi.toml" {
				t.Errorf("files %s", n)
			}
			if b, _ := fs.ReadFile(got.Files, "lib/run.py"); string(b) != "print('talks')\n" {
				t.Errorf("run.py %q", b)
			}
		})
	}
}

// The default branch, a tag (an annotated one peeled to its commit) and a
// full commit SHA each pin the commit they name; an older SHA gives the
// files as they were then.
func TestResolvesRefsToCommits(t *testing.T) {
	t.Parallel()
	r := newRepo(t, true, nil)
	first := r.commit(talks)
	git(t, r.work, "tag", "-a", "-m", "v1", "v1")
	git(t, r.work, "push", "-q", "origin", "v1")
	second := r.commit(map[string]string{"workflows/talks/lib/run.py": "print('new')\n"})
	f := r.fetcher(gitsrc.Limits{})
	for ref, want := range map[string]string{"": second, "main": second, "refs/heads/main": second, "v1": first, first: first} {
		got, err := f.Fetch(context.Background(), gitsrc.Source{URL: r.url, Ref: ref, Path: "workflows/talks"}, "")
		if err != nil {
			t.Fatalf("%q: %v", ref, err)
		}
		if got.Commit != want {
			t.Errorf("%q: commit %s, want %s", ref, got.Commit, want)
		}
	}
	old, err := f.Fetch(context.Background(), gitsrc.Source{URL: r.url, Ref: first, Path: "workflows/talks"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := fs.ReadFile(old.Files, "lib/run.py"); string(b) != "print('talks')\n" {
		t.Errorf("at %s: run.py %q", first, b)
	}
}

// A server that fetches only what it advertises cannot give an older commit
// by SHA: the fetch says to name a branch or tag.
func TestOlderSHAOnAServerThatFetchesOnlyTips(t *testing.T) {
	t.Parallel()
	r := newRepo(t, false, nil)
	first := r.commit(talks)
	r.commit(map[string]string{"workflows/talks/lib/run.py": "print('new')\n"})
	_, err := r.fetcher(gitsrc.Limits{}).Fetch(context.Background(), gitsrc.Source{URL: r.url, Ref: first, Path: "workflows/talks"}, "")
	if !errors.Is(err, gitsrc.ErrBySHA) {
		t.Fatalf("err %v, want ErrBySHA", err)
	}
}

// What cannot be fetched says why: an unknown ref or folder is not found,
// a ref that is not a branch or tag (a pull request's) is refused, and so
// is an address that is not https or a folder that leaves the repository.
func TestRefusals(t *testing.T) {
	t.Parallel()
	r := newRepo(t, true, nil)
	r.commit(talks)
	f := r.fetcher(gitsrc.Limits{})
	for name, c := range map[string]struct {
		src  gitsrc.Source
		want error
	}{
		"no branch":     {gitsrc.Source{URL: r.url, Ref: "nope", Path: "workflows/talks"}, gitsrc.ErrNotFound},
		"no folder":     {gitsrc.Source{URL: r.url, Ref: "main", Path: "workflows/nope"}, gitsrc.ErrNotFound},
		"a file":        {gitsrc.Source{URL: r.url, Ref: "main", Path: "README.md"}, gitsrc.ErrNotFound},
		"pull request":  {gitsrc.Source{URL: r.url, Ref: "refs/pull/1/head", Path: "workflows/talks"}, gitsrc.ErrInvalid},
		"short sha":     {gitsrc.Source{URL: r.url, Ref: "abc^1", Path: "workflows/talks"}, gitsrc.ErrInvalid},
		"no repository": {gitsrc.Source{URL: r.srv.URL + "/missing.git", Ref: "main"}, gitsrc.ErrNotFound},
		"http":          {gitsrc.Source{URL: strings.Replace(r.url, "https://", "http://", 1)}, gitsrc.ErrInvalid},
		"user":          {gitsrc.Source{URL: strings.Replace(r.url, "https://", "https://alice:pw@", 1)}, gitsrc.ErrInvalid},
		"query":         {gitsrc.Source{URL: r.url + "?x=1"}, gitsrc.ErrInvalid},
		"dot dot":       {gitsrc.Source{URL: r.url, Path: "workflows/../.."}, gitsrc.ErrInvalid},
	} {
		if _, err := f.Fetch(context.Background(), c.src, ""); !errors.Is(err, c.want) {
			t.Errorf("%s: err %v, want %v", name, err, c.want)
		}
	}
}

// A link or a submodule in the folder is refused, never followed.
func TestRefusesLinks(t *testing.T) {
	t.Parallel()
	r := newRepo(t, true, nil)
	r.commit(talks)
	if err := os.Symlink("/etc/passwd", filepath.Join(r.work, "workflows/talks/passwd")); err != nil {
		t.Fatal(err)
	}
	git(t, r.work, "add", "workflows/talks/passwd")
	git(t, r.work, "commit", "-q", "-m", "link")
	git(t, r.work, "push", "-q", "origin", "HEAD:main")
	_, err := r.fetcher(gitsrc.Limits{}).Fetch(context.Background(), gitsrc.Source{URL: r.url, Ref: "main", Path: "workflows/talks"}, "")
	if !errors.Is(err, gitsrc.ErrInvalid) || !strings.Contains(err.Error(), "passwd is a link") {
		t.Fatalf("err %v", err)
	}
}

// The limits hold: too many files, a file too large, too much in all. A
// large file outside the folder does not count where the server allows a
// partial fetch; where it does not, the whole commit is fetched and does.
func TestLimits(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("x", 3000)
	src := func(r *repo) gitsrc.Source { return gitsrc.Source{URL: r.url, Ref: "main", Path: "workflows/talks"} }
	small := gitsrc.Limits{Files: 100, FileBytes: 2000, TotalBytes: 4000, PackBytes: 1 << 20, Time: time.Minute}

	r := newRepo(t, true, nil)
	r.commit(talks)
	if _, err := r.fetcher(gitsrc.Limits{Files: 3, FileBytes: 1 << 20, TotalBytes: 1 << 20, PackBytes: 1 << 20}).Fetch(context.Background(), src(r), ""); !errors.Is(err, gitsrc.ErrTooLarge) {
		t.Errorf("files: %v", err)
	}
	r.commit(map[string]string{"elsewhere/big.bin": big})
	if _, err := r.fetcher(small).Fetch(context.Background(), src(r), ""); err != nil {
		t.Errorf("a large file outside the folder, partial: %v", err)
	}
	r.commit(map[string]string{"workflows/talks/big.bin": big})
	if _, err := r.fetcher(small).Fetch(context.Background(), src(r), ""); !errors.Is(err, gitsrc.ErrTooLarge) {
		t.Errorf("a large file in the folder: %v", err)
	}

	whole := newRepo(t, false, nil)
	whole.commit(talks)
	whole.commit(map[string]string{"elsewhere/big.bin": big})
	if _, err := whole.fetcher(small).Fetch(context.Background(), src(whole), ""); !errors.Is(err, gitsrc.ErrTooLarge) {
		t.Errorf("a large file outside the folder, whole commit: %v", err)
	}
}

// A token is sent as a basic sign-in; without one a repository that needs
// it says so.
func TestToken(t *testing.T) {
	t.Parallel()
	r := newRepo(t, true, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if _, pw, ok := req.BasicAuth(); !ok || pw != "tok-1" {
				w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			h.ServeHTTP(w, req)
		})
	})
	// The fixture's own pushes go to the bare repository on disk, not over http.
	r.commit(talks)
	f := r.fetcher(gitsrc.Limits{})
	if _, err := f.Fetch(context.Background(), gitsrc.Source{URL: r.url, Ref: "main", Path: "workflows/talks"}, ""); !errors.Is(err, gitsrc.ErrAuth) {
		t.Errorf("no token: %v", err)
	}
	if _, err := f.Fetch(context.Background(), gitsrc.Source{URL: r.url, Ref: "main", Path: "workflows/talks"}, "tok-1"); err != nil {
		t.Errorf("token: %v", err)
	}
}

// Production's client never reaches a loopback or private address unless
// an admin listed the host.
func TestClientRefusesPrivateAddresses(t *testing.T) {
	t.Parallel()
	r := newRepo(t, true, nil)
	r.commit(talks)
	src := gitsrc.Source{URL: r.url, Ref: "main", Path: "workflows/talks"}
	l := gitsrc.Limits{Files: 100, FileBytes: 1 << 20, TotalBytes: 1 << 20, PackBytes: 1 << 20}
	_, err := (&gitsrc.Fetcher{Client: gitsrc.Client(nil), Limits: l}).Fetch(context.Background(), src, "")
	if !errors.Is(err, httpx.ErrBlockedAddress) {
		t.Errorf("unlisted loopback: %v", err)
	}
	// Listed, the address is dialled: the test server's certificate is
	// then what stops it.
	_, err = (&gitsrc.Fetcher{Client: gitsrc.Client([]string{"127.0.0.1"}), Limits: l}).Fetch(context.Background(), src, "")
	if err == nil || errors.Is(err, httpx.ErrBlockedAddress) || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("listed loopback: %v", err)
	}
}
