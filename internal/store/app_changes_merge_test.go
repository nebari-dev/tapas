package store_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// openChange is bob's change of alice's app "site", opened as pull request 7
// at head "head7".
func openChange(t *testing.T, s *store.Store) (model.App, model.AppChange) {
	t.Helper()
	app := repoApp(t, s, "site")
	c, err := s.AppChanges().Request(ctx, model.Actor{Person: "bob"}, app, "bob/dark", "Dark mode", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AppChanges().Opened(ctx, c.ID, 7, "head7"); err != nil {
		t.Fatal(err)
	}
	return app, c
}

// Asking to merge records who asked, as what, and the head they saw; the
// merge records who merged it, audits the author and the merger, and asks
// the live app to restart on the merged code.
func TestMergeIsAttributedAndRedeploys(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app, c := openChange(t, s)
	if err := s.AppChanges().RequestMerge(ctx, alice, c.ID, "owner", "head7"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.AppChanges().Get(ctx, c.ID)
	if got.State != model.ChangeMerging || got.MergeRequestedBy != "alice" || got.MergeVia != "owner" || got.MergeHead != "head7" {
		t.Fatalf("merging %+v", got)
	}
	// A second ask while one runs is refused.
	if err := s.AppChanges().RequestMerge(ctx, alice, c.ID, "owner", "head7"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second ask = %v, want ErrConflict", err)
	}
	before, _ := s.Apps().Get(ctx, app.ID)
	if err := s.AppChanges().Merged(ctx, c.ID, "merge1"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.AppChanges().Get(ctx, c.ID)
	if got.State != model.ChangeMerged || got.MergedBy != "alice" || got.MergeCommit != "merge1" {
		t.Fatalf("merged %+v", got)
	}
	after, _ := s.Apps().Get(ctx, app.ID)
	if !after.RestartRequestedAt.After(before.RestartRequestedAt) || after.Version != before.Version+1 {
		t.Fatalf("restart requested %v -> %v, version %d -> %d", before.RestartRequestedAt, after.RestartRequestedAt, before.Version, after.Version)
	}
	events, _ := s.Audit().List(ctx, 5)
	var merged *store.AuditEvent
	for i := range events {
		if events[i].Action == "app.change.merged" {
			merged = &events[i]
		}
	}
	if merged == nil {
		t.Fatalf("no app.change.merged in %+v", events)
	}
	var detail struct{ Author, MergedBy, Commit string }
	_ = json.Unmarshal(merged.Detail, &detail)
	if detail.Author != "bob" || detail.MergedBy != "alice" || detail.Commit != "merge1" || merged.ObjectID != app.ID {
		t.Fatalf("audit %+v detail %+v", merged, detail)
	}
}

// A refused merge is a conflict with the reason, and may be asked again.
func TestMergeConflictCanBeRetried(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	_, c := openChange(t, s)
	if err := s.AppChanges().RequestMerge(ctx, alice, c.ID, "owner", "head7"); err != nil {
		t.Fatal(err)
	}
	if err := s.AppChanges().Conflicted(ctx, c.ID, "Pull Request is not mergeable"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.AppChanges().Get(ctx, c.ID); got.State != model.ChangeConflict || got.Message == "" {
		t.Fatalf("conflict %+v", got)
	}
	if err := s.AppChanges().RequestMerge(ctx, model.Actor{Person: "bob"}, c.ID, "collaborator", "head8"); err != nil {
		t.Fatalf("ask again: %v", err)
	}
}
