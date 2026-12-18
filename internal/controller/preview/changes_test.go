package preview

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/nebari-dev/javo/internal/ext/codehost"
	"github.com/nebari-dev/javo/internal/model"
)

// openingHost is fakeHost that also opens pull requests, numbering them from
// 100 and listing each as open afterwards.
type openingHost struct {
	*fakeHost
	opened  []codehost.NewPull
	tokens  []string
	refuse  error
	created int32
}

func (h *openingHost) OpenPull(_ context.Context, _, token string, p codehost.NewPull) (codehost.PullRequest, error) {
	h.opened = append(h.opened, p)
	h.tokens = append(h.tokens, token)
	if h.refuse != nil {
		return codehost.PullRequest{}, h.refuse
	}
	h.created++
	pull := pr(100+h.created, fmt.Sprintf("head%d", h.created))
	h.fakeHost.set(append(h.fakeHost.pulls, pull)...)
	return pull, nil
}

// collabFixture is newFixture with a host that opens pull requests and bob
// as a collaborator on the app.
func collabFixture(t *testing.T, previews model.Previews) (*fixture, *openingHost) {
	t.Helper()
	f := newFixture(t, previews)
	host := &openingHost{fakeHost: f.host}
	f.rec.Hosts = []codehost.Host{host}
	app, err := f.db.Apps().SetCollaborators(bg, alice, f.app.ID, f.app.Version, []string{"bob"}, false)
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	return f, host
}

func (f *fixture) request(author, branch string) model.AppChange {
	f.t.Helper()
	c, err := f.db.AppChanges().Request(bg, model.Actor{Person: author}, f.app, branch, "Change on "+branch, "")
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *fixture) change(id string) model.AppChange {
	f.t.Helper()
	c, err := f.db.AppChanges().Get(bg, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

// A requested change gets its pull request from the branch into the one
// the app runs from, even with previews off, and is recorded as open.
func TestRequestedChangeGetsItsPullRequest(t *testing.T) {
	f, host := collabFixture(t, model.Previews{})
	c := f.request("bob", "bob/dark")
	f.sync()
	if len(host.opened) != 1 || host.opened[0].Head != "bob/dark" || host.opened[0].Base != "main" || host.opened[0].Title != "Change on bob/dark" {
		t.Fatalf("opened %+v", host.opened)
	}
	if got := f.change(c.ID); got.State != model.ChangeOpen || got.PullNumber != 101 || got.HeadSHA != "head1" {
		t.Fatalf("change %+v", got)
	}
	f.sync()
	if len(host.opened) != 1 {
		t.Fatalf("opened again: %+v", host.opened)
	}
}

// The code host's refusal fails the change with its words; so does a
// change whose author is no longer the owner or a collaborator.
func TestChangeFailsWhenItCannotBeOpened(t *testing.T) {
	f, host := collabFixture(t, model.Previews{})
	host.refuse = fmt.Errorf("%w: head is invalid", codehost.ErrRefused)
	c := f.request("bob", "nope")
	f.sync()
	if got := f.change(c.ID); got.State != model.ChangeFailed || got.Message == "" {
		t.Fatalf("refused change %+v", got)
	}

	host.refuse = nil
	gone := f.request("carol", "carol/fix")
	f.sync()
	if got := f.change(gone.ID); got.State != model.ChangeFailed || len(host.opened) != 1 {
		t.Fatalf("change of someone who is not a collaborator %+v, opened %+v", got, host.opened)
	}
}

// A transient failure (the host down) leaves the change requested, for the
// next look.
func TestChangeWaitsOutATransientFailure(t *testing.T) {
	f, host := collabFixture(t, model.Previews{})
	host.refuse = errors.New("connection reset")
	c := f.request("bob", "bob/x")
	if _, err := f.rec.Reconcile(bg, requestFor(f.app.ID)); err == nil {
		t.Fatal("no error for a transient failure")
	}
	if got := f.change(c.ID); got.State != model.ChangeRequested {
		t.Fatalf("change %+v", got)
	}
}

// The preview of a collaborator's change runs as that collaborator, opens
// for nobody else by sharing, and keeps no preview made before as the owner.
func TestCollaboratorsPreviewRunsAsThem(t *testing.T) {
	f, _ := collabFixture(t, model.Previews{Enabled: true, Max: 3})
	if _, err := f.db.Apps().UpdateSpec(bg, alice, f.app.ID, f.app.Version, func(a *model.App) error {
		a.Sharing = model.Sharing{Access: model.AccessSignedIn}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.app, _ = f.db.Apps().Get(bg, f.app.ID)
	f.host.set(pr(5, "five"))
	f.sync()
	if kid := f.children()[5]; kid.Owner != "alice" {
		t.Fatalf("an ordinary pull request's preview runs as %q", kid.Owner)
	}

	c := f.request("bob", "bob/dark")
	f.later()
	f.sync() // opens pull request 101 and replaces nothing yet
	f.later()
	f.sync()
	kid := f.children()[101]
	if c = f.change(c.ID); c.PullNumber != 101 || kid.Owner != "bob" || kid.Sharing.Access != model.AccessPrivate || kid.Namespace != f.app.Namespace {
		t.Fatalf("change %+v preview owner %q sharing %+v ns %q", c, kid.Owner, kid.Sharing, kid.Namespace)
	}
	if kid := f.children()[5]; kid.Owner != "alice" {
		t.Fatalf("pull request 5's preview runs as %q", kid.Owner)
	}
}

func requestFor(id string) reconcile.Request {
	return reconcile.Request{NamespacedName: types.NamespacedName{Name: id}}
}

// mergingHost is openingHost that also merges, or refuses to.
type mergingHost struct {
	*openingHost
	merged []string
	refuse error
}

func (h *mergingHost) MergePull(_ context.Context, _, token string, number int32, head, title string) (string, error) {
	if h.refuse != nil {
		return "", h.refuse
	}
	h.merged = append(h.merged, fmt.Sprintf("%d@%s %q token=%s", number, head, title, token))
	return "merge" + head, nil
}

// openedChange is bob's change, opened by the reconciler as pull request
// 101 at head1, with a host that merges.
func openedChange(t *testing.T, mayMerge bool) (*fixture, *mergingHost, model.AppChange) {
	t.Helper()
	f, opening := collabFixture(t, model.Previews{})
	host := &mergingHost{openingHost: opening}
	f.rec.Hosts = []codehost.Host{host}
	if mayMerge {
		app, err := f.db.Apps().SetCollaborators(bg, alice, f.app.ID, f.app.Version, []string{"bob"}, true)
		if err != nil {
			t.Fatal(err)
		}
		f.app = app
	}
	c := f.request("bob", "bob/dark")
	f.sync()
	return f, host, f.change(c.ID)
}

// A merge someone allowed asked for is made at the head they saw, with the
// change's title, and the live app restarts on the merged code.
func TestRequestedMergeIsMadeAndTheAppRedeploys(t *testing.T) {
	f, host, c := openedChange(t, false)
	if err := f.db.AppChanges().RequestMerge(bg, alice, c.ID, "owner", "head1"); err != nil {
		t.Fatal(err)
	}
	before, _ := f.db.Apps().Get(bg, f.app.ID)
	f.sync()
	if len(host.merged) != 1 || host.merged[0] != `101@head1 "Change on bob/dark (#101)" token=` {
		t.Fatalf("merged %v", host.merged)
	}
	if got := f.change(c.ID); got.State != model.ChangeMerged || got.MergedBy != "alice" || got.MergeCommit != "mergehead1" {
		t.Fatalf("change %+v", got)
	}
	if after, _ := f.db.Apps().Get(bg, f.app.ID); !after.RestartRequestedAt.After(before.RestartRequestedAt) {
		t.Fatal("the live app was not asked to restart")
	}
}

// A refused merge (a conflict, a head that moved) is never forced: the
// change shows why.
func TestRefusedMergeIsAConflict(t *testing.T) {
	f, host, c := openedChange(t, false)
	host.refuse = fmt.Errorf("%w: Pull Request is not mergeable", codehost.ErrRefused)
	if err := f.db.AppChanges().RequestMerge(bg, alice, c.ID, "owner", "head1"); err != nil {
		t.Fatal(err)
	}
	f.sync()
	if got := f.change(c.ID); got.State != model.ChangeConflict || got.Message == "" {
		t.Fatalf("change %+v", got)
	}
}

// A collaborator's merge is checked again when it is made: once the owner
// stops collaborators merging, or drops the collaborator, it is not made.
func TestCollaboratorsMergeIsCheckedAgain(t *testing.T) {
	f, host, c := openedChange(t, true)
	if err := f.db.AppChanges().RequestMerge(bg, model.Actor{Person: "bob"}, c.ID, "collaborator", "head1"); err != nil {
		t.Fatal(err)
	}
	app, err := f.db.Apps().SetCollaborators(bg, alice, f.app.ID, f.app.Version, []string{"bob"}, false)
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	f.sync()
	if got := f.change(c.ID); got.State != model.ChangeConflict || len(host.merged) != 0 {
		t.Fatalf("change %+v merged %v", got, host.merged)
	}
}

// New commits on the branch move the change's head, which a merger then
// merges at; a pull request no longer open on the host closes the change.
func TestChangeFollowsItsPullRequest(t *testing.T) {
	f, host, c := openedChange(t, false)
	host.fakeHost.set(pr(101, "head2"))
	f.later()
	f.sync()
	if got := f.change(c.ID); got.HeadSHA != "head2" || got.State != model.ChangeOpen {
		t.Fatalf("after a push %+v", got)
	}
	host.fakeHost.set()
	f.later()
	f.sync()
	if got := f.change(c.ID); got.State != model.ChangeClosed {
		t.Fatalf("after the pull request closed %+v", got)
	}
}
