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
// gateway forwarded for it, the tokens the provider reported for them, and
// the tokens requests still going hold of its cap.
type RunModelUsage struct {
	Requests, TokensIn, TokensOut, Reserved int64
}

// Tokens is the tokens counted against the run's cap: input and output.
func (u RunModelUsage) Tokens() int64 { return u.TokensIn + u.TokensOut }

// ReserveModelTokens holds amount tokens of run's cap max for one model
// request, when the tokens counted and held stay at most max with it; false,
// holding nothing, when they would not. The check and the hold are one
// statement, so requests at once cannot all pass. A run that does not exist
// is an error. at is when the run's first request was asked.
func (j *Jobs) ReserveModelTokens(ctx context.Context, runID string, amount, max int64, at time.Time) (bool, error) {
	var held bool
	err := j.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.EnsureRunModelUsage(ctx, sqlcgen.EnsureRunModelUsageParams{RunID: runID, UpdatedAt: dbtime.From(at)}); err != nil {
			return err
		}
		n, err := q.ReserveRunModelTokens(ctx, sqlcgen.ReserveRunModelTokensParams{RunID: runID, Amount: amount, MaxTokens: max})
		held = n == 1
		return err
	})
	return held, err
}

// SettleModelUsage ends one model request of run that held amount tokens
// (zero for none): it counts the request with the tokens in and out it used,
// at at, and lets its hold go. A run that does not exist is an error. It is
// neither audited nor announced.
func (j *Jobs) SettleModelUsage(ctx context.Context, runID string, amount, in, out int64, at time.Time) error {
	return j.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.EnsureRunModelUsage(ctx, sqlcgen.EnsureRunModelUsageParams{RunID: runID, UpdatedAt: dbtime.From(at)}); err != nil {
			return err
		}
		_, err := q.SettleRunModelUsage(ctx, sqlcgen.SettleRunModelUsageParams{
			RunID: runID, Amount: amount, TokensIn: in, TokensOut: out, UpdatedAt: dbtime.From(at),
		})
		return err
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
	return RunModelUsage{Requests: r.Requests, TokensIn: r.TokensIn, TokensOut: r.TokensOut, Reserved: r.Reserved}
}
