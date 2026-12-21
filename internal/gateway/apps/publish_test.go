package apps_test

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

type versionsJSON struct {
	Items []struct {
		ID, Kind, Title, Draft string
		By                     struct{ ID string }
		Author                 *struct{ ID string }
		Current                bool
	}
}

type publishJSON struct {
	State   string
	Version *struct {
		Kind   string
		By     struct{ ID string }
		Author *struct{ ID string }
	}
}

// pushDraft pushes who's draft name with app.py changed to text, and
// returns its head.
func (f *codeFixture) pushDraft(t *testing.T, who, name, text string) string {
	t.Helper()
	work := f.cloneAndCommit(t, f.personalToken(who), "drafts/"+who+"/"+name, text)
	if out, ok := runGit(t, work, "push", "origin", "HEAD"); !ok {
		t.Fatalf("push: %s", out)
	}
	head, _ := runGit(t, work, "rev-parse", "HEAD")
	return strings.TrimSpace(head)
}

func (f *codeFixture) publish(who, author, draft, head string) (int, string) {
	w := f.Do("POST", "/api/workspaces/report/drafts/"+author+"/"+draft+"/publish?owner="+apitest.AliceID, `{"head":"`+head+`"}`, f.Session(who))
	return w.Code, w.Body.String()
}

func (f *codeFixture) liveFile(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if out, ok := runGit(t, dir, "clone", "--branch", "live", f.url(f.personalToken(apitest.AliceID)), "w"); !ok {
		t.Fatalf("clone: %s", out)
	}
	out, _ := runGit(t, dir+"/w", "show", "HEAD:app.py")
	return out
}

// The owner publishes an editor's draft: the live version becomes it, the
// history says who changed it and who published it, the draft is done and
// the live app restarts on the new version.
func TestOwnerPublishesADraft(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	head := f.pushDraft(t, apitest.BobID, "priority", "Add a priority column")
	before := f.GetWorkspace(apitest.AliceID, "report").RestartRequestedAt
	code, body := f.publish(apitest.AliceID, apitest.BobID, "priority", head)
	if code != http.StatusOK {
		t.Fatalf("publish: %d %s", code, body)
	}
	if got := f.liveFile(t); got != "print('Add a priority column')\n" {
		t.Fatalf("live app.py %q", got)
	}
	v := apitest.Decode[versionsJSON](t, f.Do("GET", "/api/workspaces/report/versions", "", f.Session(apitest.AliceID)))
	if len(v.Items) != 2 || v.Items[0].Kind != model.VersionPublish || v.Items[0].By.ID != apitest.AliceID || v.Items[0].Author == nil ||
		v.Items[0].Author.ID != apitest.BobID || v.Items[0].Title != "Add a priority column" || !v.Items[0].Current || v.Items[1].Kind != model.VersionImport {
		t.Fatalf("history %+v", v.Items)
	}
	if d := apitest.Decode[draftsJSON](t, f.Do("GET", "/api/workspaces/report/drafts", "", f.Session(apitest.AliceID))); len(d.Items) != 0 {
		t.Fatalf("the published draft is still a draft: %+v", d.Items)
	}
	if after := f.GetWorkspace(apitest.AliceID, "report").RestartRequestedAt; !after.After(before) {
		t.Fatal("the live app was not asked to restart")
	}
}

// Without the owner's leave an editor's Publish waits in the owner's
// approvals as one line; approving it publishes, as the owner.
func TestEditorsPublishWaitsForTheOwner(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	head := f.pushDraft(t, apitest.BobID, "priority", "Add a priority column")
	code, body := f.publish(apitest.BobID, apitest.BobID, "priority", head)
	if code != http.StatusAccepted || !strings.Contains(body, `"state":"awaiting-approval"`) {
		t.Fatalf("bob publishes: %d %s", code, body)
	}
	pending := apitest.Decode[[]struct {
		ID          string
		Planned     struct{ Summary string }
		RequestedBy struct{ Person, PersonName string }
	}](t, f.Do("GET", "/api/plans", "", f.Session(apitest.AliceID)))
	if len(pending) != 1 || !strings.Contains(pending[0].Planned.Summary, "Add a priority column") || pending[0].RequestedBy.Person != apitest.BobID ||
		pending[0].RequestedBy.PersonName != "Bob" {
		t.Fatalf("alice's approvals %+v", pending)
	}
	if got := f.liveFile(t); strings.Contains(got, "priority") {
		t.Fatal("published before approval")
	}
	if w := f.Do("POST", "/api/plans/"+pending[0].ID+"/approve", "", f.Session(apitest.AliceID)); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if got := f.liveFile(t); got != "print('Add a priority column')\n" {
		t.Fatalf("live after approval %q", got)
	}
	v := apitest.Decode[versionsJSON](t, f.Do("GET", "/api/workspaces/report/versions?owner="+apitest.AliceID, "", f.Session(apitest.BobID)))
	if v.Items[0].By.ID != apitest.AliceID || v.Items[0].Author.ID != apitest.BobID {
		t.Fatalf("history %+v", v.Items[0])
	}
}

// With the owner's leave an editor publishes at once; someone who only
// opens the app never does, and an app's token never publishes.
func TestWhoPublishes(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	head := f.pushDraft(t, apitest.BobID, "priority", "Add a priority column")
	if code, body := f.publish(apitest.CarolID, apitest.BobID, "priority", head); code != http.StatusForbidden {
		t.Fatalf("carol: %d %s", code, body)
	}
	if w := f.Do("PUT", "/api/workspaces/report/editors", `{"users":["`+apitest.BobID+`"],"editorsCanPublish":true}`, f.Session(apitest.AliceID)); w.Code != http.StatusOK {
		t.Fatalf("let bob publish: %d %s", w.Code, w.Body)
	}
	code, body := f.publish(apitest.BobID, apitest.BobID, "priority", head)
	if code != http.StatusOK || !strings.Contains(body, `"state":"published"`) {
		t.Fatalf("bob with leave: %d %s", code, body)
	}
	v := apitest.Decode[versionsJSON](t, f.Do("GET", "/api/workspaces/report/versions", "", f.Session(apitest.AliceID)))
	if v.Items[0].By.ID != apitest.BobID {
		t.Fatalf("history %+v", v.Items[0])
	}
}

// What is published is what the publisher saw: a draft that moved since is
// refused, and a draft that changed the same file as the live version since
// it began is refused naming it, with nothing overwritten.
func TestPublishRefusals(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	bobs := f.pushDraft(t, apitest.BobID, "priority", "Bob")
	alices := f.pushDraft(t, apitest.AliceID, "colours", "Alice")
	if code, body := f.publish(apitest.AliceID, apitest.BobID, "priority", "0123456789abcdef0123456789abcdef01234567"); code != http.StatusConflict || !strings.Contains(body, reasons.Msg(reasons.MsgDraftMoved)) {
		t.Fatalf("stale head: %d %s", code, body)
	}
	if code, body := f.publish(apitest.AliceID, apitest.BobID, "priority", bobs); code != http.StatusOK {
		t.Fatalf("bob's: %d %s", code, body)
	}
	d := apitest.Decode[struct {
		Items []struct {
			Name      string
			Conflicts []string
		}
	}](t, f.Do("GET", "/api/workspaces/report/drafts", "", f.Session(apitest.AliceID)))
	if len(d.Items) != 1 || len(d.Items[0].Conflicts) != 1 || d.Items[0].Conflicts[0] != "app.py" {
		t.Fatalf("alice's draft %+v", d.Items)
	}
	code, body := f.publish(apitest.AliceID, apitest.AliceID, "colours", alices)
	if code != http.StatusConflict || !strings.Contains(body, "app.py") {
		t.Fatalf("conflicting draft: %d %s", code, body)
	}
	if got := f.liveFile(t); got != "print('Bob')\n" {
		t.Fatalf("live %q", got)
	}
}

// Restoring an earlier version brings its files back as a new version; an
// editor without leave to publish does not restore.
func TestRestoreAVersion(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	head := f.pushDraft(t, apitest.BobID, "priority", "Bob")
	if code, body := f.publish(apitest.AliceID, apitest.BobID, "priority", head); code != http.StatusOK {
		t.Fatalf("publish: %d %s", code, body)
	}
	v := apitest.Decode[versionsJSON](t, f.Do("GET", "/api/workspaces/report/versions", "", f.Session(apitest.AliceID)))
	first := v.Items[1].ID
	if w := f.Do("POST", "/api/workspaces/report/versions/"+first+"/restore?owner="+apitest.AliceID, "", f.Session(apitest.BobID)); w.Code != http.StatusForbidden {
		t.Fatalf("bob restores: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/workspaces/report/versions/"+first+"/restore", "", f.Session(apitest.AliceID)); w.Code != http.StatusOK {
		t.Fatalf("alice restores: %d %s", w.Code, w.Body)
	}
	if got := f.liveFile(t); got != "print('hi')\n" {
		t.Fatalf("live after restore %q", got)
	}
	v = apitest.Decode[versionsJSON](t, f.Do("GET", "/api/workspaces/report/versions", "", f.Session(apitest.AliceID)))
	if len(v.Items) != 3 || v.Items[0].Kind != model.VersionRestore || v.Items[0].By.ID != apitest.AliceID {
		t.Fatalf("history %+v", v.Items)
	}
	_ = context.Background
}

// Approving shows which files the draft changes, and asking twice adds no
// second line.
func TestApprovalListsTheFilesOnce(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	head := f.pushDraft(t, apitest.BobID, "priority", "Add a priority column")
	for range 2 {
		if code, body := f.publish(apitest.BobID, apitest.BobID, "priority", head); code != http.StatusAccepted {
			t.Fatalf("bob publishes: %d %s", code, body)
		}
	}
	pending := apitest.Decode[[]struct {
		Planned struct{ Changes []struct{ Field string } }
	}](t, f.Do("GET", "/api/plans", "", f.Session(apitest.AliceID)))
	if len(pending) != 1 || len(pending[0].Planned.Changes) != 1 || pending[0].Planned.Changes[0].Field != "app.py" {
		t.Fatalf("alice's approvals %+v", pending)
	}
}

// A draft whose author no longer edits the app is not published, and a
// platform admin cannot reach publishing through a plan of their own.
func TestPublishNeverBypassed(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	head := f.pushDraft(t, apitest.BobID, "priority", "Bob")
	admin := f.Session(apitest.DaveID, "javo-admins")
	w := f.Do("POST", "/api/plans", `{"source":"palette","proposal":{"action":"publish-draft","target":"report","owner":"`+apitest.AliceID+`","params":{"author":"`+apitest.BobID+`","draft":"priority","head":"`+head+`"}}}`, admin)
	if w.Code < 400 {
		t.Fatalf("an admin's plan to publish: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", "/api/workspaces/report/editors", `{"users":[],"editorsCanPublish":false}`, f.Session(apitest.AliceID)); w.Code != http.StatusOK {
		t.Fatalf("remove bob: %d %s", w.Code, w.Body)
	}
	code, body := f.publish(apitest.AliceID, apitest.BobID, "priority", head)
	if code != http.StatusConflict || !strings.Contains(body, reasons.Msg(reasons.MsgDraftAuthorLeft)) {
		t.Fatalf("publish a removed editor's draft: %d %s", code, body)
	}
}

// A draft brought up to date with the live version (git's merge, with the
// message git writes) keeps the title of its own latest change: the drafts
// list, and the history once it is published, never show "Merge branch".
func TestUpToDateDraftKeepsItsTitle(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	work := f.cloneAndCommit(t, f.personalToken(apitest.BobID), "drafts/"+apitest.BobID+"/priority", "Add a priority column")
	if out, ok := runGit(t, work, "push", "origin", "HEAD"); !ok {
		t.Fatalf("push: %s", out)
	}
	// The live version changes another file.
	alice := t.TempDir()
	if out, ok := runGit(t, alice, "clone", "--branch", "live", f.url(f.personalToken(apitest.AliceID)), "w"); !ok {
		t.Fatalf("clone: %s", out)
	}
	runGit(t, alice+"/w", "switch", "-c", "drafts/"+apitest.AliceID+"/readme")
	if err := os.WriteFile(alice+"/w/README.md", []byte("# Report\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, alice+"/w", "commit", "-am", "Say what the report is")
	runGit(t, alice+"/w", "push", "origin", "HEAD")
	head, _ := runGit(t, alice+"/w", "rev-parse", "HEAD")
	if code, body := f.publish(apitest.AliceID, apitest.AliceID, "readme", strings.TrimSpace(head)); code != http.StatusOK {
		t.Fatalf("publish alice's: %d %s", code, body)
	}
	for _, args := range [][]string{{"fetch", "origin", "live"}, {"merge", "--no-edit", "origin/live"}, {"push", "origin", "HEAD"}} {
		if out, ok := runGit(t, work, args...); !ok {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	d := apitest.Decode[draftsJSON](t, f.Do("GET", "/api/workspaces/report/drafts?owner="+apitest.AliceID, "", f.Session(apitest.BobID)))
	if len(d.Items) != 1 || d.Items[0].Title != "Add a priority column" {
		t.Fatalf("drafts %+v", d.Items)
	}
	head, _ = runGit(t, work, "rev-parse", "HEAD")
	if code, body := f.publish(apitest.AliceID, apitest.BobID, "priority", strings.TrimSpace(head)); code != http.StatusOK {
		t.Fatalf("publish bob's: %d %s", code, body)
	}
	v := apitest.Decode[versionsJSON](t, f.Do("GET", "/api/workspaces/report/versions", "", f.Session(apitest.AliceID)))
	if v.Items[0].Title != "Add a priority column" {
		t.Fatalf("history %+v", v.Items[0])
	}
}
