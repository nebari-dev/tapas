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
	"time"

	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// homeReport is alice's app running agents/report/app.py from her home.
func homeReport() *model.App {
	app := gatewaytest.Workspace("report", apitest.AliceID, "Report")
	app.File, app.Sample = "agents/report/app.py", true
	return app
}

// editFixture has alice's home-folder app "report" on a template that may
// be shared and takes repositories, with editing on (unless off) and her
// folder agents/report holding app.py and README.md.
func editFixture(t *testing.T, off bool, extra ...any) (*apitest.Fixture, *apitest.StubFilesLister) {
	t.Helper()
	lister := &apitest.StubFilesLister{Content: "print('hi')\n", Entries: []files.Entry{{Name: "app.py", Size: 12}, {Name: "README.md", Size: 12}}}
	tpl := apitest.SharableTemplate(model.AccessPublic)
	tpl.Spec.FromRepo = model.FromRepoOptional
	now := time.Now()
	f := apitest.New(t, apitest.Options{
		Urls: apitest.Subdomains, Editing: !off, Files: lister,
		People: []apitest.TestPerson{apitest.SignedIn("alice", now), apitest.SignedIn("bob", now), apitest.SignedIn("carol", now), apitest.SignedIn("dave", now)},
	}, append([]any{tpl, homeReport()}, extra...)...)
	return f, lister
}

// Making an app editable copies its folder from the owner's home into the
// repository Tapas keeps, as the first version, recorded as the owner's;
// from then on the app runs from that repository.
func TestOwnerMakesAnAppEditable(t *testing.T) {
	t.Parallel()
	f, lister := editFixture(t, false)
	w := f.Do("POST", "/api/workspaces/report/editing", "", f.Session(apitest.AliceID))
	if w.Code != http.StatusOK {
		t.Fatalf("make editable: %d %s", w.Code, w.Body)
	}
	app := f.GetWorkspace(apitest.AliceID, "report")
	// Its sample was copied into the folder Tapas now keeps: the pod never
	// copies it out of the home again.
	if app.Source == nil || !app.Source.Managed || app.File != "app.py" || app.Sample {
		t.Fatalf("app %+v source %+v", app, app.Source)
	}
	if lister.Path != "agents/report" {
		t.Fatalf("read the folder %q", lister.Path)
	}
	view := apitest.Decode[struct{ Source *struct{ Managed bool } }](t, f.Do("GET", "/api/workspaces/report", "", f.Session(apitest.AliceID)))
	if view.Source == nil || !view.Source.Managed {
		t.Fatalf("the app's view does not say Tapas keeps its code: %+v", view.Source)
	}
	versions, err := f.Db.Repos().Versions(context.Background(), app.ID, 10)
	if err != nil || len(versions) != 1 || versions[0].Kind != model.VersionImport || versions[0].By != apitest.AliceID {
		t.Fatalf("history %+v %v", versions, err)
	}
	if w := f.Do("POST", "/api/workspaces/report/editing", "", f.Session(apitest.AliceID)); w.Code != http.StatusConflict {
		t.Fatalf("again: %d %s", w.Code, w.Body)
	}
}

// Only the owner, in person, makes an app editable, while the platform
// allows editing, for an app whose files are in a folder of their own in
// the home.
func TestMakeEditableRefusals(t *testing.T) {
	t.Parallel()
	loose := gatewaytest.Workspace("loose", apitest.AliceID, "Loose")
	loose.File = "app.py"
	outside := apitest.RepoApp("outside")
	outside.Template = "streamlit"
	api := gatewaytest.Workspace("api", apitest.AliceID, "API")
	api.File, api.APIAccess = "agents/api/app.py", model.APIAccessRead
	for _, tc := range []struct {
		name, app, who string
		admin, off     bool
		code           int
		want           reasons.MessageCode
	}{
		{"someone else", "report", apitest.BobID, false, false, http.StatusNotFound, reasons.MsgAppNotFound},
		{"a platform admin", "report", apitest.DaveID, true, false, http.StatusForbidden, reasons.MsgRewriteOwnerOnly},
		{"editing off", "report", apitest.AliceID, false, true, http.StatusForbidden, reasons.MsgEditingOff},
		{"files at the top of the home", "loose", apitest.AliceID, false, false, http.StatusUnprocessableEntity, reasons.MsgEditingNeedsFolder},
		{"code from another repository", "outside", apitest.AliceID, false, false, http.StatusUnprocessableEntity, reasons.MsgEditingOutsideCode},
		{"an app that uses the API as its owner", "api", apitest.AliceID, false, false, http.StatusUnprocessableEntity, reasons.MsgEditingAPIAccess},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := editFixture(t, tc.off, loose, outside, api)
			who := f.Session(tc.who)
			if tc.admin {
				who = f.Session(tc.who, "javo-admins")
			}
			w := f.Do("POST", "/api/workspaces/"+tc.app+"/editing?owner="+apitest.AliceID, "", who)
			if w.Code != tc.code || !strings.Contains(w.Body.String(), reasons.Msg(tc.want)) {
				t.Fatalf("%d %s, want %d %q", w.Code, w.Body, tc.code, reasons.Msg(tc.want))
			}
			if app := f.GetWorkspace(apitest.AliceID, tc.app); app.Source != nil && app.Source.Managed {
				t.Fatal("made editable")
			}
		})
	}
}

// A pod clones the live version with the app's clone token over the
// gateway; without that token, or with another app's, it gets nothing.
func TestPodClonesWithTheAppsToken(t *testing.T) {
	t.Parallel()
	f, _ := editFixture(t, false)
	if w := f.Do("POST", "/api/workspaces/report/editing", "", f.Session(apitest.AliceID)); w.Code != http.StatusOK {
		t.Fatalf("make editable: %d %s", w.Code, w.Body)
	}
	app := f.GetWorkspace(apitest.AliceID, "report")
	tok, _, err := f.Db.Repos().NewCloneToken(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The gateway tells its own host from the apps' by the Host header.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = apitest.Subdomains.UIHost
		f.Srv.ServeHTTP(w, r)
	}))
	defer srv.Close()
	dir := t.TempDir()
	clone := func(token string) error {
		u := strings.Replace(srv.URL, "http://", "http://clone:"+token+"@", 1) + "/api/repos/" + app.ID + ".git"
		cmd := exec.Command("git", "clone", "--branch", "live", u, filepath.Join(dir, token[:4]))
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "HOME="+dir)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Logf("git clone: %s", out)
		}
		return err
	}
	if err := clone(tok); err != nil {
		t.Fatalf("clone with the token: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, tok[:4], "app.py")); err != nil || string(got) != "print('hi')\n" {
		t.Fatalf("app.py %q %v", got, err)
	}
	if err := clone("wrong-token-0000"); err == nil {
		t.Fatal("cloned with a wrong token")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/repos/"+app.ID+".git/info/refs?service=git-receive-pack", nil)
	r.SetBasicAuth("clone", tok)
	f.Srv.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("push with the clone token: %d", w.Code)
	}
}

// An app whose code Tapas keeps takes no repository token: Tapas gives its
// pods their own.
func TestKeptAppTakesNoRepositoryToken(t *testing.T) {
	t.Parallel()
	f, _ := editFixture(t, false)
	f.WithSecretKeys()
	alice := f.Session(apitest.AliceID)
	f.CreateSecret(alice, "GH_TOKEN", apitest.TestRepoToken)
	if w := f.Do("POST", "/api/workspaces/report/editing", "", alice); w.Code != http.StatusOK {
		t.Fatalf("make editable: %d %s", w.Code, w.Body)
	}
	w := f.Do("PUT", "/api/workspaces/report/source/token", `{"secret":"GH_TOKEN"}`, alice)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgAlreadyEditable)) {
		t.Fatalf("token: %d %s", w.Code, w.Body)
	}
}

// A deleted app's repository is no longer served, whatever token its pods
// held.
func TestDeletedAppIsNotCloned(t *testing.T) {
	t.Parallel()
	f, _ := editFixture(t, false)
	if w := f.Do("POST", "/api/workspaces/report/editing", "", f.Session(apitest.AliceID)); w.Code != http.StatusOK {
		t.Fatalf("make editable: %d %s", w.Code, w.Body)
	}
	app := f.GetWorkspace(apitest.AliceID, "report")
	tok, _, err := f.Db.Repos().NewCloneToken(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if w := f.Do("DELETE", "/api/workspaces/report", "", f.Session(apitest.AliceID)); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/repos/"+app.ID+".git/info/refs?service=git-upload-pack", nil)
	r.Host = apitest.Subdomains.UIHost
	r.SetBasicAuth("clone", tok)
	f.Srv.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("clone of a deleted app: %d", w.Code)
	}
}

// Keeping an app's files in Tapas soon after the app started finds its
// owner's home still starting its file server: the request waits for it
// and copies the files, rather than answer an error the person can only
// retry.
func TestMakeEditableWaitsForTheHomeToOpen(t *testing.T) {
	t.Parallel()
	f, lister := editFixture(t, false)
	lister.Mu.Lock()
	lister.ReadyAt = time.Now().Add(1500 * time.Millisecond)
	lister.Mu.Unlock()
	w := f.Do("POST", "/api/workspaces/report/editing", "", f.Session(apitest.AliceID))
	if w.Code != http.StatusOK {
		t.Fatalf("make editable while the home opens: %d %s", w.Code, w.Body)
	}
	if app := f.GetWorkspace(apitest.AliceID, "report"); app.Source == nil || !app.Source.Managed {
		t.Fatalf("the app's code is not kept: %+v", app.Source)
	}
}

// A home that does not open within the wait answers 503 saying it is still
// starting, and keeps nothing.
func TestMakeEditableSaysTheHomeIsStillStarting(t *testing.T) {
	apps.SetHomeWait(t, 500*time.Millisecond)
	f, lister := editFixture(t, false)
	lister.Mu.Lock()
	lister.ReadyAt = time.Now().Add(time.Hour)
	lister.Mu.Unlock()
	w := f.Do("POST", "/api/workspaces/report/editing", "", f.Session(apitest.AliceID))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgEditingHomeStarting)) {
		t.Fatalf("a home that stays closed: %d %s", w.Code, w.Body)
	}
	if app := f.GetWorkspace(apitest.AliceID, "report"); app.Source != nil {
		t.Fatalf("kept anyway: %+v", app.Source)
	}
}
