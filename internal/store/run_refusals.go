package store

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// maxRunRefusals is how many refusals are kept per run and attempt; later
// ones are in the audit log only.
const maxRunRefusals = 20

// refusalLockPrefix keeps the refusal lock's keys apart from the person
// lock's and any other user of Postgres advisory locks.
const refusalLockPrefix = "javo job run refusals"

// refusalLockKey is the advisory lock key of one run and attempt's
// refusals.
func refusalLockKey(runID, attempt string) int64 {
	return runLockKey(refusalLockPrefix, runID, attempt)
}

// runLockKey is an advisory lock key of something kept per run: FNV-1a
// over prefix and the ids, each after a zero byte. Two keys that collide
// only wait for each other.
func runLockKey(prefix string, ids ...string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(prefix))
	for i, id := range ids {
		if i > 0 {
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte(id))
	}
	return int64(h.Sum64())
}

// RefuseRun records a connector call Tapas refused for a run. Only the
// first maxRunRefusals of a run and attempt are stored; a later one stores
// nothing and is not an error. The count and the insert are one
// transaction that holds the run and attempt's lock (on Postgres an advisory
// lock taken with the statement lockPerson uses; on SQLite the write lock
// every write transaction takes when it begins), so writers at once cannot
// pass the cap together. Not audited: the call's connector.call row is the
// record.
func (j *Jobs) RefuseRun(ctx context.Context, r model.RunRefusal) error {
	lock := func(tx *sql.Tx) error {
		if j.s.personLockSQL == "" {
			return nil
		}
		if _, err := tx.ExecContext(ctx, j.s.personLockSQL, refusalLockKey(r.RunID, r.Attempt)); err != nil {
			return fmt.Errorf("lock run refusals: %w", err)
		}
		return nil
	}
	err := j.s.inTxFirst(ctx, lock, func(q *sqlcgen.Queries) ([]Change, error) {
		n, err := q.CountRunRefusals(ctx, sqlcgen.CountRunRefusalsParams{RunID: r.RunID, Attempt: r.Attempt})
		if err != nil {
			return nil, err
		}
		if n >= maxRunRefusals {
			return nil, nil
		}
		return nil, q.InsertRunRefusal(ctx, sqlcgen.InsertRunRefusalParams{
			ID: newID(), JobID: r.JobID, RunID: r.RunID, Attempt: r.Attempt, At: dbtime.From(r.At),
			Reason: r.Reason, Tool: r.Tool, Message: r.Message,
		})
	})
	if err != nil {
		return fmt.Errorf("store: refuse run %s: %w", r.RunID, err)
	}
	return nil
}

// RunRefusals returns the refusals stored for a run's attempt, oldest first.
func (j *Jobs) RunRefusals(ctx context.Context, runID, attempt string) ([]model.RunRefusal, error) {
	rows, err := j.s.q.ListRunRefusals(ctx, sqlcgen.ListRunRefusalsParams{RunID: runID, Attempt: attempt})
	if err != nil {
		return nil, fmt.Errorf("store: run refusals %s: %w", runID, err)
	}
	out := make([]model.RunRefusal, 0, len(rows))
	for _, row := range rows {
		out = append(out, model.RunRefusal{
			JobID: row.JobID, RunID: row.RunID, Attempt: row.Attempt, At: row.At.Time(),
			Reason: row.Reason, Tool: row.Tool, Message: row.Message,
		})
	}
	return out, nil
}
