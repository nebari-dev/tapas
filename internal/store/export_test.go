package store

import (
	"context"
	"database/sql"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// DB gives the engine-parity tests the raw handle; no non-test code outside
// this package can reach it.
func (s *Store) DB() *sql.DB { return s.db }

// MigrateTo brings the schema up to version only, for tests of what a later
// migration does to rows written before it.
func (s *Store) MigrateTo(ctx context.Context, version int64) error {
	p, err := s.provider()
	if err != nil {
		return err
	}
	_, err = p.UpTo(ctx, version)
	return err
}

// ForceNextIDs makes the next calls of newID return ids in order (then fall
// back to real ones), for tests that need a collision.
func ForceNextIDs(t interface{ Cleanup(func()) }, ids ...string) {
	orig := newID
	newID = func() string {
		if len(ids) == 0 {
			return orig()
		}
		id := ids[0]
		ids = ids[1:]
		return id
	}
	t.Cleanup(func() { newID = orig })
}

// MigrateDownTo rolls the schema back to version, for tests of a
// migration's Down.
func (s *Store) MigrateDownTo(ctx context.Context, version int64) error {
	p, err := s.provider()
	if err != nil {
		return err
	}
	_, err = p.DownTo(ctx, version)
	return err
}

// PersonLockKey is the advisory lock key of a person's writes.
var PersonLockKey = personLockKey

// MutatePerson runs fn as a write for person with no audit row, for tests
// of the per-person lock.
func (s *Store) MutatePerson(ctx context.Context, person string, fn func() error) error {
	return s.mutatePerson(ctx, model.Actor{System: "test"}, person, func(*sqlcgen.Queries) (effect, error) {
		return effect{}, fn()
	})
}

// DBNowMillis reads the database's clock through the lease-clock fragment.
func (s *Store) DBNowMillis(ctx context.Context) (int64, error) {
	var ms int64
	err := s.db.QueryRowContext(ctx, "SELECT "+s.nowMillisSQL).Scan(&ms)
	return ms, err
}

// FailRestoreRename makes RestoreSQLite's rename to the path to fail with
// err, until the test ends. Tests that use it must not run in parallel.
func FailRestoreRename(t interface{ Cleanup(func()) }, to string, err error) {
	orig := rename
	rename = func(from, dest string) error {
		if dest == to {
			return err
		}
		return orig(from, dest)
	}
	t.Cleanup(func() { rename = orig })
}

// OnBackupStripped runs fn in vacuumInto between the strip of the .partial
// file and its rename, until the test ends. Tests that use it must not run
// in parallel.
func OnBackupStripped(t interface{ Cleanup(func()) }, fn func(partial string)) {
	orig := backupStripped
	backupStripped = fn
	t.Cleanup(func() { backupStripped = orig })
}

// SentQuery is the statement Sent runs for n IDs.
var SentQuery = sentQuery
