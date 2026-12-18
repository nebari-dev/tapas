package apps_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

const collabPath = "/api/workspaces/site/collaborators"

type collaboratorsJSON struct {
	Enabled               bool
	Collaborators         []struct{ ID, DisplayName string }
	CollaboratorsMayMerge bool
	CanManage, CanMerge   bool
	Refusal               string
}

// collabFixture has alice's app "site" from a GitHub repository on a
// template that may be shared, bob and carol signed in, and collaboration on
// unless off is given.
func collabFixture(t *testing.T, off bool, extra ...any) *apitest.Fixture {
	t.Helper()
	site := apitest.RepoApp("site")
	site.Template = "streamlit"
	now := time.Now()
	return apitest.New(t, apitest.Options{
		Urls: apitest.SeparateHosts, Collaboration: !off,
		People: []apitest.TestPerson{apitest.SignedIn("alice", now), apitest.SignedIn("bob", now), apitest.SignedIn("carol", now)},
	}, append([]any{apitest.SharableTemplate(model.AccessPublic), site}, extra...)...)
}

func setCollaborators(f *apitest.Fixture, who string, users []string, merge bool) (int, string) {
	body := `{"users":[`
	for i, u := range users {
		if i > 0 {
			body += ","
		}
		body += `"` + u + `"`
	}
	body += `],"collaboratorsMayMerge":` + map[bool]string{true: "true", false: "false"}[merge] + `}`
	w := f.Do("PUT", collabPath+"?owner="+apitest.AliceID, body, f.Session(who))
	return w.Code, w.Body.String()
}

// The owner adds a collaborator, who then sees the collaboration, finds the
// app among those shared with them, and opens it; nobody else learns more.
func TestOwnerAddsACollaborator(t *testing.T) {
	t.Parallel()
	f := collabFixture(t, false)
	if code, body := setCollaborators(f, apitest.AliceID, []string{apitest.BobID}, false); code != http.StatusOK {
		t.Fatalf("alice adds bob: %d %s", code, body)
	}
	got := apitest.Decode[collaboratorsJSON](t, f.Do("GET", collabPath+"?owner="+apitest.AliceID, "", f.Session(apitest.BobID)))
	if !got.Enabled || len(got.Collaborators) != 1 || got.Collaborators[0].ID != apitest.BobID || got.CanManage || got.CanMerge {
		t.Fatalf("bob's view %+v", got)
	}
	shared := apitest.Decode[apitest.SharedJSON](t, f.Do("GET", "/api/shared", "", f.Session(apitest.BobID)))
	if len(shared.Items) != 1 || shared.Items[0].Name != "site" || shared.Items[0].Via != "collaborator" {
		t.Fatalf("bob's shared list %+v", shared.Items)
	}
	if w := f.Do("GET", collabPath+"?owner="+apitest.AliceID, "", f.Session(apitest.CarolID)); w.Code != http.StatusNotFound {
		t.Fatalf("carol, who cannot open the app: %d %s", w.Code, w.Body)
	}
	if got := apitest.Decode[collaboratorsJSON](t, f.Do("GET", collabPath, "", f.Session(apitest.AliceID))); !got.CanManage || !got.CanMerge {
		t.Fatalf("alice's view %+v", got)
	}
}

// A collaborator changes code, nothing else: not the collaborators, the
// sharing, the app's settings, nor its life.
func TestCollaboratorGetsNoneOfTheOwnersRights(t *testing.T) {
	t.Parallel()
	f := collabFixture(t, false)
	if code, body := setCollaborators(f, apitest.AliceID, []string{apitest.BobID}, true); code != http.StatusOK {
		t.Fatalf("alice adds bob: %d %s", code, body)
	}
	bob := f.Session(apitest.BobID)
	q := "?owner=" + apitest.AliceID
	if code, body := setCollaborators(f, apitest.BobID, []string{apitest.BobID, apitest.CarolID}, true); code != http.StatusForbidden || !strings.Contains(body, reasons.Msg(reasons.MsgCollaboratorsOwnerOnly)) {
		t.Fatalf("bob adds carol: %d %s", code, body)
	}
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/workspaces/site" + q, ""},
		{"POST", "/api/workspaces/site/stop" + q, ""},
		{"POST", "/api/workspaces/site/restart" + q, ""},
		{"DELETE", "/api/workspaces/site" + q, ""},
		{"PUT", "/api/workspaces/site/api-access" + q, `{"apiAccess":"ReadWrite"}`},
		{"PUT", "/api/workspaces/site/source/token" + q, `{"secret":"GH_TOKEN"}`},
	} {
		if w := f.Do(c.method, c.path, c.body, bob); w.Code != http.StatusNotFound {
			t.Errorf("bob %s %s: %d %s", c.method, c.path, w.Code, w.Body)
		}
	}
	if w := f.Do("PUT", "/api/workspaces/site/sharing"+q, `{"access":"Public","users":[],"groups":[]}`, bob); w.Code != http.StatusNotFound {
		t.Errorf("bob changes sharing: %d %s", w.Code, w.Body)
	}
	if app := f.GetWorkspace(apitest.AliceID, "site"); app.Paused || !app.DeletedAt.IsZero() || app.Sharing.Access != model.AccessPrivate || !slices.Equal(app.Collaborators, []string{apitest.BobID}) {
		t.Fatalf("bob changed the app: %+v", app)
	}
}

// A platform admin takes collaborators away and stops their merging, but
// adds nobody: letting more people in is the owner's alone, as with sharing.
func TestAdminRemovesButDoesNotAddCollaborators(t *testing.T) {
	t.Parallel()
	f := collabFixture(t, false)
	if code, body := setCollaborators(f, apitest.AliceID, []string{apitest.BobID}, true); code != http.StatusOK {
		t.Fatalf("alice adds bob: %d %s", code, body)
	}
	admin := f.Session(apitest.DaveID, "javo-admins")
	put := func(body string) (int, string) {
		w := f.Do("PUT", collabPath+"?owner="+apitest.AliceID, body, admin)
		return w.Code, w.Body.String()
	}
	if code, body := put(`{"users":["` + apitest.BobID + `","` + apitest.CarolID + `"],"collaboratorsMayMerge":true}`); code != http.StatusForbidden || !strings.Contains(body, reasons.Msg(reasons.MsgCollaboratorsAddOwner)) {
		t.Fatalf("admin adds carol: %d %s", code, body)
	}
	if code, body := put(`{"users":["` + apitest.BobID + `"],"collaboratorsMayMerge":false}`); code != http.StatusOK {
		t.Fatalf("admin stops merging: %d %s", code, body)
	}
	if code, body := put(`{"users":["` + apitest.BobID + `"],"collaboratorsMayMerge":true}`); code != http.StatusForbidden {
		t.Fatalf("admin lets collaborators merge: %d %s", code, body)
	}
	if code, body := put(`{"users":[],"collaboratorsMayMerge":false}`); code != http.StatusOK {
		t.Fatalf("admin removes bob: %d %s", code, body)
	}
	if app := f.GetWorkspace(apitest.AliceID, "site"); len(app.Collaborators) != 0 {
		t.Fatalf("collaborators %v", app.Collaborators)
	}
}

// Adding is refused, with the reason, for every app that cannot have
// collaborators, and while the platform has collaboration off.
func TestCollaboratorsRefusedWhereTheyCannotBe(t *testing.T) {
	t.Parallel()
	editor := gatewaytest.Template("vscode", "vscode")
	editor.Spec.MaxSharing, editor.Spec.FromRepo = model.AccessRestricted, model.FromRepoOptional
	home := gatewaytest.Workspace("home", apitest.AliceID, "Home")
	home.Template = "streamlit"
	code := apitest.RepoApp("code")
	code.Template = "vscode"
	gitlab := apitest.RepoApp("gitlab")
	gitlab.Template, gitlab.Source.URL = "streamlit", "https://gitlab.example.com/example-org/site"
	api := apitest.RepoApp("api")
	api.Template, api.APIAccess = "streamlit", model.APIAccessRead
	for _, tc := range []struct {
		name, app string
		off       bool
		want      reasons.MessageCode
	}{
		{"collaboration off", "site", true, reasons.MsgCollaborationOff},
		{"home folder app", "home", false, reasons.MsgCollaborationNeedsGitHub},
		{"repository not on GitHub", "gitlab", false, reasons.MsgCollaborationNeedsGitHub},
		{"code editor", "code", false, reasons.MsgCollaborationTemplate},
		{"API access", "api", false, reasons.MsgCollaborationAPIAccess},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := collabFixture(t, tc.off, editor, home, code, gitlab, api)
			w := f.Do("PUT", "/api/workspaces/"+tc.app+"/collaborators", `{"users":["`+apitest.BobID+`"],"collaboratorsMayMerge":false}`, f.Session(apitest.AliceID))
			if w.Code < 400 || w.Code >= 500 || !strings.Contains(w.Body.String(), reasons.Msg(tc.want)) {
				t.Fatalf("%d %s, want %q", w.Code, w.Body, reasons.Msg(tc.want))
			}
			if app := f.GetWorkspace(apitest.AliceID, tc.app); len(app.Collaborators) != 0 {
				t.Fatalf("collaborators %v", app.Collaborators)
			}
		})
	}
}

// Who works on an app is the owner's choice in person: an app's own token
// (a coding agent's, trusted or not) changes nobody, and an unknown person
// or the owner is never added.
func TestCollaboratorsAreSetByThePersonOnly(t *testing.T) {
	t.Parallel()
	agent := gatewaytest.Workspace("agent", apitest.AliceID, "Agent")
	agent.Template = "agent"
	f := collabFixture(t, false, apitest.AgentTemplate(), agent)
	tok := f.AppToken(f.GetWorkspace(apitest.AliceID, "agent"), token.ScopeReadWrite)
	if w := f.Bearer("PUT", collabPath, `{"users":["`+apitest.BobID+`"],"collaboratorsMayMerge":false}`, tok, nil); w.Code != http.StatusForbidden {
		t.Fatalf("an app's token: %d %s", w.Code, w.Body)
	}
	if code, body := setCollaborators(f, apitest.AliceID, []string{"nobody-1a2b3c4d"}, false); code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown person: %d %s", code, body)
	}
	if code, body := setCollaborators(f, apitest.AliceID, []string{apitest.AliceID}, false); code != http.StatusUnprocessableEntity || !strings.Contains(body, reasons.Msg(reasons.MsgCollaboratorIsOwner)) {
		t.Fatalf("the owner: %d %s", code, body)
	}
}

// An app with collaborators never gets API access: their code would call
// the API as the owner.
func TestNoAPIAccessWhileCollaborating(t *testing.T) {
	t.Parallel()
	f := collabFixture(t, false)
	if code, body := setCollaborators(f, apitest.AliceID, []string{apitest.BobID}, false); code != http.StatusOK {
		t.Fatalf("alice adds bob: %d %s", code, body)
	}
	w := f.Do("PUT", "/api/workspaces/site/api-access", `{"apiAccess":"Read"}`, f.Session(apitest.AliceID))
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgCollaborationAPIAccess)) {
		t.Fatalf("raise API access: %d %s", w.Code, w.Body)
	}
}
