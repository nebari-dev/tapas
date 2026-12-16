package store_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func publishedVersion(source string) model.WorkflowVersion {
	return model.WorkflowVersion{
		Spec:       newJob("alice", "nightly").Spec,
		SourceName: "nightly.ipynb",
		Source:     []byte(source),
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
	v1, err := s.Workflows().Publish(ctx, alice, nightlyWorkflow(), publishedVersion("first"))
	if err != nil {
		t.Fatal(err)
	}
	if v1.Version != 1 || v1.WorkflowID == "" || v1.PublishedAt.IsZero() {
		t.Fatalf("first publish = %+v", v1)
	}
	next := nightlyWorkflow()
	next.Description = "Sums the day's sales by region."
	v2, err := s.Workflows().Publish(ctx, alice, next, publishedVersion("second"))
	if err != nil {
		t.Fatal(err)
	}
	if v2.Version != 2 || v2.WorkflowID != v1.WorkflowID {
		t.Fatalf("second publish = %+v, want version 2 of %s", v2, v1.WorkflowID)
	}
	got, err := s.Workflows().Version(ctx, v1.WorkflowID, 1)
	if err != nil || string(got.Source) != "first" || got.Spec.Source.Path != "nightly.ipynb" {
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
	a, err := s.Workflows().Publish(ctx, alice, nightlyWorkflow(), publishedVersion("alice's"))
	if err != nil {
		t.Fatal(err)
	}
	bobs := nightlyWorkflow()
	bobs.Publisher = "bob"
	b, err := s.Workflows().Publish(ctx, model.Actor{Person: "bob"}, bobs, publishedVersion("bob's"))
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

// A version that would carry the publisher's variables or a source over
// the limit is refused, and nothing is stored.
func TestPublishRefusesWhatAVersionMayNotHold(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		edit func(*model.WorkflowVersion)
	}{
		{"plain variables", func(v *model.WorkflowVersion) { v.Spec.Env = []model.EnvVar{{Name: "REGION", Value: "eu"}} }},
		{"an environment", func(v *model.WorkflowVersion) {
			v.Spec.Environment = &model.Environment{Source: "nebi", ID: "e1", Digest: "d"}
		}},
		{"a source over the limit", func(v *model.WorkflowVersion) {
			v.Source = []byte(strings.Repeat("x", model.MaxWorkflowSource+1))
		}},
		{"an invalid spec", func(v *model.WorkflowVersion) { v.Spec.Engine = "" }},
		{"a source name with a folder", func(v *model.WorkflowVersion) { v.SourceName = "reports/nightly.ipynb" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			v := publishedVersion("x")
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

// An installed copy records the workflow and version it came from; only
// the store sets it, and a change of the form keeps it.
func TestInstalledJobKeepsWhereItCameFrom(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	bob := model.Actor{Person: "bob"}
	in := newJob("bob", "nightly")
	in.Installed = &model.JobInstalled{Workflow: "forged", Version: 9}
	plain, err := s.Jobs().Create(ctx, bob, in)
	if err != nil || plain.Installed != nil {
		t.Fatalf("Create = %+v, %v: want no installed mark from the caller", plain.Installed, err)
	}
	copied, err := s.Jobs().CreateWith(ctx, bob, newJob("bob", "copy"), store.JobExtras{Installed: &model.JobInstalled{Workflow: "w1", Version: 2}})
	if err != nil || copied.Installed == nil || *copied.Installed != (model.JobInstalled{Workflow: "w1", Version: 2}) {
		t.Fatalf("CreateWith = %+v, %v", copied.Installed, err)
	}
	updated, err := s.Jobs().UpdateSpec(ctx, bob, copied.ID, copied.Version, func(j *model.Job) error {
		j.Spec.DisplayName = "Renamed"
		j.Installed = nil
		return nil
	})
	if err != nil || updated.Installed == nil || updated.Installed.Version != 2 {
		t.Fatalf("UpdateSpec = %+v, %v: want the mark kept", updated.Installed, err)
	}
}

// Moving a copy to another version sets what runs and the mark together,
// and takes off any connector grant: the owner approves the new code again.
func TestInstallVersionReplacesWhatRunsAndDropsTheGrant(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	bob := model.Actor{Person: "bob"}
	grant := &model.JobConnectors{Calls: []model.JobConnectorCall{{Tool: "mail__list", ConnectorID: "c1", ConnectorURL: "https://mail.example.com", Mode: "read"}},
		Plan: "p1", ApprovedBy: "bob", ApprovedAt: time.Now()}
	j, err := s.Jobs().CreateWith(ctx, bob, newJob("bob", "copy"), store.JobExtras{
		Installed: &model.JobInstalled{Workflow: "w1", Version: 1}, Connectors: grant,
	})
	if err != nil || j.Connectors == nil {
		t.Fatalf("CreateWith = %+v, %v", j.Connectors, err)
	}
	moved, err := s.Jobs().InstallVersion(ctx, bob, j.ID, j.Version, model.JobInstalled{Workflow: "w1", Version: 2}, func(job *model.Job) error {
		job.Spec.Source.Path = "Workflows/copy/v2/nightly.ipynb"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if moved.Installed.Version != 2 || moved.Spec.Source.Path != "Workflows/copy/v2/nightly.ipynb" || moved.Connectors != nil {
		t.Fatalf("moved = %+v %+v %+v", moved.Installed, moved.Spec.Source, moved.Connectors)
	}
	if _, err := s.Jobs().InstallVersion(ctx, bob, j.ID, j.Version, model.JobInstalled{Workflow: "w1", Version: 1}, nil); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale version change: %v", err)
	}
}

// Withdrawing a workflow removes it and every version; a copy installed
// from it is a job of its own and stays.
func TestDeleteWithdrawsEveryVersion(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	v, err := s.Workflows().Publish(ctx, alice, nightlyWorkflow(), publishedVersion("first"))
	if err != nil {
		t.Fatal(err)
	}
	copied, err := s.Jobs().CreateWith(ctx, model.Actor{Person: "bob"}, newJob("bob", "copy"), store.JobExtras{Installed: &model.JobInstalled{Workflow: v.WorkflowID, Version: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Workflows().Delete(ctx, alice, v.WorkflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Workflows().Version(ctx, v.WorkflowID, 1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("version after delete: %v", err)
	}
	if list, _ := s.Workflows().List(ctx); len(list) != 0 {
		t.Fatalf("List = %+v", list)
	}
	if err := s.Workflows().Delete(ctx, alice, v.WorkflowID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	if j, err := s.Jobs().Get(ctx, copied.ID); err != nil || j.Installed == nil {
		t.Fatalf("copy after delete: %+v, %v", j.Installed, err)
	}
}
