package apps_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

const changesPath = "/api/workspaces/site/changes?owner="

type changeJSON struct {
	ID, Branch, Title, State, PullURL string
	PullNumber                        int32
	Author                            struct{ ID, DisplayName string }
}

// withBob is collabFixture with bob added as a collaborator by alice, and
// carol able to open the app (shared with her by name).
func withBob(t *testing.T, extra ...any) *apitest.Fixture {
	t.Helper()
	f := collabFixture(t, false, extra...)
	if w := f.Do("PUT", "/api/workspaces/site/sharing", `{"access":"Restricted","users":["`+apitest.CarolID+`"],"groups":[]}`, f.Session(apitest.AliceID)); w.Code != http.StatusOK {
		t.Fatalf("share with carol: %d %s", w.Code, w.Body)
	}
	if code, body := setCollaborators(f, apitest.AliceID, []string{apitest.BobID}, false); code != http.StatusOK {
		t.Fatalf("alice adds bob: %d %s", code, body)
	}
	return f
}

// A collaborator proposes a change from a branch: it is stored with them as
// its author and listed for the owner, waiting for its pull request.
func TestCollaboratorProposesAChange(t *testing.T) {
	t.Parallel()
	f := withBob(t)
	w := f.Do("POST", changesPath+apitest.AliceID, `{"branch":"bob/dark","title":"Dark mode","body":"Adds a dark theme."}`, f.Session(apitest.BobID))
	if w.Code != http.StatusAccepted {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	got := apitest.Decode[changeJSON](t, w)
	if got.State != model.ChangeRequested || got.Branch != "bob/dark" || got.Author.ID != apitest.BobID || got.Author.DisplayName == "" {
		t.Fatalf("change %+v", got)
	}
	list := apitest.Decode[struct{ Items []changeJSON }](t, f.Do("GET", "/api/workspaces/site/changes", "", f.Session(apitest.AliceID)))
	if len(list.Items) != 1 || list.Items[0].ID != got.ID || list.Items[0].Author.ID != apitest.BobID {
		t.Fatalf("alice's list %+v", list.Items)
	}
	// bob learns what to clone, which he cannot read on the app itself.
	repo := apitest.Decode[struct {
		Repository struct{ URL, Ref, File string }
	}](t, f.Do("GET", changesPath+apitest.AliceID, "", f.Session(apitest.BobID))).Repository
	if repo.URL != "https://github.com/example-org/site" || repo.Ref != "main" || repo.File != "app.py" {
		t.Fatalf("repository %+v", repo)
	}
	// One live change per branch.
	if w := f.Do("POST", changesPath+apitest.AliceID, `{"branch":"bob/dark","title":"Again"}`, f.Session(apitest.BobID)); w.Code != http.StatusConflict {
		t.Fatalf("same branch: %d %s", w.Code, w.Body)
	}
}

// Only the owner and collaborators propose or see changes; someone the app
// is shared with is told so, anyone else learns nothing.
func TestOnlyTheTeamProposesChanges(t *testing.T) {
	t.Parallel()
	f := withBob(t)
	body := `{"branch":"fix","title":"Fix"}`
	w := f.Do("POST", changesPath+apitest.AliceID, body, f.Session(apitest.CarolID))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgCollaboratorsOnly)) {
		t.Fatalf("carol: %d %s", w.Code, w.Body)
	}
	if w := f.Do("GET", changesPath+apitest.AliceID, "", f.Session(apitest.CarolID)); w.Code != http.StatusForbidden {
		t.Fatalf("carol reads: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", changesPath+apitest.AliceID, body, f.Session(apitest.DaveID)); w.Code != http.StatusNotFound {
		t.Fatalf("dave: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", changesPath+apitest.AliceID, body, f.Session(apitest.AliceID)); w.Code != http.StatusAccepted {
		t.Fatalf("the owner: %d %s", w.Code, w.Body)
	}
}

// A branch git refuses, the branch the app runs from, and a missing title
// are refused, as is any change while the platform has collaboration off.
func TestChangeRefusals(t *testing.T) {
	t.Parallel()
	f := withBob(t)
	bob := f.Session(apitest.BobID)
	for _, body := range []string{`{"branch":"-x","title":"Fix"}`, `{"branch":"main","title":"Fix"}`, `{"branch":"fix","title":" "}`} {
		if w := f.Do("POST", changesPath+apitest.AliceID, body, bob); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	off := collabFixture(t, true)
	if w := off.Do("POST", "/api/workspaces/site/changes", `{"branch":"fix","title":"Fix"}`, off.Session(apitest.AliceID)); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgCollaborationOff)) {
		t.Fatalf("collaboration off: %d %s", w.Code, w.Body)
	}
}

// A collaborator's own coding agent proposes the change it pushed, as them;
// carol's agent cannot, for an app she only opens.
func TestCollaboratorsAgentProposesAChange(t *testing.T) {
	t.Parallel()
	bobsAgent := gatewaytest.Workspace("coder", apitest.BobID, "Coder")
	bobsAgent.Template = "coder"
	carolsAgent := gatewaytest.Workspace("coder", apitest.CarolID, "Coder")
	carolsAgent.Template = "coder"
	f := withBob(t, apitest.CodingAgentTemplate(), bobsAgent, carolsAgent)
	agentToken := func(app *model.App) string {
		tok, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, token.Token{
			Name: "coder", Owner: app.Owner, Scope: token.ScopeReadWrite,
			App: &token.App{Namespace: app.Namespace, Name: app.ObjectName(), Short: "coder"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	body := `{"branch":"bob/agent","title":"From the agent"}`
	w := f.Bearer("POST", changesPath+apitest.AliceID, body, agentToken(bobsAgent), nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("bob's agent: %d %s", w.Code, w.Body)
	}
	if got := apitest.Decode[changeJSON](t, w); got.Author.ID != apitest.BobID {
		t.Fatalf("author %+v", got.Author)
	}
	if w := f.Bearer("POST", changesPath+apitest.AliceID, `{"branch":"carol/x","title":"X"}`, agentToken(carolsAgent), nil); w.Code != http.StatusForbidden {
		t.Fatalf("carol's agent: %d %s", w.Code, w.Body)
	}
}
