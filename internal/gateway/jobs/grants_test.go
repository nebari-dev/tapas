//go:build !local

package jobs_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	jobsapi "github.com/nebari-dev/javo/internal/gateway/jobs"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

var _ broker.Jobs = (*jobsapi.Grants)(nil)

// requestRun adds a manual run of job.
func requestRun(t *testing.T, db *store.Store, owner string, jobID string) model.Run {
	t.Helper()
	run, err := db.Jobs().RequestRun(context.Background(), model.Actor{Person: owner}, jobID, nil)
	if err != nil {
		t.Fatalf("request run: %v", err)
	}
	return run
}

// Grant is the job's grant for a run of it, with the run's trigger and why
// the grant is void, if it is; a job with no grant has none.
func TestGrantIsTheJobsGrantForARunOfIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		change   func(*testing.T, *granted)
		wantVoid string
		// wantTool is the one listed tool, with alice's email stored; ""
		// for no grant at all (zero Connectors).
		wantTool string
	}{
		{"a grant that holds", func(*testing.T, *granted) {}, "", "github__search_issues"},
		{"a void grant", func(t *testing.T, g *granted) { g.setMode(t, "off") }, connectors.VoidToolMode, "github__search_issues"},
		{"a job with no grant", func(t *testing.T, g *granted) {
			j, err := g.db.Jobs().DropConnectors(context.Background(), model.Actor{Person: g.owner.Name}, g.job.ID, g.job.Version)
			if err != nil {
				t.Fatal(err)
			}
			g.job = j
		}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newGranted(t)
			run := requestRun(t, g.db, g.owner.Name, g.job.ID)
			tc.change(t, &g)
			got, err := jobsapi.JobGrants(g.db, nil).Grant(context.Background(), g.job.ID, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Job.ID != g.job.ID || got.Job.Name != "nightly" || got.Run.ID != run.ID || got.Run.Trigger != store.TriggerManual || got.Void != tc.wantVoid {
				t.Errorf("grant = %+v, want void %q", got, tc.wantVoid)
			}
			if tc.wantTool == "" {
				if !reflect.DeepEqual(got.Connectors, model.JobConnectors{}) {
					t.Errorf("connectors = %+v, want none", got.Connectors)
				}
				return
			}
			if len(got.Connectors.Calls) != 1 || got.Connectors.Calls[0].Tool != tc.wantTool || got.Connectors.OwnerEmail != "alice@example.com" {
				t.Errorf("connectors = %+v", got.Connectors)
			}
		})
	}
}

func TestGrantRefusesARunThatIsNotTheJobs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		ids  func(*testing.T, granted) (jobID, runID string)
	}{
		{"no such run", func(_ *testing.T, g granted) (string, string) { return g.job.ID, "no-such-run" }},
		{"another job's run", func(t *testing.T, g granted) (string, string) {
			other, err := g.db.Jobs().Create(context.Background(), model.Actor{Person: g.owner.Name}, &model.Job{
				Namespace: "javo-apps", Name: "other", Owner: g.owner.Name,
				Spec: model.JobSpec{Template: "lab", Engine: "command", Command: []string{"true"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			return g.job.ID, requestRun(t, g.db, g.owner.Name, other.ID).ID
		}},
		{"no such job", func(t *testing.T, g granted) (string, string) {
			return "no-such-job", requestRun(t, g.db, g.owner.Name, g.job.ID).ID
		}},
		{"a deleted job", func(t *testing.T, g granted) (string, string) {
			run := requestRun(t, g.db, g.owner.Name, g.job.ID)
			if err := g.db.Jobs().MarkDeleted(context.Background(), model.Actor{Person: g.owner.Name}, g.job.ID); err != nil {
				t.Fatal(err)
			}
			return g.job.ID, run.ID
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newGranted(t)
			jobID, runID := tc.ids(t, g)
			if _, err := jobsapi.JobGrants(g.db, nil).Grant(context.Background(), jobID, runID); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("err = %v, want store.ErrNotFound", err)
			}
		})
	}
}

// AddRunCall counts a call only at the count the caller read, and
// RunCalls reads the count back: the store's, for the run.
func TestGrantsCountARunsCalls(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newGranted(t)
	run := requestRun(t, g.db, g.owner.Name, g.job.ID)
	grants := jobsapi.JobGrants(g.db, nil)
	const tool = "github__search_issues"
	for _, step := range []struct {
		name      string
		was       int
		wantAdded bool
		wantCount int
	}{
		{"the first call", 0, true, 1},
		{"the second call", 1, true, 2},
		{"at a stale count", 1, false, 2},
	} {
		if ok, err := grants.AddRunCall(ctx, g.job.ID, run.ID, tool, step.was); err != nil || ok != step.wantAdded {
			t.Fatalf("%s: add = %v, %v; want %v", step.name, ok, err, step.wantAdded)
		}
		if n, err := grants.RunCalls(ctx, run.ID, tool); err != nil || n != step.wantCount {
			t.Errorf("%s: run calls = %d, %v; want %d", step.name, n, err, step.wantCount)
		}
	}
}

// Refuse stores the refusal against the run's attempt, as the store's
// RunRefusals reads it back.
func TestGrantsRefuseARunsCall(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		reason reasons.Code
	}{
		{"an owner who must sign in", reasons.OwnerSignInNeeded},
		{"a refused call", reasons.ConnectorCallRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			g := newGranted(t)
			run := requestRun(t, g.db, g.owner.Name, g.job.ID)
			const tool = "github__search_issues"
			r := model.RunRefusal{JobID: g.job.ID, RunID: run.ID, Attempt: "pod-1", At: time.Now().UTC(),
				Reason: string(tc.reason), Tool: tool, Message: "refused"}
			if err := jobsapi.JobGrants(g.db, nil).Refuse(ctx, r); err != nil {
				t.Fatal(err)
			}
			got, err := g.db.Jobs().RunRefusals(ctx, run.ID, "pod-1")
			if err != nil || len(got) != 1 || got[0].Tool != tool || got[0].Reason != r.Reason {
				t.Errorf("refusals = %+v, %v", got, err)
			}
		})
	}
}
