//go:build !local

package jobs

import (
	"context"
	"fmt"
	"time"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// Grants is the broker's view of jobs' grants and runs, over the store: it
// satisfies broker.Jobs (Q40).
type Grants struct {
	db  *store.Store
	now func() time.Time
}

// JobGrants returns the grants of the jobs in db, with now the clock that
// decides whether an approval has ended (nil is time.Now).
func JobGrants(db *store.Store, now func() time.Time) *Grants {
	if now == nil {
		now = time.Now
	}
	return &Grants{db: db, now: now}
}

// Grant is the grant job jobID's run runID makes calls under, with Void
// from GrantVoid as the job is now. It wraps store.ErrNotFound when there
// is no such job, the job is deleted, there is no such run, or the run is
// another job's. A job with no grant has an empty call list.
func (g *Grants) Grant(ctx context.Context, jobID, runID string) (connectors.JobGrant, error) {
	job, err := g.db.Jobs().Get(ctx, jobID)
	if err != nil {
		return connectors.JobGrant{}, fmt.Errorf("grant of job %s: %w", jobID, err)
	}
	if !job.DeletedAt.IsZero() {
		return connectors.JobGrant{}, fmt.Errorf("grant of job %s: deleted: %w", jobID, store.ErrNotFound)
	}
	run, err := g.db.Jobs().Run(ctx, runID)
	if err != nil {
		return connectors.JobGrant{}, fmt.Errorf("grant of job %s: run %s: %w", jobID, runID, err)
	}
	if run.JobID != job.ID {
		return connectors.JobGrant{}, fmt.Errorf("grant of job %s: run %s is another job's: %w", jobID, runID, store.ErrNotFound)
	}
	void, err := GrantVoid(ctx, g.db, &job, g.now())
	if err != nil {
		return connectors.JobGrant{}, err
	}
	out := connectors.JobGrant{
		Job:  policy.Job{Name: job.Name, ID: job.ID},
		Run:  policy.Run{ID: run.ID, Trigger: run.Trigger},
		Void: void,
	}
	if job.Connectors != nil {
		out.Connectors = *job.Connectors
	}
	return out, nil
}

// RunCalls is how many calls of tool the run has had forwarded.
func (g *Grants) RunCalls(ctx context.Context, runID, tool string) (int, error) {
	return g.db.Jobs().RunCalls(ctx, runID, tool)
}

// AddRunCall counts one more call of tool only when the count is still was.
func (g *Grants) AddRunCall(ctx context.Context, jobID, runID, tool string, was int) (bool, error) {
	return g.db.Jobs().AddRunCall(ctx, jobID, runID, tool, was)
}

// Refuse records a call Tapas refused against its run.
func (g *Grants) Refuse(ctx context.Context, r model.RunRefusal) error {
	return g.db.Jobs().RefuseRun(ctx, r)
}

// Log keeps a call of a run for the run's activity.
func (g *Grants) Log(ctx context.Context, c model.RunCallEntry) error {
	return g.db.Jobs().LogRunCall(ctx, c)
}
