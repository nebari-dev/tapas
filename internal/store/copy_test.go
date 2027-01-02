package store_test

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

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

// tableRows are the rows of every table of the SQLite database at path, each
// as text and in order, without what a backup leaves out (the stored agent
// tokens) or a restore changes (the hold on every app, and its version).
func tableRows(t *testing.T, path string) map[string][]string {
	t.Helper()
	db, err := store.OpenDB(store.Config{Engine: store.EngineSQLite, Path: path, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	query := func(q string, args ...any) (out []string) {
		t.Helper()
		rows, err := db.Query(q, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			out = append(out, v)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	all := map[string][]string{}
	for _, table := range query("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT IN ('person_offline_tokens', 'person_offline_revocations')") {
		var cols []string
		for _, c := range query("SELECT name FROM pragma_table_info(?) WHERE NOT (? = 'apps' AND name IN ('restore_hold', 'restore_release_at', 'version'))", table, table) {
			cols = append(cols, `quote("`+c+`")`)
		}
		all[table] = query("SELECT " + strings.Join(cols, " || ',' || ") + ` AS r FROM "` + table + `" ORDER BY r`)
	}
	return all
}

// A checked backup has every row but the agent tokens, and a restore of it
// brings the database back row by row after it was changed.
func TestACheckedBackupRestoresEveryRow(t *testing.T) {
	t.Parallel()
	from, made := filled(t, 3)
	before := tableRows(t, from.Path)
	s, err := store.Open(ctx, store.Config{Engine: from.Engine, Path: from.Path, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "before-postgres-20261230T120000Z.db")
	got, err := s.BackupChecked(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	info, err := os.Stat(file)
	if err != nil || got.Bytes != info.Size() || got.Rows != made-2*3 || got.Tables != len(before)+1 {
		t.Fatalf("backup %+v of %d rows, file %v, %v", got, made, info, err)
	}
	if left, _ := filepath.Glob(filepath.Dir(file) + "/*"); len(left) != 1 {
		t.Errorf("the backup left %q", left)
	}
	db, err := store.OpenDB(from)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"DELETE FROM audit_events", "UPDATE meta SET value = 'other'"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	if err := store.RestoreSQLite(ctx, from.Path, file); err != nil {
		t.Fatal(err)
	}
	after := tableRows(t, from.Path)
	// The restore's own event: it holds the apps.
	if n := len(after["audit_events"]); n != 4 {
		t.Errorf("%d audit events, want the 3 and the restore's", n)
	}
	after["audit_events"] = slices.DeleteFunc(after["audit_events"], func(r string) bool { return !slices.Contains(before["audit_events"], r) })
	if !reflect.DeepEqual(after, before) {
		for table := range before {
			if !slices.Equal(before[table], after[table]) {
				t.Errorf("%s: %d rows became %d, or others", table, len(before[table]), len(after[table]))
			}
		}
	}
	// Nor does the retention of scheduled backups ever delete it.
	if err := store.PruneBackups(filepath.Dir(file), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("pruned: %v", err)
	}
}

// One that cannot be read back never gets its name, and an earlier one is
// never written over.
func TestABackupThatCannotBeReadIsNotKept(t *testing.T) {
	t.Parallel()
	from, _ := filled(t, 1)
	dir := t.TempDir()
	file := filepath.Join(dir, "before-postgres-1.db")
	// Of a backup that was killed: it may hold agent tokens.
	killed := filepath.Join(dir, "before-postgres-0.db.unread.partial")
	if err := os.WriteFile(killed, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(killed, time.Time{}, time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	db, err := store.OpenDB(from)
	if err != nil {
		t.Fatal(err)
	}
	// Reads as written, but not as what the column says.
	if _, err := db.Exec("DELETE FROM goose_db_version"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	s, err := store.Open(ctx, from)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.BackupChecked(ctx, file); err == nil || !strings.Contains(err.Error(), "read back") {
		t.Fatalf("backup = %v", err)
	}
	if left, _ := filepath.Glob(dir + "/*"); len(left) != 0 {
		t.Errorf("it left %q", left)
	}
	if err := os.WriteFile(file, []byte("an earlier one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BackupChecked(ctx, file); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("a second backup = %v", err)
	}
	if b, _ := os.ReadFile(file); string(b) != "an earlier one" {
		t.Error("the earlier backup was written over")
	}
}
