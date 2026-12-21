package store_test

import (
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// A draft is a branch under drafts/<author>/: the first push of one gives it
// a number its preview keeps; a removed draft leaves the list and its
// number is never given to another.
func TestDraftsAreNumberedOnce(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := repoApp(t, s, "site")
	bob := model.Actor{Person: "bob"}
	push := func(actor model.Actor, upd ...store.RefUpdate) {
		t.Helper()
		if err := s.Repos().Save(ctx, actor, app.ID, nil, upd, nil); err != nil {
			t.Fatal(err)
		}
	}
	push(alice, store.RefUpdate{Name: "refs/heads/live", New: "l1"})
	push(bob, store.RefUpdate{Name: "refs/heads/drafts/bob/dark", New: "d1"})
	push(alice, store.RefUpdate{Name: "refs/heads/drafts/alice/fix", New: "f1"})
	push(bob, store.RefUpdate{Name: "refs/heads/drafts/bob/dark", Old: "d1", New: "d2"})
	drafts, err := s.Repos().Drafts(ctx, app.ID)
	if err != nil || len(drafts) != 2 {
		t.Fatalf("drafts %+v %v", drafts, err)
	}
	byName := map[string]model.Draft{}
	for _, d := range drafts {
		byName[d.Name] = d
	}
	if d := byName["dark"]; d.Author != "bob" || d.Number != 1 || d.Head != "d2" || d.Ref != "refs/heads/drafts/bob/dark" {
		t.Fatalf("bob's draft %+v", d)
	}
	if d := byName["fix"]; d.Author != "alice" || d.Number != 2 {
		t.Fatalf("alice's draft %+v", d)
	}
	push(bob, store.RefUpdate{Name: "refs/heads/drafts/bob/dark", Old: "d2"})
	push(bob, store.RefUpdate{Name: "refs/heads/drafts/bob/other", New: "o1"})
	drafts, _ = s.Repos().Drafts(ctx, app.ID)
	if len(drafts) != 2 {
		t.Fatalf("after a removal %+v", drafts)
	}
	for _, d := range drafts {
		if d.Name == "other" && d.Number != 3 {
			t.Fatalf("a new draft took number %d", d.Number)
		}
	}
}
