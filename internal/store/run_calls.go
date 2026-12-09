package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// RunCalls returns how many calls of tool the run has had forwarded, over
// all its attempts: 0 when it has had none.
func (j *Jobs) RunCalls(ctx context.Context, runID, tool string) (int, error) {
	n, err := j.s.q.GetRunCalls(ctx, sqlcgen.GetRunCallsParams{RunID: runID, Tool: tool})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("store: run calls %s %s: %w", runID, tool, err)
	}
	return int(n), nil
}

// AddRunCall counts one more forwarded call of tool for the run, but only
// when the count is still was, the count the caller read: it reports false
// and changes nothing when another writer moved it first. Each case is one
// statement: from 0 an insert that does nothing on a row already there,
// otherwise an update with calls = was in its WHERE. On Postgres a second
// writer waits on the first's row (or key) and then finds its condition no
// longer holds; on SQLite writes do not overlap. So of two writers that read
// the same count exactly one wins. Not audited.
func (j *Jobs) AddRunCall(ctx context.Context, jobID, runID, tool string, was int) (bool, error) {
	var n int64
	var err error
	if was == 0 {
		n, err = j.s.q.InsertRunCall(ctx, sqlcgen.InsertRunCallParams{JobID: jobID, RunID: runID, Tool: tool})
	} else {
		n, err = j.s.q.IncrementRunCall(ctx, sqlcgen.IncrementRunCallParams{RunID: runID, Tool: tool, Calls: int64(was)})
	}
	if err != nil {
		return false, fmt.Errorf("store: add run call %s %s: %w", runID, tool, err)
	}
	return n == 1, nil
}
