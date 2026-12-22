package storetest_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// Each New is a migrated database of its own: a table made in one is not in
// the next, however New prepares them.
func TestNewGivesEachCallItsOwnMigratedDatabase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	first := storetest.New(t)
	if err := first.Ready(ctx); err != nil {
		t.Fatalf("first store is not migrated: %v", err)
	}
	storetest.Exec(t, first, "CREATE TABLE probe (x integer)")
	storetest.Exec(t, first, "INSERT INTO probe (x) VALUES (1)")

	second := storetest.New(t)
	if err := second.Ready(ctx); err != nil {
		t.Fatalf("second store is not migrated: %v", err)
	}
	db, err := store.OpenDB(storetest.ConfigOf(t, second))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "SELECT x FROM probe"); err == nil {
		t.Fatal("the second store sees the table made in the first")
	}
}

// recorder is a test that is not failed by Errorf but notes it, and runs its
// cleanups when asked.
type recorder struct {
	testing.TB
	errs, logs []string
	cleanups   []func()
}

func (r *recorder) Helper()                   {}
func (r *recorder) Cleanup(fn func())         { r.cleanups = append(r.cleanups, fn) }
func (r *recorder) Errorf(f string, a ...any) { r.errs = append(r.errs, fmt.Sprintf(f, a...)) }
func (r *recorder) Logf(f string, a ...any)   { r.logs = append(r.logs, fmt.Sprintf(f, a...)) }

func (r *recorder) end() {
	for i := len(r.cleanups) - 1; i >= 0; i-- {
		r.cleanups[i]()
	}
}

// A test that writes an audit action package audit does not know fails as
// it ends, naming the action and where to add it; one that closed or broke
// its database does not.
func TestAnUnknownAuditActionFailsTheTest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	write := func(t *testing.T, s *store.Store, action string) {
		t.Helper()
		if err := s.Audit().Append(ctx, store.AuditEvent{Actor: "alice", Via: "session", Action: action, ObjectKind: "app"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		do      func(*testing.T, *store.Store)
		errs    int
		skipped bool
	}{
		{"a known action", func(t *testing.T, s *store.Store) { write(t, s, "app.create") }, 0, false},
		{"no action", func(*testing.T, *store.Store) {}, 0, false},
		{"an unknown action", func(t *testing.T, s *store.Store) { write(t, s, "app.teleport"); write(t, s, "app.teleport") }, 1, false},
		{"an unknown action, and the store closed", func(t *testing.T, s *store.Store) { write(t, s, "app.teleport"); _ = s.Close() }, 1, false},
		{"no audit table", func(t *testing.T, s *store.Store) { storetest.Exec(t, s, "DROP TABLE audit_events") }, 0, true},
		{"the file is gone", func(t *testing.T, s *store.Store) {
			_ = s.Close()
			if err := os.Remove(storetest.ConfigOf(t, s).Path); err != nil {
				t.Fatal(err)
			}
		}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.name == "the file is gone" && storetest.Engine() != store.EngineSQLite {
				t.Skip("only SQLite has a file")
			}
			r := &recorder{TB: t}
			s := storetest.New(r)
			tc.do(t, s)
			r.end()
			if len(r.errs) != tc.errs || (len(r.logs) > 0) != tc.skipped {
				t.Fatalf("errors %q, logs %q, want %d errors, skipped %v", r.errs, r.logs, tc.errs, tc.skipped)
			}
			for _, e := range r.errs {
				if !strings.Contains(e, `"app.teleport"`) || !strings.Contains(e, "internal/audit/translate.go") || !strings.Contains(e, "testActions") {
					t.Errorf("the failure %q does not name the action and where to add it", e)
				}
			}
		})
	}
}
