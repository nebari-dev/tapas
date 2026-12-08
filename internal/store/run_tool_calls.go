package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// RunToolCall is how many of a run's calls of one connector tool ended with
// Outcome (the outcome of their connector.call audit rows), and when the
// newest was.
type RunToolCall struct {
	Connector, Tool, Outcome string
	Calls                    int64
	LastAt                   time.Time
}

// CallNotConnected is the outcome of a call made while the job's owner had
// no usable connection to the connector: the controller fails the run.
const CallNotConnected = "not_connected"

// CountToolCall counts one call of connector's tool by run that ended with
// outcome, at at. A run that does not exist is an error. It is neither
// audited nor announced: the call's own audit row is.
func (j *Jobs) CountToolCall(ctx context.Context, runID, connector, tool, outcome string, at time.Time) error {
	return j.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		return q.CountRunToolCall(ctx, sqlcgen.CountRunToolCallParams{
			RunID: runID, Connector: connector, Tool: tool, Outcome: outcome, LastAt: dbtime.From(at),
		})
	})
}

// RunToolCalls are run's counted calls, by connector, tool and outcome.
func (j *Jobs) RunToolCalls(ctx context.Context, runID string) ([]RunToolCall, error) {
	rows, err := j.s.q.ListRunToolCalls(ctx, runID)
	if err != nil {
		return nil, err
	}
	out := make([]RunToolCall, len(rows))
	for i, r := range rows {
		out[i] = runToolCallOf(r)
	}
	return out, nil
}

// JobToolCalls are the counted calls of each of the job's runs, by run id.
func (j *Jobs) JobToolCalls(ctx context.Context, jobID string) (map[string][]RunToolCall, error) {
	rows, err := j.s.q.ListJobRunToolCalls(ctx, jobID)
	if err != nil {
		return nil, err
	}
	out := map[string][]RunToolCall{}
	for _, r := range rows {
		out[r.RunID] = append(out[r.RunID], runToolCallOf(r))
	}
	return out, nil
}

// RunByHandle is the job's run the executor knows as handle, or
// ErrNotFound.
func (j *Jobs) RunByHandle(ctx context.Context, jobID, handle string) (model.Run, error) {
	if handle == "" {
		return model.Run{}, ErrNotFound
	}
	row, err := j.s.q.GetRunByHandle(ctx, sqlcgen.GetRunByHandleParams{JobID: jobID, Handle: handle})
	if errors.Is(err, sql.ErrNoRows) {
		return model.Run{}, ErrNotFound
	}
	if err != nil {
		return model.Run{}, err
	}
	return runOf(row)
}

// LiveRun is the job jobID and its run the executor knows as handle, while
// the job exists, is not deleted, and that run is recorded Running with no
// finish time; ErrNotFound otherwise. It is how a call from a job's run (to
// the connector broker or the model endpoint) is believed.
func (j *Jobs) LiveRun(ctx context.Context, jobID, handle string) (model.Job, model.Run, error) {
	job, err := j.Get(ctx, jobID)
	switch {
	case err != nil:
		return model.Job{}, model.Run{}, err
	case !job.DeletedAt.IsZero():
		return model.Job{}, model.Run{}, ErrNotFound
	}
	run, err := j.RunByHandle(ctx, jobID, handle)
	switch {
	case err != nil:
		return model.Job{}, model.Run{}, err
	case run.Outcome != model.RunOutcomeRunning || !run.FinishTime.IsZero():
		return model.Job{}, model.Run{}, ErrNotFound
	}
	return job, run, nil
}

func runToolCallOf(r sqlcgen.JobRunToolCall) RunToolCall {
	return RunToolCall{Connector: r.Connector, Tool: r.Tool, Outcome: r.Outcome, Calls: r.Calls, LastAt: r.LastAt.Time()}
}
