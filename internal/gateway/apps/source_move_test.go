package apps_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// homeApp is alice's streamlit app that runs agents/report/app.py from her home.
func homeApp() *model.App {
	app := gatewaytest.Workspace("report", apitest.AliceID, "Report")
	app.File = "agents/report/app.py"
	return app
}

const moveBody = `{"url":"https://github.com/example-org/report","ref":"main"}`

// An app that runs from the home folder moves to a repository the owner
// pushed its folder to: it then runs from a clone, the file it opens is the
// same file name at the top of the repository unless another is named, and
// everything else stays.
func TestHomeAppMovesToARepository(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{}, append(apitest.RepoTemplates(), homeApp())...)
	alice := f.Session(apitest.AliceID)
	w := f.Do("PUT", "/api/workspaces/report/source", moveBody, alice)
	if w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body)
	}
	got := apitest.Decode[apitest.RepoWorkspaceJSON](t, w)
	if got.Source == nil || got.Source.URL != "https://github.com/example-org/report" || got.Source.Ref != "main" || got.File != "app.py" {
		t.Fatalf("view %+v source %+v", got.WorkspaceJSON, got.Source)
	}
	app := f.GetWorkspace(apitest.AliceID, "report")
	if app.Source == nil || app.File != "app.py" || app.DisplayName != "Report" || app.Template != "streamlit" {
		t.Fatalf("stored %+v", app)
	}
	// A second move is not a move: the repository is set when it is made.
	if w := f.Do("PUT", "/api/workspaces/report/source", moveBody, alice); w.Code != http.StatusConflict || !containsMsg(w.Body.String(), reasons.MsgAlreadyFromRepo) {
		t.Fatalf("second move: %d %s", w.Code, w.Body)
	}
}

// The file may be named, inside the repository's folder.
func TestMoveNamesTheFileAndFolder(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{}, append(apitest.RepoTemplates(), homeApp())...)
	w := f.Do("PUT", "/api/workspaces/report/source", `{"url":"https://github.com/example-org/mono","path":"apps/report","file":"main.py"}`, f.Session(apitest.AliceID))
	if w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body)
	}
	if app := f.GetWorkspace(apitest.AliceID, "report"); app.Source.Path != "apps/report" || app.File != "main.py" {
		t.Fatalf("stored source %+v file %q", app.Source, app.File)
	}
	if w := f.Do("PUT", "/api/workspaces/report/source", moveBody, f.Session(apitest.AliceID)); w.Code != http.StatusConflict {
		t.Fatalf("again: %d", w.Code)
	}
}

// What a create from a repository refuses, a move refuses, and nothing is
// stored: a template that takes no repository, a bad address, a file of the
// wrong kind, someone else's app.
func TestMoveRefusals(t *testing.T) {
	t.Parallel()
	lab := gatewaytest.Workspace("lab", apitest.AliceID, "Lab")
	lab.Template = "lab"
	for _, tc := range []struct {
		name, app, body, who string
		code                 int
	}{
		{"template without repositories", "lab", moveBody, apitest.AliceID, http.StatusUnprocessableEntity},
		{"address with a password", "report", `{"url":"https://user:pw@github.com/example-org/report"}`, apitest.AliceID, http.StatusUnprocessableEntity},
		{"file the template does not open", "report", `{"url":"https://github.com/example-org/report","file":"notes.txt"}`, apitest.AliceID, http.StatusUnprocessableEntity},
		{"file stepping out of the folder", "report", `{"url":"https://github.com/example-org/report","file":"../app.py"}`, apitest.AliceID, http.StatusUnprocessableEntity},
		{"someone else's app", "report", moveBody, apitest.BobID, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := apitest.New(t, apitest.Options{}, append(apitest.RepoTemplates(), homeApp(), lab)...)
			q := ""
			if tc.who != apitest.AliceID {
				q = "?owner=" + apitest.AliceID
			}
			if w := f.Do("PUT", "/api/workspaces/"+tc.app+"/source"+q, tc.body, f.Session(tc.who)); w.Code != tc.code {
				t.Fatalf("%d %s, want %d", w.Code, w.Body, tc.code)
			}
			if app := f.GetWorkspace(apitest.AliceID, tc.app); app.Source != nil {
				t.Fatalf("stored a source: %+v", app.Source)
			}
		})
	}
}

// A private repository's token comes from one of the owner's secrets, as at
// create.
func TestMoveTakesTheTokenFromASecret(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{}, append(apitest.RepoTemplates(), homeApp())...)
	f.WithSecretKeys()
	alice := f.Session(apitest.AliceID)
	f.CreateSecret(alice, "GH_TOKEN", apitest.TestRepoToken)
	w := f.Do("PUT", "/api/workspaces/report/source", `{"url":"`+apitest.PrivateRepo+`","tokenSecret":"GH_TOKEN"}`, alice)
	if w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body)
	}
	if got := apitest.Decode[apitest.RepoWorkspaceJSON](t, w); got.Source == nil || got.Source.TokenSecret != "GH_TOKEN" || !got.Source.HasToken {
		t.Fatalf("source %+v", got.Source)
	}
	app := f.GetWorkspace(apitest.AliceID, "report")
	if name, err := f.Db.Secrets().GitTokenSecret(context.Background(), app.ID); err != nil || name != "GH_TOKEN" {
		t.Fatalf("token secret %q %v", name, err)
	}
}

func containsMsg(body string, code reasons.MessageCode) bool {
	return strings.Contains(body, reasons.Msg(code))
}

// What an app runs from is its owner's to change: a platform admin, who
// manages every app, still cannot point someone's app at other code.
func TestAdminCannotMoveSomeoneElsesApp(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{}, append(apitest.RepoTemplates(), homeApp())...)
	w := f.Do("PUT", "/api/workspaces/report/source?owner="+apitest.AliceID, moveBody, f.Session(apitest.DaveID, "javo-admins"))
	if w.Code != http.StatusForbidden || !containsMsg(w.Body.String(), reasons.MsgRewriteOwnerOnly) {
		t.Fatalf("admin: %d %s", w.Code, w.Body)
	}
	if app := f.GetWorkspace(apitest.AliceID, "report"); app.Source != nil {
		t.Fatalf("moved: %+v", app.Source)
	}
}
