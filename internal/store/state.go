package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// The bounds of one job's state: the most keys, the largest value and the
// most bytes of all its values.
const (
	MaxStateKeys  = 256
	MaxStateValue = 64 << 10
	MaxStateTotal = 1 << 20
)

// StateEntry is one key of a job's state: its JSON value, how many times
// it was written (Rev, from 1) and when it last was.
type StateEntry struct {
	Key       string
	Value     []byte
	Rev       int64
	UpdatedAt time.Time
}

// State is the workflow_state table: each job's runs' own key-value
// store. Its writes are the run's bookkeeping, as a file it writes would
// be, and are not audited.
type State struct{ s *Store }

// State returns the workflow_state table.
func (s *Store) State() *State { return &State{s} }

// Get returns job's key, or ErrNotFound.
func (st *State) Get(ctx context.Context, jobID, key string) (StateEntry, error) {
	row, err := st.s.q.GetState(ctx, sqlcgen.GetStateParams{JobID: jobID, Key: key})
	if errors.Is(err, sql.ErrNoRows) {
		return StateEntry{}, ErrNotFound
	}
	if err != nil {
		return StateEntry{}, err
	}
	return stateOf(row), nil
}

// List returns every key of job's state, by key.
func (st *State) List(ctx context.Context, jobID string) ([]StateEntry, error) {
	rows, err := st.s.q.ListState(ctx, jobID)
	if err != nil {
		return nil, err
	}
	out := make([]StateEntry, len(rows))
	for i, r := range rows {
		out[i] = stateOf(r)
	}
	return out, nil
}

// Set writes value (JSON, checked by the caller) to job's key. With rev,
// it writes only when the key's revision is still *rev (0: the key must
// not exist), else ErrConflict. A value over MaxStateValue, a new key past
// MaxStateKeys, or values past MaxStateTotal in all are ErrLimit.
func (st *State) Set(ctx context.Context, jobID, key string, value []byte, rev *int64) (StateEntry, error) {
	if len(value) > MaxStateValue {
		return StateEntry{}, ErrLimit
	}
	at := now()
	err := st.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		rows, err := q.ListState(ctx, jobID)
		if err != nil {
			return err
		}
		total, have := len(value), int64(-1)
		for _, r := range rows {
			if r.Key == key {
				have = r.Rev
				continue
			}
			total += len(r.Value)
		}
		switch {
		case rev != nil && *rev != max(have, 0):
			return ErrConflict
		case total > MaxStateTotal, have < 0 && len(rows) >= MaxStateKeys:
			return ErrLimit
		case have < 0:
			n, err := q.InsertState(ctx, sqlcgen.InsertStateParams{JobID: jobID, Key: key, Value: string(value), UpdatedAt: dbtime.From(at)})
			if err == nil && n == 0 {
				err = ErrConflict // another write made the key meanwhile
			}
			return err
		}
		n, err := q.UpdateState(ctx, sqlcgen.UpdateStateParams{Value: string(value), UpdatedAt: dbtime.From(at), JobID: jobID, Key: key, Rev: have})
		if err == nil && n == 0 {
			err = ErrConflict
		}
		return err
	})
	if err != nil {
		return StateEntry{}, err
	}
	return st.Get(ctx, jobID, key)
}

// Delete removes job's key; ErrNotFound when there is none.
func (st *State) Delete(ctx context.Context, jobID, key string) error {
	n, err := st.s.q.DeleteState(ctx, sqlcgen.DeleteStateParams{JobID: jobID, Key: key})
	if err == nil && n == 0 {
		err = ErrNotFound
	}
	return err
}

func stateOf(r sqlcgen.WorkflowState) StateEntry {
	return StateEntry{Key: r.Key, Value: []byte(r.Value), Rev: r.Rev, UpdatedAt: r.UpdatedAt.Time()}
}
