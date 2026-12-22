package preview

import (
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// draftFixture is a preview fixture whose app's code Tapas keeps, with bob
// as an editor and drafts on.
func draftFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, model.Previews{})
	f.rec.Drafts = true
	app, err := f.db.Apps().UpdateSpec(bg, alice, f.app.ID, f.app.Version, func(a *model.App) error {
		a.Source = &model.Source{Managed: true}
		a.Sharing = model.Sharing{Access: model.AccessSignedIn}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if app, err = f.db.Apps().SetEditors(bg, alice, app.ID, app.Version, []string{"bob"}, false); err != nil {
		t.Fatal(err)
	}
	f.app = app
	f.push(model.Actor{Person: "alice"}, store.RefUpdate{Name: "refs/heads/live", New: "live1"})
	return f
}

func (f *fixture) push(actor model.Actor, upd ...store.RefUpdate) {
	f.t.Helper()
	if err := f.db.Repos().Save(bg, actor, f.app.ID, nil, upd, nil); err != nil {
		f.t.Fatal(err)
	}
}

// Each draft gets a preview of its own commit, running as its author and
// private (authz lets the team in); it follows new commits and goes when
// the draft does.
func TestEachDraftGetsAPreview(t *testing.T) {
	f := draftFixture(t)
	bob := model.Actor{Person: "bob"}
	f.push(bob, store.RefUpdate{Name: "refs/heads/drafts/bob/dark", New: "aaaa111"})
	f.push(model.Actor{Person: "alice"}, store.RefUpdate{Name: "refs/heads/drafts/alice/fix", New: "bbbb222"})
	f.sync()
	kids := f.children()
	if k := kids[1]; k.Owner != "bob" || k.Source == nil || !k.Source.Managed || k.Source.Ref != "aaaa111" || k.Sharing.Access != model.AccessPrivate || k.Name != "site--draft-1" || k.APIAccess != model.APIAccessNone {
		t.Fatalf("bob's draft preview %+v source %+v", k, k.Source)
	}
	if k := kids[2]; k.Owner != "alice" || k.Source.Ref != "bbbb222" {
		t.Fatalf("alice's draft preview %+v", k)
	}

	f.push(bob, store.RefUpdate{Name: "refs/heads/drafts/bob/dark", Old: "aaaa111", New: "cccc333"})
	f.sync()
	if k := f.children()[1]; k.Source.Ref != "cccc333" {
		t.Fatalf("after a push the preview runs %s", k.Source.Ref)
	}
	f.push(bob, store.RefUpdate{Name: "refs/heads/drafts/bob/dark", Old: "cccc333"})
	f.sync()
	if got := f.live(); len(got) != 1 || got[0] != 2 {
		t.Fatalf("live previews %v after bob removed his draft", got)
	}
}

// A draft whose author no longer edits the app gets no preview, and none
// when the platform has editing off.
func TestDraftsWithoutPreview(t *testing.T) {
	f := draftFixture(t)
	f.push(model.Actor{Person: "bob"}, store.RefUpdate{Name: "refs/heads/drafts/bob/dark", New: "aaaa111"})
	f.sync()
	if len(f.live()) != 1 {
		t.Fatalf("live %v", f.live())
	}
	app, err := f.db.Apps().SetEditors(bg, alice, f.app.ID, f.app.Version, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	f.sync()
	if got := f.live(); len(got) != 0 {
		t.Fatalf("live %v after bob stopped editing", got)
	}

	f2 := draftFixture(t)
	f2.push(model.Actor{Person: "bob"}, store.RefUpdate{Name: "refs/heads/drafts/bob/dark", New: "aaaa111"})
	f2.rec.Drafts = false
	f2.sync()
	if got := f2.live(); len(got) != 0 {
		t.Fatalf("live %v with editing off", got)
	}
}
