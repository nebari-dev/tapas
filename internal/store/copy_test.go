package store_test

import (
	"bytes"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// filled is a SQLite database with rows in every table (storetest.Fill), and
// how many.
func filled(t *testing.T, rows int) (cfg store.Config, made int) {
	t.Helper()
	cfg = store.Config{Engine: store.EngineSQLite, Path: filepath.Join(t.TempDir(), "javo.db")}
	s, err := store.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return cfg, storetest.Fill(t, cfg, rows)
}

func postgres(t *testing.T) (*store.Store, *sql.DB) {
	t.Helper()
	if storetest.Engine() != store.EnginePostgres {
		t.Skip("copies into Postgres: run make test-db")
	}
	s := storetest.New(t)
	db, err := store.OpenDB(storetest.ConfigOf(t, s))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return s, db
}

func count(t *testing.T, db *sql.DB, table string) (n int) {
	t.Helper()
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Every row of every table arrives as it was, and a dry run leaves nothing.
func TestCopySQLiteBringsEveryRow(t *testing.T) {
	t.Parallel()
	to, db := postgres(t)
	from, made := filled(t, 3)
	dry, err := to.CopySQLite(ctx, from.Path, true)
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, "people"); n != 0 {
		t.Fatalf("the dry run left %d people", n)
	}
	got, err := to.CopySQLite(ctx, from.Path, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != dry || got.Rows != made || got.Tables < 40 {
		t.Fatalf("copied %+v, dry run %+v", got, dry)
	}
	if n := count(t, db, "people"); n != 3 {
		t.Fatalf("%d people, want 3", n)
	}
	src, err := store.OpenDB(from)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	for _, q := range []string{"SELECT payload FROM slack_events ORDER BY event_id", "SELECT progress FROM slack_events ORDER BY event_id"} {
		var a, b []byte
		if err := src.QueryRow(q).Scan(&a); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(q).Scan(&b); err != nil || !bytes.Equal(a, b) {
			t.Errorf("%s: %q became %q, %v", q, a, b, err)
		}
	}
}

// A database that has rows is left alone.
func TestCopySQLiteRefusesADatabaseInUse(t *testing.T) {
	t.Parallel()
	to, db := postgres(t)
	if err := to.SetMeta(ctx, "greeting", "hello"); err != nil {
		t.Fatal(err)
	}
	had := count(t, db, "people")
	from, _ := filled(t, 1)
	if _, err := to.CopySQLite(ctx, from.Path, false); err == nil || !strings.Contains(err.Error(), "has rows already") {
		t.Fatalf("copy over rows = %v", err)
	}
	if n := count(t, db, "people"); n != had {
		t.Fatalf("%d people, had %d", n, had)
	}
}

// One of another version, or that a server has open, is not copied.
func TestCopySQLiteRefusesASourceItCannotTrust(t *testing.T) {
	t.Parallel()
	to, _ := postgres(t)
	open, _ := filled(t, 1)
	s, err := store.Open(ctx, open)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := to.CopySQLite(ctx, open.Path, false); err == nil || !strings.Contains(err.Error(), "open by another process") {
		t.Errorf("copy of an open database = %v", err)
	}
	old, _ := filled(t, 1)
	db, err := store.OpenDB(old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM goose_db_version WHERE version_id = (SELECT MAX(version_id) FROM goose_db_version)"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if _, err := to.CopySQLite(ctx, old.Path, false); err == nil || !strings.Contains(err.Error(), "javo db upgrade") {
		t.Errorf("copy of an older database = %v", err)
	}
	if _, err := to.CopySQLite(ctx, filepath.Join(t.TempDir(), "typo.db"), false); err == nil {
		t.Error("copied a file that does not exist")
	}
}

// What is written into the copy by something else fails the check, and
// nothing is kept.
func TestCopySQLiteChecksWhatArrived(t *testing.T) {
	t.Parallel()
	to, db := postgres(t)
	for _, q := range []string{
		"CREATE FUNCTION spoil() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.payload := 'other'; RETURN NEW; END $$",
		"CREATE TRIGGER spoil BEFORE INSERT ON slack_events FOR EACH ROW EXECUTE FUNCTION spoil()",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	from, _ := filled(t, 2)
	if _, err := to.CopySQLite(ctx, from.Path, false); err == nil || !strings.Contains(err.Error(), "slack_events") {
		t.Fatalf("a changed row passed: %v", err)
	}
	if n := count(t, db, "people"); n != 0 {
		t.Fatalf("%d people were kept", n)
	}
}
