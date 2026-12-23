package store_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// pushed is a version pushed with content tag tag (nebi's sha-<12 hex>)
// as manifest digest sha256:<d repeated>.
func pushed(tag, d string) model.WorkflowVersion {
	return model.WorkflowVersion{
		Repository: "registry.example.com/tapas/workflows/alice/weekly-report",
		Digest:     "sha256:" + strings.Repeat(d, 64),
		Tag:        "sha-" + strings.Repeat(tag, 12),
		Changes:    "First version.",
	}
}

func weeklyReport() model.Workflow {
	return model.Workflow{Publisher: "alice", Name: "weekly-report", Description: "Posts last week's issues to the team channel."}
}

// Publishing again adds the next version and leaves every earlier one as
// it was: a version, once published, never changes.
func TestWorkflowPublishAddsVersionsAndKeepsEarlierOnes(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	v1, err := s.Workflows().Publish(ctx, alice, weeklyReport(), pushed("1", "a"))
	if err != nil {
		t.Fatal(err)
	}
	if v1.Version != 1 || v1.WorkflowID == "" || v1.PublishedAt.IsZero() {
		t.Fatalf("first publish = %+v", v1)
	}
	next := weeklyReport()
	next.Description = "Posts last week's issues and pull requests."
	second := pushed("2", "b")
	second.Changes = "Adds pull requests."
	v2, err := s.Workflows().Publish(ctx, alice, next, second)
	if err != nil {
		t.Fatal(err)
	}
	if v2.Version != 2 || v2.WorkflowID != v1.WorkflowID {
		t.Fatalf("second publish = %+v, want version 2 of %s", v2, v1.WorkflowID)
	}
	got, err := s.Workflows().Version(ctx, v1.WorkflowID, 1)
	if err != nil || got.Ref() != "registry.example.com/tapas/workflows/alice/weekly-report@sha256:"+strings.Repeat("a", 64) ||
		got.Tag != pushed("1", "a").Tag || got.Changes != "First version." {
		t.Fatalf("version 1 after publishing 2 = %+v, %v", got, err)
	}
	w, err := s.Workflows().Get(ctx, v1.WorkflowID)
	if err != nil || w.Latest != 2 || w.Description != next.Description || w.Publisher != "alice" || w.Name != "weekly-report" {
		t.Fatalf("Get = %+v, %v", w, err)
	}
	versions, err := s.Workflows().Versions(ctx, v1.WorkflowID)
	if err != nil || len(versions) != 2 || versions[0].Version != 2 || versions[0].Changes != "Adds pull requests." || versions[1].Version != 1 {
		t.Fatalf("Versions = %+v, %v (want newest first)", versions, err)
	}
	if _, err := s.Workflows().Version(ctx, v1.WorkflowID, 3); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing version: %v", err)
	}
}

// Two people may publish workflows of the same name; each is their own.
func TestWorkflowPublishersHaveTheirOwnWorkflows(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	a, err := s.Workflows().Publish(ctx, alice, weeklyReport(), pushed("1", "a"))
	if err != nil {
		t.Fatal(err)
	}
	bobs := weeklyReport()
	bobs.Publisher = "bob"
	b, err := s.Workflows().Publish(ctx, model.Actor{Person: "bob"}, bobs, pushed("1", "a"))
	if err != nil {
		t.Fatal(err)
	}
	if a.WorkflowID == b.WorkflowID || b.Version != 1 {
		t.Fatalf("alice %+v, bob %+v: want two workflows at version 1", a, b)
	}
	list, err := s.Workflows().List(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	got, err := s.Workflows().ByName(ctx, "bob", "weekly-report")
	if err != nil || got.ID != b.WorkflowID {
		t.Fatalf("ByName(bob) = %+v, %v, want %s", got, err, b.WorkflowID)
	}
	if _, err := s.Workflows().ByName(ctx, "carol", "weekly-report"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ByName(carol) = %v, want ErrNotFound", err)
	}
}

// Publishing the same files as the latest version adds nothing: the
// bundle's content tag is the same, whatever digest the push gave it.
func TestWorkflowPublishRefusesTheSameFilesAsTheLatest(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	v1, err := s.Workflows().Publish(ctx, alice, weeklyReport(), pushed("1", "a"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Workflows().Publish(ctx, alice, weeklyReport(), pushed("1", "b")); !errors.Is(err, store.ErrUnchanged) {
		t.Fatalf("Publish of the same files = %v, want ErrUnchanged", err)
	}
	if w, err := s.Workflows().Get(ctx, v1.WorkflowID); err != nil || w.Latest != 1 {
		t.Fatalf("Get = %+v, %v, want still at version 1", w, err)
	}
	// Going back to earlier files is a new version: only the latest counts.
	if _, err := s.Workflows().Publish(ctx, alice, weeklyReport(), pushed("2", "b")); err != nil {
		t.Fatal(err)
	}
	if v3, err := s.Workflows().Publish(ctx, alice, weeklyReport(), pushed("1", "a")); err != nil || v3.Version != 3 {
		t.Fatalf("Publish of version 1's files again = %+v, %v, want version 3", v3, err)
	}
}

// A version not pinned by digest in a registry, or a workflow whose name
// is not a skill name, is refused, and nothing is stored.
func TestWorkflowPublishRefusesWhatTheCatalogueMayNotHold(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		edit  func(*model.Workflow, *model.WorkflowVersion)
		field string
	}{
		{"a tag instead of a digest", func(_ *model.Workflow, v *model.WorkflowVersion) { v.Digest = "latest" }, "digest"},
		{"no repository", func(_ *model.Workflow, v *model.WorkflowVersion) { v.Repository = "" }, "repository"},
		{"a repository with a tag in it", func(_ *model.Workflow, v *model.WorkflowVersion) { v.Repository += ":latest" }, "repository"},
		{"a tag that is not a content tag", func(_ *model.Workflow, v *model.WorkflowVersion) { v.Tag = "latest" }, "tag"},
		{"a long note", func(_ *model.Workflow, v *model.WorkflowVersion) { v.Changes = strings.Repeat("x", 2001) }, "changes"},
		{"a name that is not a skill name", func(w *model.Workflow, _ *model.WorkflowVersion) { w.Name = "Weekly_Report" }, "name"},
		{"a name with a path in it", func(w *model.Workflow, _ *model.WorkflowVersion) { w.Name = "../weekly-report" }, "name"},
		{"no description", func(w *model.Workflow, _ *model.WorkflowVersion) { w.Description = "" }, "description"},
		{"a description with a hidden character", func(w *model.Workflow, _ *model.WorkflowVersion) { w.Description += "\u2066" }, "description"},
		{"a note with a hidden character", func(_ *model.Workflow, v *model.WorkflowVersion) { v.Changes = "fixes\u202e" }, "changes"},
		{"no publisher", func(w *model.Workflow, _ *model.WorkflowVersion) { w.Publisher = "" }, "publisher"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			w, v := weeklyReport(), pushed("1", "a")
			tc.edit(&w, &v)
			_, err := s.Workflows().Publish(ctx, alice, w, v)
			var verr *model.ValidationError
			if !errors.As(err, &verr) || verr.Errors[0].Field != tc.field {
				t.Fatalf("Publish = %v, want a validation error on %s", err, tc.field)
			}
			if list, err := s.Workflows().List(ctx); err != nil || len(list) != 0 {
				t.Fatalf("List = %+v, %v: want nothing stored", list, err)
			}
		})
	}
}

// Withdrawing removes the workflow and every version from the catalogue,
// and is audited; the publisher may publish the name again from version 1.
func TestWorkflowWithdrawRemovesItAndItsVersions(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	v1, err := s.Workflows().Publish(ctx, alice, weeklyReport(), pushed("1", "a"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Workflows().Publish(ctx, alice, weeklyReport(), pushed("2", "b")); err != nil {
		t.Fatal(err)
	}
	if err := s.Workflows().Withdraw(ctx, alice, v1.WorkflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Workflows().Get(ctx, v1.WorkflowID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get after withdraw = %v, want ErrNotFound", err)
	}
	if _, err := s.Workflows().Version(ctx, v1.WorkflowID, 1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Version after withdraw = %v, want ErrNotFound", err)
	}
	if list, err := s.Workflows().List(ctx); err != nil || len(list) != 0 {
		t.Fatalf("List after withdraw = %+v, %v", list, err)
	}
	if err := s.Workflows().Withdraw(ctx, alice, v1.WorkflowID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second Withdraw = %v, want ErrNotFound", err)
	}
	events, err := s.Audit().List(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, e := range events {
		actions = append(actions, e.Action)
	}
	if !strings.Contains(strings.Join(actions, ","), "workflow.withdraw") {
		t.Fatalf("audit = %v, want workflow.withdraw", actions)
	}
	again, err := s.Workflows().Publish(ctx, alice, weeklyReport(), pushed("1", "a"))
	if err != nil || again.Version != 1 || again.WorkflowID == v1.WorkflowID {
		t.Fatalf("publish after withdraw = %+v, %v, want a new workflow at version 1", again, err)
	}
}

// WithdrawFor withdraws every workflow one publisher published, each
// audited as a withdraw, and leaves everyone else's.
func TestWorkflowWithdrawForRemovesOnlyThePublishersWorkflows(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	other := weeklyReport()
	other.Name = "daily-digest"
	var alices []string
	for _, w := range []model.Workflow{weeklyReport(), other} {
		v, err := s.Workflows().Publish(ctx, alice, w, pushed("1", "a"))
		if err != nil {
			t.Fatal(err)
		}
		alices = append(alices, v.WorkflowID)
	}
	bobs := weeklyReport()
	bobs.Publisher = "bob"
	b, err := s.Workflows().Publish(ctx, model.Actor{Person: "bob"}, bobs, pushed("1", "a"))
	if err != nil {
		t.Fatal(err)
	}

	n, err := s.Workflows().WithdrawFor(ctx, model.Actor{System: model.SystemCLI}, "alice")
	if err != nil || n != 2 {
		t.Fatalf("WithdrawFor = %d, %v, want 2", n, err)
	}
	for _, id := range alices {
		if _, err := s.Workflows().Get(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("alice's %s after WithdrawFor: %v, want ErrNotFound", id, err)
		}
		if vs, err := s.Workflows().Versions(ctx, id); err != nil || len(vs) != 0 {
			t.Errorf("alice's %s versions = %+v, %v, want none", id, vs, err)
		}
	}
	if list, err := s.Workflows().List(ctx); err != nil || len(list) != 1 || list[0].ID != b.WorkflowID {
		t.Fatalf("List = %+v, %v, want only bob's", list, err)
	}
	events, err := s.Audit().List(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	withdrawn := map[string]bool{}
	for _, e := range events {
		if e.Action == "workflow.withdraw" && e.ObjectOwner == "alice" {
			withdrawn[e.ObjectID] = true
		}
	}
	if !withdrawn[alices[0]] || !withdrawn[alices[1]] || len(withdrawn) != 2 {
		t.Fatalf("withdraw audits for %v, want one per workflow of alice's %v", withdrawn, alices)
	}
	if n, err := s.Workflows().WithdrawFor(ctx, model.Actor{System: model.SystemCLI}, "alice"); err != nil || n != 0 {
		t.Fatalf("second WithdrawFor = %d, %v, want 0, nil", n, err)
	}
}

func imported() model.Workflow {
	w := weeklyReport()
	w.Source = model.WorkflowSource{Kind: model.WorkflowSourceGit, URL: "https://code.example.com/example/flows", Path: "workflows/weekly-report"}
	return w
}

func atCommit(tag, d, commit string) model.WorkflowVersion {
	v := pushed(tag, d)
	v.SourceRevision = strings.Repeat(commit, 40)
	return v
}

// An imported workflow keeps where it came from, and each version the
// commit it was imported at; importing the same folder at a new commit is
// its next version, audited as workflow.import.
func TestWorkflowImportKeepsItsSource(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	v1, err := s.Workflows().Publish(ctx, alice, imported(), atCommit("1", "a", "1"))
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.Workflows().Publish(ctx, alice, imported(), atCommit("2", "b", "2"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.Workflows().Get(ctx, v1.WorkflowID)
	if err != nil || w.Source != imported().Source || w.Latest != 2 || v2.WorkflowID != w.ID {
		t.Fatalf("Get = %+v, %v", w, err)
	}
	got, err := s.Workflows().Version(ctx, w.ID, 1)
	if err != nil || got.SourceRevision != strings.Repeat("1", 40) {
		t.Fatalf("version 1 = %+v, %v", got, err)
	}
	events, err := s.Audit().List(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	var details []string
	for _, e := range events {
		if e.Action == "workflow.import" {
			details = append(details, string(e.Detail))
		}
	}
	if len(details) != 2 || !strings.Contains(details[0], strings.Repeat("2", 40)) || !strings.Contains(details[0], "https://code.example.com/example/flows") {
		t.Fatalf("workflow.import audit details %v", details)
	}
}

// The same commit again is unchanged; so are the same files at another
// commit (the folder did not change there).
func TestWorkflowImportUnchanged(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	if _, err := s.Workflows().Publish(ctx, alice, imported(), atCommit("1", "a", "1")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Workflows().Publish(ctx, alice, imported(), atCommit("2", "b", "1")); !errors.Is(err, store.ErrUnchanged) {
		t.Errorf("same commit: %v", err)
	}
	if _, err := s.Workflows().Publish(ctx, alice, imported(), atCommit("1", "a", "2")); !errors.Is(err, store.ErrUnchanged) {
		t.Errorf("same files: %v", err)
	}
}

// A workflow's versions all come from one place: a folder published from a
// home, or one source. Another source, or a publish from a home, onto a
// workflow of the same name is refused.
func TestWorkflowSourceIsFixed(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	if _, err := s.Workflows().Publish(ctx, alice, imported(), atCommit("1", "a", "1")); err != nil {
		t.Fatal(err)
	}
	other := imported()
	other.Source.Path = "elsewhere"
	if _, err := s.Workflows().Publish(ctx, alice, other, atCommit("2", "b", "2")); !errors.Is(err, store.ErrOtherSource) {
		t.Errorf("another folder: %v", err)
	}
	if _, err := s.Workflows().Publish(ctx, alice, weeklyReport(), pushed("2", "b")); !errors.Is(err, store.ErrOtherSource) {
		t.Errorf("from a home: %v", err)
	}
	bobs := weeklyReport()
	bobs.Publisher = "bob"
	if _, err := s.Workflows().Publish(ctx, model.Actor{Person: "bob"}, bobs, pushed("1", "a")); err != nil {
		t.Fatal(err)
	}
	bobsImport := imported()
	bobsImport.Publisher = "bob"
	if _, err := s.Workflows().Publish(ctx, model.Actor{Person: "bob"}, bobsImport, atCommit("2", "b", "2")); !errors.Is(err, store.ErrOtherSource) {
		t.Errorf("an import onto a published one: %v", err)
	}
}
