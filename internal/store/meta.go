package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// Meta returns a fact about the database itself, or ErrNotFound.
func (s *Store) Meta(ctx context.Context, key string) (string, error) {
	v, err := s.q.GetMeta(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return v, err
}

// SetMeta records a fact about the database itself (not application data, so
// it writes no audit row).
func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	return s.inTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetMeta(ctx, sqlcgen.SetMetaParams{Key: key, Value: value, UpdatedAt: dbtime.From(now())})
	})
}

// AddMeta records a fact only when the key has none yet; false when it had
// one, which it keeps. Replicas that race to make the same fact agree on the
// first one written.
func (s *Store) AddMeta(ctx context.Context, key, value string) (bool, error) {
	var n int64
	err := s.inTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		n, err = q.AddMeta(ctx, sqlcgen.AddMetaParams{Key: key, Value: value, UpdatedAt: dbtime.From(now())})
		return err
	})
	return n == 1, err
}

// SwapMeta changes a fact to value only while it is still was; false when it
// is not (another replica changed it first, or there is none).
func (s *Store) SwapMeta(ctx context.Context, key, was, value string) (bool, error) {
	var n int64
	err := s.inTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		n, err = q.SwapMeta(ctx, sqlcgen.SwapMetaParams{Value: value, UpdatedAt: dbtime.From(now()), Key: key, Value_2: was})
		return err
	})
	return n == 1, err
}
