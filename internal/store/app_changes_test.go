package store_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// A change is proposed by its author on a branch, audited with them as the
// actor, and announced so the controller opens its pull request; the
// controller then records the pull request it opened.
func TestChangeIsRequestedThenOpened(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := repoApp(t, s, "site")
	bob := model.Actor{Person: "bob"}
	c, err := s.AppChanges().Request(ctx, bob, app, "bob/dark-mode", "Dark mode", "Adds a dark theme.")
	if err != nil {
		t.Fatal(err)
	}
	if c.State != model.ChangeRequested || c.Author != "bob" || c.Branch != "bob/dark-mode" || c.AppID != app.ID {
		t.Fatalf("requested %+v", c)
	}
	events, _ := s.Audit().List(ctx, 1)
	var detail struct{ Branch, Title string }
	_ = json.Unmarshal(events[0].Detail, &detail)
	if e := events[0]; e.Action != "app.change.request" || e.Actor != "bob" || e.ObjectID != app.ID || detail.Branch != "bob/dark-mode" {
		t.Fatalf("audit %+v %+v", e, detail)
	}
	todo, err := s.AppChanges().InState(ctx, app.ID, model.ChangeRequested)
	if err != nil || len(todo) != 1 || todo[0].ID != c.ID {
		t.Fatalf("requested list %+v %v", todo, err)
	}
	if err := s.AppChanges().Opened(ctx, c.ID, 7, "abc123"); err != nil {
		t.Fatal(err)
	}
	got, err := s.AppChanges().Get(ctx, c.ID)
	if err != nil || got.State != model.ChangeOpen || got.PullNumber != 7 || got.HeadSHA != "abc123" {
		t.Fatalf("opened %+v %v", got, err)
	}
	// Opening twice is not possible: the second is a no-op answered as such.
	if err := s.AppChanges().Opened(ctx, c.ID, 8, "def"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second open = %v, want ErrConflict", err)
	}
}

// One live change per branch; a failed one frees the branch.
func TestOneLiveChangePerBranch(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := repoApp(t, s, "site")
	bob := model.Actor{Person: "bob"}
	c, err := s.AppChanges().Request(ctx, bob, app, "fix", "Fix", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppChanges().Request(ctx, bob, app, "fix", "Fix again", ""); !errors.Is(err, store.ErrExists) {
		t.Fatalf("second live change on the branch = %v, want ErrExists", err)
	}
	if err := s.AppChanges().Failed(ctx, c.ID, model.ChangeRequested, "no such branch"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.AppChanges().Get(ctx, c.ID); got.State != model.ChangeFailed || got.Message != "no such branch" {
		t.Fatalf("failed %+v", got)
	}
	if _, err := s.AppChanges().Request(ctx, bob, app, "fix", "Fix again", ""); err != nil {
		t.Fatalf("after a failure: %v", err)
	}
	list, err := s.AppChanges().List(ctx, app.ID, 10)
	if err != nil || len(list) != 2 || list[0].Title != "Fix again" {
		t.Fatalf("list %+v %v", list, err)
	}
}

// A change needs a live app.
func TestChangeOfAMissingApp(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := repoApp(t, s, "site")
	if err := s.Apps().MarkDeleted(ctx, alice, app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppChanges().Request(ctx, alice, app, "fix", "Fix", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted app = %v, want ErrNotFound", err)
	}
}
