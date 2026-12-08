package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// RunModelUsage is a run's use of the platform model: the requests the
// gateway forwarded for it and the tokens the provider reported for them.
type RunModelUsage struct {
	Requests, TokensIn, TokensOut int64
}

// Tokens is the tokens counted against the run's cap: input and output.
func (u RunModelUsage) Tokens() int64 { return u.TokensIn + u.TokensOut }

// AddModelUsage counts one model request of run, with the tokens in and
// out the provider reported (zero when it reported none), at at. A run that
// does not exist is an error. It is neither audited nor announced.
func (j *Jobs) AddModelUsage(ctx context.Context, runID string, in, out int64, at time.Time) error {
	return j.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		return q.AddRunModelUsage(ctx, sqlcgen.AddRunModelUsageParams{
			RunID: runID, TokensIn: in, TokensOut: out, UpdatedAt: dbtime.From(at),
		})
	})
}

// RunModelUsage is run's model use so far; zero when it made no request.
func (j *Jobs) RunModelUsage(ctx context.Context, runID string) (RunModelUsage, error) {
	row, err := j.s.q.GetRunModelUsage(ctx, runID)
	if errors.Is(err, sql.ErrNoRows) {
		return RunModelUsage{}, nil
	}
	if err != nil {
		return RunModelUsage{}, err
	}
	return runModelUsageOf(row), nil
}

// JobModelUsage is the model use of each of the job's runs that made a
// request, by run id.
func (j *Jobs) JobModelUsage(ctx context.Context, jobID string) (map[string]RunModelUsage, error) {
	rows, err := j.s.q.ListJobRunModelUsage(ctx, jobID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]RunModelUsage, len(rows))
	for _, r := range rows {
		out[r.RunID] = runModelUsageOf(r)
	}
	return out, nil
}

func runModelUsageOf(r sqlcgen.JobRunModelUsage) RunModelUsage {
	return RunModelUsage{Requests: r.Requests, TokensIn: r.TokensIn, TokensOut: r.TokensOut}
}
