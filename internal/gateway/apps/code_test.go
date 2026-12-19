package apps_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// codeFixture is editFixture with "report" made editable by alice, bob as
// its editor, carol able to open it, and a server git can reach.
type codeFixture struct {
	*apitest.Fixture
	srv *httptest.Server
	app *model.App
}

func newCodeFixture(t *testing.T, extra ...any) *codeFixture {
	t.Helper()
	f, _ := editFixture(t, false, extra...)
	alice := f.Session(apitest.AliceID)
	if w := f.Do("POST", "/api/workspaces/report/editing", "", alice); w.Code != http.StatusOK {
		t.Fatalf("make editable: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", "/api/workspaces/report/editors", `{"users":["`+apitest.BobID+`"],"editorsCanPublish":false}`, alice); w.Code != http.StatusOK {
		t.Fatalf("add bob: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", "/api/workspaces/report/sharing", `{"access":"Restricted","users":["`+apitest.CarolID+`"],"groups":[]}`, alice); w.Code != http.StatusOK {
		t.Fatalf("share with carol: %d %s", w.Code, w.Body)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = apitest.Subdomains.UIHost
		f.Srv.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return &codeFixture{Fixture: f, srv: srv, app: f.GetWorkspace(apitest.AliceID, "report")}
}

// personalToken is a read-write personal token of who.
func (f *codeFixture) personalToken(who string) string {
	f.T.Helper()
	tok, _, err := f.Tokens.Create(context.Background(), model.Actor{Person: who}, token.Token{Name: "laptop", Owner: who, Scope: token.ScopeReadWrite})
	if err != nil {
		f.T.Fatal(err)
	}
	return tok
}

// url is the app's code address with tok as the password.
func (f *codeFixture) url(tok string) string {
	return strings.Replace(f.srv.URL, "http://", "http://person:"+tok+"@", 1) + "/api/code/" + apitest.AliceID + "/report.git"
}

// git runs git in dir as Bob, answering whether it worked and what it said.
func runGit(t *testing.T, dir string, args ...string) (string, bool) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Bob", "-c", "user.email=bob@example.com"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir())
	out, err := cmd.CombinedOutput()
	return string(out), err == nil
}

// cloneAndCommit clones the live version with tok into a new folder, makes
// branch with a changed app.py, and returns the folder.
func (f *codeFixture) cloneAndCommit(t *testing.T, tok, branch, title string) string {
	t.Helper()
	dir := t.TempDir()
	if out, ok := runGit(t, dir, "clone", "--branch", "live", f.url(tok), "w"); !ok {
		t.Fatalf("clone: %s", out)
	}
	work := filepath.Join(dir, "w")
	if out, ok := runGit(t, work, "switch", "-c", branch); !ok {
		t.Fatalf("branch: %s", out)
	}
	if err := os.WriteFile(filepath.Join(work, "app.py"), []byte("print('"+title+"')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, ok := runGit(t, work, "commit", "-am", title); !ok {
		t.Fatalf("commit: %s", out)
	}
	return work
}

type draftsJSON struct {
	Repository struct{ Path string }
	Items      []struct {
		Name, Title, Head string
		Number            int32
		Author            struct{ ID, DisplayName string }
	}
}

// An editor pushes their own draft with a personal token, as themselves:
// it shows among the app's drafts with its title, and the live version does
// not change.
func TestEditorPushesADraft(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	tok := f.personalToken(apitest.BobID)
	work := f.cloneAndCommit(t, tok, "drafts/"+apitest.BobID+"/priority", "Add a priority column")
	if out, ok := runGit(t, work, "push", "origin", "HEAD"); !ok {
		t.Fatalf("push: %s", out)
	}
	got := apitest.Decode[draftsJSON](t, f.Do("GET", "/api/workspaces/report/drafts?owner="+apitest.AliceID, "", f.Session(apitest.BobID)))
	if got.Repository.Path != "/api/code/"+apitest.AliceID+"/report.git" {
		t.Fatalf("repository %+v", got.Repository)
	}
	if len(got.Items) != 1 || got.Items[0].Name != "priority" || got.Items[0].Title != "Add a priority column" || got.Items[0].Author.ID != apitest.BobID || got.Items[0].Number != 1 {
		t.Fatalf("drafts %+v", got.Items)
	}
	events, _ := f.Db.Audit().List(context.Background(), 5)
	if !strings.Contains(eventsText(events), "app.repo.update by "+apitest.BobID) {
		t.Fatalf("the push is not on the audit log as bob's: %s", eventsText(events))
	}
}

// Nobody pushes to the live version or to someone else's drafts, the
// owner included: drafts are published, never pushed live.
func TestPushRules(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	bob := f.personalToken(apitest.BobID)
	for _, branch := range []string{"live", "drafts/" + apitest.AliceID + "/fix", "drafts/" + apitest.BobID + "/two/levels", "elsewhere"} {
		work := f.cloneAndCommit(t, bob, "tmp", "x")
		if out, ok := runGit(t, work, "push", "origin", "HEAD:refs/heads/"+branch); ok || !strings.Contains(out, "drafts") {
			t.Errorf("bob pushed %s: %s", branch, out)
		}
	}
	alice := f.personalToken(apitest.AliceID)
	work := f.cloneAndCommit(t, alice, "tmp", "x")
	if out, ok := runGit(t, work, "push", "origin", "HEAD:refs/heads/live"); ok {
		t.Errorf("alice pushed live: %s", out)
	}
	if out, ok := runGit(t, work, "push", "origin", "HEAD:refs/heads/drafts/"+apitest.AliceID+"/mine"); !ok {
		t.Errorf("alice's own draft: %s", out)
	}
}

// Someone who only opens the app, a stranger, a browser session and an
// app's own token read nothing.
func TestWhoReachesTheCode(t *testing.T) {
	t.Parallel()
	plain := gatewaytest.Workspace("plain", apitest.BobID, "Plain")
	f := newCodeFixture(t, plain)
	for name, tok := range map[string]string{
		"carol, who opens it": f.personalToken(apitest.CarolID),
		"dave, a stranger":    f.personalToken(apitest.DaveID),
		"bob's plain app":     f.AppToken(f.GetWorkspace(apitest.BobID, "plain"), token.ScopeReadWrite),
		"no token":            "",
	} {
		if out, ok := runGit(t, t.TempDir(), "clone", f.url(tok), "w"); ok {
			t.Errorf("%s cloned: %s", name, out)
		}
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/code/"+apitest.AliceID+"/report.git/info/refs?service=git-upload-pack", nil)
	r.Host = apitest.Subdomains.UIHost
	r.AddCookie(f.Session(apitest.BobID))
	f.Srv.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("a browser session: %d", w.Code)
	}
}

// An editor's own coding agent pushes their draft through its helper, which
// adds its token as a bearer token.
func TestEditorsAgentPushesADraft(t *testing.T) {
	t.Parallel()
	coder := gatewaytest.Workspace("coder", apitest.BobID, "Coder")
	coder.Template = "coder"
	f := newCodeFixture(t, apitest.CodingAgentTemplate(), coder)
	agent := f.GetWorkspace(apitest.BobID, "coder")
	tok, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, token.Token{
		Name: "coder", Owner: apitest.BobID, Scope: token.ScopeReadWrite,
		App: &token.App{Namespace: agent.Namespace, Name: agent.ObjectName(), Short: "coder"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// What the helper does: drop any credentials, add the token as a bearer.
	helper := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Host = apitest.Subdomains.UIHost
		f.Srv.ServeHTTP(w, r)
	}))
	defer helper.Close()
	dir := t.TempDir()
	if out, ok := runGit(t, dir, "clone", "--branch", "live", helper.URL+"/api/code/"+apitest.AliceID+"/report.git", "w"); !ok {
		t.Fatalf("clone: %s", out)
	}
	work := filepath.Join(dir, "w")
	runGit(t, work, "switch", "-c", "drafts/"+apitest.BobID+"/agent")
	if err := os.WriteFile(filepath.Join(work, "new.py"), []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "add", "new.py")
	runGit(t, work, "commit", "-m", "From the agent")
	if out, ok := runGit(t, work, "push", "origin", "HEAD"); !ok {
		t.Fatalf("push: %s", out)
	}
}

// eventsText is each audit event as "action by actor", one per line.
func eventsText(events []store.AuditEvent) string {
	var b strings.Builder
	for _, e := range events {
		b.WriteString(e.Action + " by " + e.Actor + "\n")
	}
	return b.String()
}

// The owner removes anyone's draft; a removed draft's objects leave the
// store, so pushing junk and removing it never fills the repository.
func TestRemovedDraftLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	before, _, err := f.Db.Repos().Load(context.Background(), f.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	work := f.cloneAndCommit(t, f.personalToken(apitest.BobID), "drafts/"+apitest.BobID+"/junk", "Junk")
	if out, ok := runGit(t, work, "push", "origin", "HEAD"); !ok {
		t.Fatalf("push: %s", out)
	}
	alice := f.cloneAndCommit(t, f.personalToken(apitest.AliceID), "tmp", "x")
	if out, ok := runGit(t, alice, "push", "origin", "--delete", "drafts/"+apitest.BobID+"/junk"); !ok {
		t.Fatalf("the owner removes bob's draft: %q", out)
	}
	after, refs, err := f.Db.Repos().Load(context.Background(), f.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) || len(refs) != 1 {
		t.Fatalf("objects %d -> %d, refs %v", len(before), len(after), refs)
	}
}
