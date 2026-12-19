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

const collabPath = "/api/workspaces/site/editors"

type editorsJSON struct {
	Enabled               bool
	Editors               []struct{ ID, DisplayName string }
	EditorsCanPublish     bool
	CanManage, CanPublish bool
	Refusal               string
}

// collabFixture has alice's app "site" from a GitHub repository on a
// template that may be shared, bob and carol signed in, and editing on
// unless off is given.
func collabFixture(t *testing.T, off bool, extra ...any) *apitest.Fixture {
	t.Helper()
	site := keptApp("site")
	site.Template = "streamlit"
	now := time.Now()
	return apitest.New(t, apitest.Options{
		Urls: apitest.Subdomains, Editing: !off,
		People: []apitest.TestPerson{apitest.SignedIn("alice", now), apitest.SignedIn("bob", now), apitest.SignedIn("carol", now)},
	}, append([]any{apitest.SharableTemplate(model.AccessPublic), site}, extra...)...)
}

func setEditors(f *apitest.Fixture, who string, users []string, publish bool) (int, string) {
	body := `{"users":[`
	for i, u := range users {
		if i > 0 {
			body += ","
		}
		body += `"` + u + `"`
	}
	body += `],"editorsCanPublish":` + map[bool]string{true: "true", false: "false"}[publish] + `}`
	w := f.Do("PUT", collabPath+"?owner="+apitest.AliceID, body, f.Session(who))
	return w.Code, w.Body.String()
}

// The owner adds an editor, who then sees the editing, finds the
// app among those shared with them, and opens it; nobody else learns more.
func TestOwnerAddsAEditor(t *testing.T) {
	t.Parallel()
	f := collabFixture(t, false)
	if code, body := setEditors(f, apitest.AliceID, []string{apitest.BobID}, false); code != http.StatusOK {
		t.Fatalf("alice adds bob: %d %s", code, body)
	}
	got := apitest.Decode[editorsJSON](t, f.Do("GET", collabPath+"?owner="+apitest.AliceID, "", f.Session(apitest.BobID)))
	if !got.Enabled || len(got.Editors) != 1 || got.Editors[0].ID != apitest.BobID || got.CanManage || got.CanPublish {
		t.Fatalf("bob's view %+v", got)
	}
	// Editors see each other by name, not by email.
	if raw := f.Do("GET", collabPath+"?owner="+apitest.AliceID, "", f.Session(apitest.BobID)).Body.String(); strings.Contains(raw, "@example.com") {
		t.Fatalf("bob sees an email: %s", raw)
	}
	shared := apitest.Decode[apitest.SharedJSON](t, f.Do("GET", "/api/shared", "", f.Session(apitest.BobID)))
	if len(shared.Items) != 1 || shared.Items[0].Name != "site" || shared.Items[0].Via != "editor" {
		t.Fatalf("bob's shared list %+v", shared.Items)
	}
	if w := f.Do("GET", collabPath+"?owner="+apitest.AliceID, "", f.Session(apitest.CarolID)); w.Code != http.StatusNotFound {
		t.Fatalf("carol, who cannot open the app: %d %s", w.Code, w.Body)
	}
	if got := apitest.Decode[editorsJSON](t, f.Do("GET", collabPath, "", f.Session(apitest.AliceID))); !got.CanManage || !got.CanPublish {
		t.Fatalf("alice's view %+v", got)
	}
}

// An editor changes code, nothing else: not the editors, the
// sharing, the app's settings, nor its life.
func TestEditorGetsNoneOfTheOwnersRights(t *testing.T) {
	t.Parallel()
	f := collabFixture(t, false)
	if code, body := setEditors(f, apitest.AliceID, []string{apitest.BobID}, true); code != http.StatusOK {
		t.Fatalf("alice adds bob: %d %s", code, body)
	}
	bob := f.Session(apitest.BobID)
	q := "?owner=" + apitest.AliceID
	if code, body := setEditors(f, apitest.BobID, []string{apitest.BobID, apitest.CarolID}, true); code != http.StatusForbidden || !strings.Contains(body, reasons.Msg(reasons.MsgEditorsOwnerOnly)) {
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
	if app := f.GetWorkspace(apitest.AliceID, "site"); app.Paused || !app.DeletedAt.IsZero() || app.Sharing.Access != model.AccessPrivate || !slices.Equal(app.Editors, []string{apitest.BobID}) {
		t.Fatalf("bob changed the app: %+v", app)
	}
}

// A platform admin takes editors away and stops their publishing, but
// adds nobody: letting more people in is the owner's alone, as with sharing.
func TestAdminRemovesButDoesNotAddEditors(t *testing.T) {
	t.Parallel()
	f := collabFixture(t, false)
	if code, body := setEditors(f, apitest.AliceID, []string{apitest.BobID}, true); code != http.StatusOK {
		t.Fatalf("alice adds bob: %d %s", code, body)
	}
	admin := f.Session(apitest.DaveID, "javo-admins")
	put := func(body string) (int, string) {
		w := f.Do("PUT", collabPath+"?owner="+apitest.AliceID, body, admin)
		return w.Code, w.Body.String()
	}
	if code, body := put(`{"users":["` + apitest.BobID + `","` + apitest.CarolID + `"],"editorsCanPublish":true}`); code != http.StatusForbidden || !strings.Contains(body, reasons.Msg(reasons.MsgEditorsAddOwner)) {
		t.Fatalf("admin adds carol: %d %s", code, body)
	}
	if code, body := put(`{"users":["` + apitest.BobID + `"],"editorsCanPublish":false}`); code != http.StatusOK {
		t.Fatalf("admin stops publishing: %d %s", code, body)
	}
	if code, body := put(`{"users":["` + apitest.BobID + `"],"editorsCanPublish":true}`); code != http.StatusForbidden {
		t.Fatalf("admin lets editors publish: %d %s", code, body)
	}
	if code, body := put(`{"users":[],"editorsCanPublish":false}`); code != http.StatusOK {
		t.Fatalf("admin removes bob: %d %s", code, body)
	}
	if app := f.GetWorkspace(apitest.AliceID, "site"); len(app.Editors) != 0 {
		t.Fatalf("editors %v", app.Editors)
	}
}

// Adding is refused, with the reason, for every app that cannot have
// editors, and while the platform has editing off.
func TestEditorsRefusedWhereTheyCannotBe(t *testing.T) {
	t.Parallel()
	editor := gatewaytest.Template("vscode", "vscode")
	editor.Spec.MaxSharing, editor.Spec.FromRepo = model.AccessRestricted, model.FromRepoOptional
	home := gatewaytest.Workspace("home", apitest.AliceID, "Home")
	home.Template = "streamlit"
	code := keptApp("code")
	code.Template = "vscode"
	gitlab := apitest.RepoApp("gitlab")
	gitlab.Template = "streamlit"
	api := keptApp("api")
	api.Template, api.APIAccess = "streamlit", model.APIAccessRead
	nebiTpl := apitest.SharableTemplate(model.AccessPublic)
	nebiTpl.Name, nebiTpl.Spec.NebiToken = "nebi-app", true
	nebi := keptApp("nebi")
	nebi.Template = "nebi-app"
	for _, tc := range []struct {
		name, app string
		off       bool
		want      reasons.MessageCode
	}{
		{"editing off", "site", true, reasons.MsgEditingOff},
		{"home folder app", "home", false, reasons.MsgEditingNeedsTapasCode},
		{"code in an outside repository", "gitlab", false, reasons.MsgEditingNeedsTapasCode},
		{"code editor", "code", false, reasons.MsgEditingTemplate},
		{"API access", "api", false, reasons.MsgEditingAPIAccess},
		{"Nebi sign-in", "nebi", false, reasons.MsgEditingNebi},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := collabFixture(t, tc.off, editor, home, code, gitlab, api, nebiTpl, nebi)
			w := f.Do("PUT", "/api/workspaces/"+tc.app+"/editors", `{"users":["`+apitest.BobID+`"],"editorsCanPublish":false}`, f.Session(apitest.AliceID))
			if w.Code < 400 || w.Code >= 500 || !strings.Contains(w.Body.String(), reasons.Msg(tc.want)) {
				t.Fatalf("%d %s, want %q", w.Code, w.Body, reasons.Msg(tc.want))
			}
			if app := f.GetWorkspace(apitest.AliceID, tc.app); len(app.Editors) != 0 {
				t.Fatalf("editors %v", app.Editors)
			}
		})
	}
}

// Who works on an app is the owner's choice in person: an app's own token
// (a coding agent's, trusted or not) changes nobody, and an unknown person
// or the owner is never added.
func TestEditorsAreSetByThePersonOnly(t *testing.T) {
	t.Parallel()
	agent := gatewaytest.Workspace("agent", apitest.AliceID, "Agent")
	agent.Template = "agent"
	f := collabFixture(t, false, apitest.AgentTemplate(), agent)
	tok := f.AppToken(f.GetWorkspace(apitest.AliceID, "agent"), token.ScopeReadWrite)
	if w := f.Bearer("PUT", collabPath, `{"users":["`+apitest.BobID+`"],"editorsCanPublish":false}`, tok, nil); w.Code != http.StatusForbidden {
		t.Fatalf("an app's token: %d %s", w.Code, w.Body)
	}
	if code, body := setEditors(f, apitest.AliceID, []string{"nobody-1a2b3c4d"}, false); code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown person: %d %s", code, body)
	}
	if code, body := setEditors(f, apitest.AliceID, []string{apitest.AliceID}, false); code != http.StatusUnprocessableEntity || !strings.Contains(body, reasons.Msg(reasons.MsgEditorIsOwner)) {
		t.Fatalf("the owner: %d %s", code, body)
	}
}

// An app with editors never gets API access: their code would call
// the API as the owner.
func TestNoAPIAccessWhileCollaborating(t *testing.T) {
	t.Parallel()
	f := collabFixture(t, false)
	if code, body := setEditors(f, apitest.AliceID, []string{apitest.BobID}, false); code != http.StatusOK {
		t.Fatalf("alice adds bob: %d %s", code, body)
	}
	w := f.Do("PUT", "/api/workspaces/site/api-access", `{"apiAccess":"Read"}`, f.Session(apitest.AliceID))
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgEditingAPIAccess)) {
		t.Fatalf("raise API access: %d %s", w.Code, w.Body)
	}
}

// Where apps share an origin (path mode here), an app's page could act as
// whoever opens it, so no app takes editors.
func TestEditorsNeedAnOriginPerApp(t *testing.T) {
	t.Parallel()
	site := keptApp("site")
	site.Template = "streamlit"
	now := time.Now()
	f := apitest.New(t, apitest.Options{
		Urls: apitest.SeparateHosts, Editing: true,
		People: []apitest.TestPerson{apitest.SignedIn("alice", now), apitest.SignedIn("bob", now)},
	}, apitest.SharableTemplate(model.AccessPublic), site)
	code, body := setEditors(f, apitest.AliceID, []string{apitest.BobID}, false)
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, reasons.Msg(reasons.MsgEditingOwnOrigin)) {
		t.Fatalf("path mode: %d %s", code, body)
	}
}

// keptApp is alice's app short whose code Tapas keeps.
func keptApp(short string) *model.App {
	app := gatewaytest.Workspace(short, apitest.AliceID, short)
	app.File = "app.py"
	app.Source = &model.Source{Managed: true}
	return app
}
