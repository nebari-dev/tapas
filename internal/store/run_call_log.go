package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// callLogLockPrefix keeps the call log lock's keys apart from the other
// advisory locks.
const callLogLockPrefix = "javo job run call log"

// LogRunCall keeps one connector call a run made, allowed or refused, for
// the run's activity. Only the first model.MaxRunCallEntries of a run are
// kept; a later one stores nothing and is not an error. The count and the
// insert are one transaction that holds the run's lock, as RefuseRun's
// does. Not audited: the call's connector.call row is the record.
func (j *Jobs) LogRunCall(ctx context.Context, c model.RunCallEntry) error {
	asked := c.Asked
	if asked == nil {
		asked = []model.Asked{}
	}
	b, err := json.Marshal(asked)
	if err != nil {
		return fmt.Errorf("store: log run call %s: %w", c.RunID, err)
	}
	lock := func(tx *sql.Tx) error {
		if j.s.personLockSQL == "" {
			return nil
		}
		if _, err := tx.ExecContext(ctx, j.s.personLockSQL, runLockKey(callLogLockPrefix, c.RunID)); err != nil {
			return fmt.Errorf("lock run call log: %w", err)
		}
		return nil
	}
	err = j.s.inTxFirst(ctx, lock, func(q *sqlcgen.Queries) ([]Change, error) {
		n, err := q.CountRunCallLog(ctx, c.RunID)
		if err != nil || n >= model.MaxRunCallEntries {
			return nil, err
		}
		return nil, q.InsertRunCallLog(ctx, sqlcgen.InsertRunCallLogParams{
			ID: newID(), JobID: c.JobID, RunID: c.RunID, Attempt: c.Attempt, At: dbtime.From(c.At),
			Tool: c.Tool, Outcome: c.Outcome, Allowed: c.Allowed, Message: c.Message, Asked: string(b),
		})
	})
	if err != nil {
		return fmt.Errorf("store: log run call %s: %w", c.RunID, err)
	}
	return nil
}

// RunCallLog returns the connector calls kept for a run, over all its
// attempts, oldest first.
func (j *Jobs) RunCallLog(ctx context.Context, runID string) ([]model.RunCallEntry, error) {
	rows, err := j.s.q.ListRunCallLog(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("store: run call log %s: %w", runID, err)
	}
	out := make([]model.RunCallEntry, 0, len(rows))
	for _, r := range rows {
		var asked []model.Asked
		if err := json.Unmarshal([]byte(r.Asked), &asked); err != nil {
			return nil, fmt.Errorf("store: run call log %s: asked of %s: %w", runID, r.ID, err)
		}
		if len(asked) == 0 {
			asked = nil
		}
		out = append(out, model.RunCallEntry{
			JobID: r.JobID, RunID: r.RunID, Attempt: r.Attempt, At: r.At.Time(), Tool: r.Tool,
			Outcome: r.Outcome, Allowed: r.Allowed, Message: r.Message, Asked: asked,
		})
	}
	return out, nil
}
