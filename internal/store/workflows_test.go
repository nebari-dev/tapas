package store_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// publishedVersion is a version whose folder has the given content
// digest, pushed as manifest digest manifest.
func publishedVersion(content, manifest string) model.WorkflowVersion {
	return model.WorkflowVersion{
		Repository: "registry.example/tapas/alice/nightly",
		Digest:     "sha256:" + strings.Repeat(manifest, 64),
		Template:   "jupyterlab",
		Content: model.WorkflowContent{
			Name: "nightly", Description: "Sums the day's sales.",
			Manifest:      model.WorkflowManifest{Kind: model.WorkflowScript, Run: []string{"python", "sum.py"}, Triggers: []string{"schedule"}},
			Files:         []model.WorkflowFile{{Path: "sum.py", Size: 10}},
			ContentDigest: "sha256:" + strings.Repeat(content, 64),
		},
	}
}

func nightlyWorkflow() model.Workflow {
	return model.Workflow{Publisher: "alice", Name: "nightly", DisplayName: "Nightly sales", Description: "Sums the day's sales."}
}

// Publishing again adds the next version and leaves every earlier one as
// it was: a version, once published, never changes.
func TestPublishAddsVersionsAndKeepsEarlierOnes(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	v1, err := s.Workflows().Publish(ctx, alice, nightlyWorkflow(), publishedVersion("1", "a"))
	if err != nil {
		t.Fatal(err)
	}
	if v1.Version != 1 || v1.WorkflowID == "" || v1.PublishedAt.IsZero() {
		t.Fatalf("first publish = %+v", v1)
	}
	next := nightlyWorkflow()
	next.Description = "Sums the day's sales by region."
	v2, err := s.Workflows().Publish(ctx, alice, next, publishedVersion("2", "b"))
	if err != nil {
		t.Fatal(err)
	}
	if v2.Version != 2 || v2.WorkflowID != v1.WorkflowID {
		t.Fatalf("second publish = %+v, want version 2 of %s", v2, v1.WorkflowID)
	}
	got, err := s.Workflows().Version(ctx, v1.WorkflowID, 1)
	if err != nil || got.Digest != publishedVersion("1", "a").Digest || got.Content.Manifest.Run[1] != "sum.py" || got.Template != "jupyterlab" {
		t.Fatalf("version 1 after publishing 2 = %+v, %v", got, err)
	}
	w, err := s.Workflows().Get(ctx, v1.WorkflowID)
	if err != nil || w.Latest != 2 || w.Description != "Sums the day's sales by region." || w.Publisher != "alice" {
		t.Fatalf("Get = %+v, %v", w, err)
	}
	versions, err := s.Workflows().Versions(ctx, v1.WorkflowID)
	if err != nil || len(versions) != 2 || versions[0].Version != 2 || versions[1].Version != 1 {
		t.Fatalf("Versions = %+v, %v (want newest first)", versions, err)
	}
	if _, err := s.Workflows().Version(ctx, v1.WorkflowID, 3); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing version: %v", err)
	}
}

// Two people may publish workflows of the same name; each is their own.
func TestPublishersHaveTheirOwnWorkflows(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	a, err := s.Workflows().Publish(ctx, alice, nightlyWorkflow(), publishedVersion("1", "a"))
	if err != nil {
		t.Fatal(err)
	}
	bobs := nightlyWorkflow()
	bobs.Publisher = "bob"
	b, err := s.Workflows().Publish(ctx, model.Actor{Person: "bob"}, bobs, publishedVersion("1", "a"))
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
}

// Publishing the same files as the latest version adds nothing: the
// version would be the same.
func TestPublishRefusesTheSameFilesAsTheLatest(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	if _, err := s.Workflows().Publish(ctx, alice, nightlyWorkflow(), publishedVersion("1", "a")); err != nil {
		t.Fatal(err)
	}
	// Pushed again: the same files under another manifest digest.
	if _, err := s.Workflows().Publish(ctx, alice, nightlyWorkflow(), publishedVersion("1", "b")); !errors.Is(err, store.ErrUnchanged) {
		t.Fatalf("Publish of the same files = %v, want ErrUnchanged", err)
	}
	latest, err := s.Workflows().Latest(ctx, "alice", "nightly")
	if err != nil || latest.Version != 1 || latest.Content.ContentDigest != publishedVersion("1", "a").Content.ContentDigest {
		t.Fatalf("Latest = %+v, %v", latest, err)
	}
	if _, err := s.Workflows().Latest(ctx, "alice", "weekly"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Latest of none = %v", err)
	}
}

// A version that is not pinned to a digest in a registry, or whose
// manifest is invalid, is refused, and nothing is stored.
func TestPublishRefusesWhatAVersionMayNotHold(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		edit func(*model.WorkflowVersion)
	}{
		{"a tag instead of a digest", func(v *model.WorkflowVersion) { v.Digest = "v1" }},
		{"no repository", func(v *model.WorkflowVersion) { v.Repository = "" }},
		{"no template", func(v *model.WorkflowVersion) { v.Template = "" }},
		{"an invalid manifest", func(v *model.WorkflowVersion) { v.Content.Manifest.Kind = "dag" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			v := publishedVersion("1", "a")
			tc.edit(&v)
			var verr *model.ValidationError
			if _, err := s.Workflows().Publish(ctx, alice, nightlyWorkflow(), v); !errors.As(err, &verr) {
				t.Fatalf("Publish = %v, want a validation error", err)
			}
			if list, err := s.Workflows().List(ctx); err != nil || len(list) != 0 {
				t.Fatalf("List = %+v, %v: want nothing stored", list, err)
			}
		})
	}
}
