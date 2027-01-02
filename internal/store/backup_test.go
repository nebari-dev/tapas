package store_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"modernc.org/sqlite"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// envPGContainer names the running Postgres container make test-db started;
// the dump and restore tools run inside it, from the pinned image.
const envPGContainer = "JAVO_TEST_PG_CONTAINER"

// backupAndRestore takes a backup of the database s lives on, with the same
// tool an install uses for the engine (VACUUM INTO for SQLite, pg_dump from
// the pinned image for Postgres), restores it into a fresh database and
// returns a store opened on the copy.
func backupAndRestore(t *testing.T, s *store.Store, cfg store.Config) *store.Store {
	t.Helper()
	if cfg.Engine == store.EngineSQLite {
		file := filepath.Join(t.TempDir(), "backup.db")
		if err := s.Backup(ctx, file); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "restored.db")
		if err := store.RestoreSQLite(ctx, target, file); err != nil {
			t.Fatal(err)
		}
		return storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: target})
	}
	container := os.Getenv(envPGContainer)
	if container == "" {
		t.Fatalf("%s is not set: run make test-db", envPGContainer)
	}
	dump := pgTool(t, container, nil, "pg_dump", "--format=custom", "--dbname", containerDSN(t, cfg.DSN))
	fresh, cleanup, err := storetest.FreshConfig(ctx, store.EnginePostgres, os.Getenv("JAVO_TEST_PG_DSN"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	pgTool(t, container, dump, "pg_restore", "--no-owner", "--dbname", containerDSN(t, fresh.DSN))
	return storetest.Open(t, fresh)
}

// containerDSN is dsn as the container itself reaches the server.
func containerDSN(t *testing.T, dsn string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Host = "127.0.0.1:5432"
	return u.String()
}

func pgTool(t *testing.T, container string, stdin []byte, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("docker", append([]string{"exec", "-i", container}, args...)...)
	cmd.Stdin = bytes.NewReader(stdin)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s: %v: %s", args[0], err, stderr.String())
	}
	return out.Bytes()
}

func TestBackupUnderWriteLoad(t *testing.T) {
	t.Parallel()
	cfg := storetest.Config(t)
	s := storetest.Open(t, cfg)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var before []string
	for i := range 30 {
		name := fmt.Sprintf("before-%02d", i)
		createApp(t, s, "alice", name)
		before = append(before, name)
	}

	// The writer commits as fast as it can. Its errors are kept: a backup that
	// made writers fail (SQLITE_BUSY) must fail the test.
	var (
		writes    atomic.Int64
		writerErr atomic.Value // error
		stop      = make(chan struct{})
		wg        sync.WaitGroup
	)
	wg.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := s.Apps().Create(ctx, alice, newApp("alice", fmt.Sprintf("during-%04d", i))); err != nil {
				writerErr.Store(err)
				return
			}
			writes.Add(1)
		}
	})
	// Start only once a concurrent write has committed.
	waitFor(t, func() bool { return writes.Load() > 0 || writerErr.Load() != nil })

	// A backup of a small database can end between two writes, so take
	// backups until one demonstrably overlapped a committed write.
	var restored *store.Store
	overlapped := false
	for attempt := 0; attempt < 25 && !overlapped; attempt++ {
		start := writes.Load()
		restored = backupAndRestore(t, s, cfg)
		overlapped = writes.Load() > start
	}
	close(stop)
	wg.Wait()

	if err, _ := writerErr.Load().(error); err != nil {
		t.Fatalf("a write failed while backups ran: %v", err)
	}
	if !overlapped {
		t.Fatal("no write committed while a backup was running, so the test proved nothing")
	}
	if err := restored.Ready(ctx); err != nil {
		t.Fatalf("restored database is not ready: %v", err)
	}
	apps, err := restored.Apps().ListAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range apps {
		got = append(got, a.Name)
	}
	for _, name := range before {
		if !slices.Contains(got, name) {
			t.Errorf("restored database lacks %s, committed before the backup started", name)
		}
	}
}

func TestRestoreRefusesOpenDatabase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := store.Config{Engine: store.EngineSQLite, Path: filepath.Join(dir, "javo.db")}
	s := storetest.Open(t, cfg)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	createApp(t, s, "alice", "lab")
	file := filepath.Join(dir, "backup.db")
	if err := s.Backup(ctx, file); err != nil {
		t.Fatal(err)
	}
	createApp(t, s, "alice", "later")

	err := store.RestoreSQLite(ctx, cfg.Path, file)
	if !errors.Is(err, store.ErrDatabaseInUse) {
		t.Fatalf("restore over an open database = %v, want ErrDatabaseInUse", err)
	}
	apps, err := s.Apps().ListAll(ctx)
	if err != nil || len(apps) != 2 {
		t.Fatalf("the open database lost data after a refused restore: %d apps, %v", len(apps), err)
	}

	// Once nothing has it open the same restore works and drops the later app.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreSQLite(ctx, cfg.Path, file); err != nil {
		t.Fatalf("restore with the database closed: %v", err)
	}
	again := storetest.Open(t, cfg)
	apps, err = again.Apps().ListAll(ctx)
	if err != nil || len(apps) != 1 || apps[0].Name != "lab" {
		t.Fatalf("after restore apps = %v, %v; want only lab", apps, err)
	}
	// Restored apps wait for an admin, so they do not all start at once.
	if apps[0].RestoreHold != "backup.db" || !apps[0].Held(time.Now()) {
		t.Fatalf("restored app hold = %q, want held under backup.db", apps[0].RestoreHold)
	}
}

func TestRestoreRefusesAFileThatIsNotADatabase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	junk := filepath.Join(dir, "junk.db")
	if err := os.WriteFile(junk, []byte("this is not a database file at all, not even close"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "javo.db")
	if err := store.RestoreSQLite(ctx, target, junk); err == nil {
		t.Fatal("restore accepted a file that is not a database")
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatal("a refused restore left a database behind")
	}
}

func TestRestoreRefusesADatabaseWithoutTheJavoSchema(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.db")
	db, err := sql.Open("sqlite", "file:"+empty)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE unrelated (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	target := filepath.Join(dir, "javo.db")
	s := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: target})
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreSQLite(ctx, target, empty); err == nil {
		t.Fatal("restore accepted a database with no javo schema")
	}
	if _, err := os.Stat(target + ".before-restore"); err == nil {
		t.Fatal("a refused restore moved the real database aside")
	}
	again := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: target})
	if err := again.Ready(ctx); err != nil {
		t.Fatalf("real database damaged by a refused restore: %v", err)
	}
}

func TestBackupRefusesPostgres(t *testing.T) {
	t.Parallel()
	if storetest.Engine() != store.EnginePostgres {
		t.Skip("engine under test is not postgres")
	}
	s := storetest.New(t)
	err := s.Backup(ctx, filepath.Join(t.TempDir(), "x.db"))
	if err == nil || !strings.Contains(err.Error(), "pg_dump") {
		t.Fatalf("Backup on postgres = %v, want an error pointing to pg_dump", err)
	}
}

func TestBackupRetention(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	base := time.Date(2026, 10, 1, 3, 0, 0, 0, time.UTC)
	var names []string
	for i := range 5 {
		n := store.BackupName(base.Add(time.Duration(i) * time.Hour))
		names = append(names, n)
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(other, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := store.PruneBackups(dir, 3); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	slices.Sort(left)
	want := append(slices.Clone(names[2:]), "notes.txt")
	slices.Sort(want)
	if !slices.Equal(left, want) {
		t.Fatalf("left %v, want the three newest backups and the unrelated file %v", left, want)
	}
}

func TestScheduledBackupsRunAndPrune(t *testing.T) {
	t.Parallel()
	cfg := store.Config{Engine: store.EngineSQLite, Path: filepath.Join(t.TempDir(), "javo.db")}
	s := storetest.Open(t, cfg)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	createApp(t, s, "alice", "lab")
	dir := t.TempDir()

	// Stops once three backups were written and pruned; the timeout only
	// bounds a broken run, so a slow machine cannot fail the test.
	var written []string
	runCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	err := s.RunBackups(runCtx, store.BackupPlan{Schedule: "@every 1s", Dir: dir, Keep: 2, After: func(_ context.Context, file string) {
		if written = append(written, file); len(written) == 3 {
			cancel()
		}
	}})
	if err != nil {
		t.Fatalf("RunBackups = %v, want nil when its context ends", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, e := range entries {
		left = append(left, filepath.Join(dir, e.Name()))
	}
	if len(written) != 3 || !slices.Equal(left, written[1:]) {
		t.Fatalf("left %v of the backups written %v, want the two newest of three", left, written)
	}
	newest := left[1]
	target := filepath.Join(t.TempDir(), "javo.db")
	if err := store.RestoreSQLite(ctx, target, newest); err != nil {
		t.Fatal(err)
	}
	apps, err := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: target}).Apps().ListAll(ctx)
	if err != nil || len(apps) != 1 {
		t.Fatalf("newest scheduled backup holds %d apps, %v; want 1", len(apps), err)
	}
}

// Each scheduled backup, once written and pruned, is handed to the plan's
// After (the copy to the bucket), with the file's full name.
func TestScheduledBackupsAreHandedOn(t *testing.T) {
	t.Parallel()
	cfg := store.Config{Engine: store.EngineSQLite, Path: filepath.Join(t.TempDir(), "javo.db")}
	s := storetest.Open(t, cfg)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	var mu sync.Mutex
	var got []string
	// Stops once two backups were handed on; the timeout only bounds a
	// broken run, so a slow machine cannot fail the test.
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err := s.RunBackups(runCtx, store.BackupPlan{Schedule: "@every 1s", Dir: dir, Keep: 5, After: func(_ context.Context, file string) {
		if _, err := os.Stat(file); err != nil {
			t.Errorf("handed %s, which is not there: %v", file, err)
		}
		mu.Lock()
		got = append(got, file)
		if len(got) == 2 {
			cancel()
		}
		mu.Unlock()
	}})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	files, err := store.ListBackups(dir)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, f := range files {
		want = append(want, filepath.Join(dir, f.Name))
	}
	slices.Sort(want)
	if len(got) < 2 || !slices.Equal(got, want) {
		t.Fatalf("handed on %v, want each backup written, %v", got, want)
	}
}

func TestBackupPlanRejectsABadSchedule(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	err := s.RunBackups(ctx, store.BackupPlan{Schedule: "not a cron", Dir: t.TempDir(), Keep: 1})
	if err == nil {
		t.Fatal("RunBackups accepted a schedule that does not parse")
	}
}

// waitFor polls cond until it holds or two seconds pass.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 2s")
		}
		time.Sleep(time.Millisecond)
	}
}

// The sealed values the token tests store: distinctive, so a search of a
// file's raw bytes finds them wherever SQLite left them.
const (
	liveSealed    = "v1.LIVE-SEALED-alice-5f3c9a1e7b2d4c608e1f"
	waitingSealed = "v1.WAITING-SEALED-bob-a83d2f6c19e04b7d5c2a"
)

// seedAgentAccess gives s a live offline token (alice), a waiting revocation
// (bob) and a block (carol), and an app, so every kind of row is there.
func seedAgentAccess(t *testing.T, s *store.Store) {
	t.Helper()
	createApp(t, s, "alice", "lab")
	tokens := s.OfflineTokens()
	if _, err := tokens.Put(ctx, "alice", liveSealed); err != nil {
		t.Fatal(err)
	}
	if _, err := tokens.Put(ctx, "bob", waitingSealed); err != nil {
		t.Fatal(err)
	}
	if _, err := tokens.MarkRevoking(ctx, model.Actor{Person: "admin"}, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tokens.Block(ctx, model.Actor{Person: "admin"}, "carol"); err != nil {
		t.Fatal(err)
	}
}

// refuseTokenDeletes makes every DELETE from person_offline_tokens in the
// database fail. A trigger is part of the schema, so VACUUM INTO copies it
// into a backup file too.
func refuseTokenDeletes(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.ExecContext(ctx, `CREATE TRIGGER refuse_token_deletes BEFORE DELETE ON person_offline_tokens
		BEGIN SELECT RAISE(ABORT, 'token rows kept by the test'); END`)
	if err != nil {
		t.Fatal(err)
	}
}

// fileRows counts the rows of each table in the SQLite file, opened
// read-only; a table that is not there is left out of the map.
func fileRows(t *testing.T, file string) map[string]int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+file+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table'")
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, n := range tables {
		var c int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM "`+n+`"`).Scan(&c); err != nil {
			t.Fatal(err)
		}
		counts[n] = c
	}
	return counts
}

func fileHolds(t *testing.T, file, value string) bool {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Contains(raw, []byte(value))
}

func mustNotExist(t *testing.T, files ...string) {
	t.Helper()
	for _, f := range files {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is there (stat: %v), want none", filepath.Base(f), err)
		}
	}
}

// A backup file holds no offline token, live or waiting, in a row or in a
// free page, and keeps every other row (Q81, Q95).
func TestBackupHoldsNoOfflineToken(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := store.Config{Engine: store.EngineSQLite, Path: filepath.Join(dir, "javo.db")}
	s := storetest.Open(t, cfg)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	seedAgentAccess(t, s)

	// Not blind: a plain copy of the same database holds both values.
	plain := filepath.Join(dir, "plain.db")
	if _, err := s.DB().ExecContext(ctx, "VACUUM INTO ?", plain); err != nil {
		t.Fatal(err)
	}
	if !fileHolds(t, plain, liveSealed) || !fileHolds(t, plain, waitingSealed) {
		t.Fatal("test is blind: a plain copy of the database does not hold the sealed values")
	}

	readOnly := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: cfg.Path, ReadOnly: true})
	tests := []struct {
		name string
		from *store.Store
	}{
		{"the store the server runs", s},
		{"a store opened read-only, as javo db backup opens it", readOnly},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(dir, fmt.Sprintf("backup-%d.db", i))
			if err := tc.from.Backup(ctx, file); err != nil {
				t.Fatal(err)
			}
			mustNotExist(t, file+".partial", file+"-wal", file+"-journal")
			rows := fileRows(t, file)
			for table, want := range map[string]int{
				"person_offline_tokens": 0, "person_offline_revocations": 0,
				"person_agent_blocks": 1, "apps": 1,
			} {
				if got, ok := rows[table]; !ok || got != want {
					t.Errorf("%s has %d rows (there: %v), want %d", table, got, ok, want)
				}
			}
			if fileHolds(t, file, liveSealed) || fileHolds(t, file, waitingSealed) {
				t.Error("the backup file holds a sealed value's bytes")
			}

			err := store.ReadBackup(ctx, file, func(b *store.Store) error {
				if blocked, err := b.OfflineTokens().Blocked(ctx, "carol"); err != nil || !blocked {
					return fmt.Errorf("carol blocked = %v, %v; want the block kept", blocked, err)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("ReadBackup: %v", err)
			}
			target := filepath.Join(t.TempDir(), "javo.db")
			if err := store.RestoreSQLite(ctx, target, file); err != nil {
				t.Fatalf("RestoreSQLite: %v", err)
			}
			if err := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: target}).Ready(ctx); err != nil {
				t.Fatalf("restored database is not ready: %v", err)
			}
		})
	}

	if tok, err := s.OfflineTokens().Get(ctx, "alice"); err != nil || tok.Sealed != liveSealed {
		t.Fatalf("live row after the backups = %+v, %v; want it untouched", tok, err)
	}
}

// A backup whose token table cannot be emptied is not written at all, under
// either name (Q81).
func TestBackupThatCannotBeEmptiedIsNotWritten(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: filepath.Join(dir, "javo.db")})
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	seedAgentAccess(t, s)
	refuseTokenDeletes(t, s.DB())

	file := filepath.Join(dir, "backup.db")
	err := s.Backup(ctx, file)
	if err == nil {
		t.Fatal("Backup = nil, want the strip's error")
	}
	if strings.Contains(err.Error(), liveSealed) || strings.Contains(err.Error(), waitingSealed) {
		t.Fatalf("error %q holds a sealed value", err)
	}
	mustNotExist(t, file, file+".partial", file+".partial-wal", file+".partial-journal")
}

// A database from before migration 00029 has no token table; its backup is
// written as before.
func TestBackupFromBeforeTheTokenTables(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: filepath.Join(dir, "javo.db")})
	if err := s.MigrateTo(ctx, 28); err != nil {
		t.Fatal(err)
	}
	createApp(t, s, "alice", "lab")
	file := filepath.Join(dir, "backup.db")
	if err := s.Backup(ctx, file); err != nil {
		t.Fatal(err)
	}
	rows := fileRows(t, file)
	if _, ok := rows["person_offline_tokens"]; ok {
		t.Fatal("the backup has a token table its database did not have")
	}
	if rows["apps"] != 1 {
		t.Fatalf("backup has %d apps, want 1", rows["apps"])
	}
}

// RestoreSQLite keeps the database it replaces as <target>.before-restore
// with no offline token in it (Q84); when that cannot be done the restore
// still finishes and the error says so (Q86).
func TestRestoreKeepsNoOfflineTokenAside(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// prepare fills the live database at path, takes a backup of it into
		// backup, and leaves the database closed.
		prepare func(t *testing.T, path, backup string)
		check   func(t *testing.T, target string, err error)
	}{
		{
			name: "the replaced database is emptied of tokens and keeps the rest",
			prepare: func(t *testing.T, path, backup string) {
				s := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: path})
				if err := s.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
				seedAgentAccess(t, s)
				if err := s.Backup(ctx, backup); err != nil {
					t.Fatal(err)
				}
				// Left in write-ahead-log mode, as the server leaves it.
				var mode string
				if err := s.DB().QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
					t.Fatalf("journal mode %q, %v; want the test to start from wal", mode, err)
				}
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			},
			check: func(t *testing.T, target string, err error) {
				if err != nil {
					t.Fatalf("RestoreSQLite = %v, want nil", err)
				}
				aside := target + ".before-restore"
				rows := fileRows(t, aside)
				for table, want := range map[string]int{
					"person_offline_tokens": 0, "person_offline_revocations": 0,
					"person_agent_blocks": 1, "apps": 1,
				} {
					if got, ok := rows[table]; !ok || got != want {
						t.Errorf("before-restore: %s has %d rows (there: %v), want %d", table, got, ok, want)
					}
				}
				if fileHolds(t, aside, liveSealed) || fileHolds(t, aside, waitingSealed) {
					t.Error("before-restore holds a sealed value's bytes")
				}
				mustNotExist(t, aside+"-wal", aside+"-journal", target+"-journal", target+".restoring")
				restored := fileRows(t, target)
				if restored["person_offline_tokens"] != 0 || restored["person_offline_revocations"] != 0 {
					t.Errorf("restored database holds token rows: %v", restored)
				}

				// Putting the file back gives a working database.
				back := filepath.Join(t.TempDir(), "javo.db")
				if err := os.Rename(aside, back); err != nil {
					t.Fatal(err)
				}
				if err := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: back}).Ready(ctx); err != nil {
					t.Fatalf("before-restore put back is not ready: %v", err)
				}
			},
		},
		{
			name: "a replaced database from before migration 00029 is kept as it was",
			prepare: func(t *testing.T, path, backup string) {
				s := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: path})
				if err := s.MigrateTo(ctx, 28); err != nil {
					t.Fatal(err)
				}
				createApp(t, s, "alice", "lab")
				if err := s.Backup(ctx, backup); err != nil {
					t.Fatal(err)
				}
				// Out of write-ahead-log mode before the bytes are kept, so
				// that the restore's own switch (ensureUnused) changes none.
				if _, err := s.DB().ExecContext(ctx, "PRAGMA journal_mode=DELETE"); err != nil {
					t.Fatal(err)
				}
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path+".want", raw, 0o600); err != nil {
					t.Fatal(err)
				}
			},
			check: func(t *testing.T, target string, err error) {
				if err != nil {
					t.Fatalf("RestoreSQLite = %v, want nil", err)
				}
				want, _ := os.ReadFile(target + ".want")
				got, rerr := os.ReadFile(target + ".before-restore")
				if rerr != nil || !bytes.Equal(got, want) {
					t.Fatalf("before-restore differs from the database it replaced (read error %v)", rerr)
				}
			},
		},
		{
			name: "a strip that fails still restores and names the file",
			prepare: func(t *testing.T, path, backup string) {
				s := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: path})
				if err := s.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
				seedAgentAccess(t, s)
				if err := s.Backup(ctx, backup); err != nil {
					t.Fatal(err)
				}
				refuseTokenDeletes(t, s.DB())
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			},
			check: func(t *testing.T, target string, err error) {
				aside := target + ".before-restore"
				if err == nil {
					t.Fatal("RestoreSQLite = nil, want the error that names the kept file")
				}
				msg := err.Error()
				for _, want := range []string{aside, "restore is done", "delete", "do not run the restore again"} {
					if !strings.Contains(msg, want) {
						t.Errorf("error %q does not hold %q", msg, want)
					}
				}
				if strings.Contains(msg, liveSealed) || strings.Contains(msg, waitingSealed) {
					t.Errorf("error %q holds a sealed value", msg)
				}
				var sqliteErr *sqlite.Error
				if !errors.As(err, &sqliteErr) || !strings.Contains(sqliteErr.Error(), "token rows kept by the test") {
					t.Errorf("error %v does not wrap the strip's error", err)
				}
				if rows := fileRows(t, aside); rows["person_offline_tokens"] != 1 {
					t.Errorf("before-restore has %d token rows, want the stored row kept", rows["person_offline_tokens"])
				}
				mustNotExist(t, target+".restoring", target+"-journal")
				s := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: target})
				if err := s.Ready(ctx); err != nil {
					t.Fatalf("restored database is not ready: %v", err)
				}
				if _, err := s.OfflineTokens().Get(ctx, "alice"); !errors.Is(err, store.ErrNotFound) {
					t.Errorf("restored database: alice's token = %v, want ErrNotFound", err)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			target := filepath.Join(dir, "javo.db")
			backup := filepath.Join(dir, "backup.db")
			tc.prepare(t, target, backup)
			tc.check(t, target, store.RestoreSQLite(ctx, target, backup))
		})
	}
}

// Each way a restore can end after the strip's error is held says only what
// is true: "done" and "delete" only when the restore finished, since
// otherwise <target>.before-restore can be the only copy of the database
// (Q86). Not parallel: it replaces RestoreSQLite's rename.
func TestRestoreErrorsAfterAHeldStrip(t *testing.T) {
	errRename := errors.New("rename refused by the test")
	tests := []struct {
		name         string
		stripFails   bool
		failRenameTo func(target string) string // "" means no rename fails
		check        func(t *testing.T, target string, err error)
	}{
		{
			name:       "the strip fails and the restore finishes",
			stripFails: true,
			check: func(t *testing.T, target string, err error) {
				mustSay(t, err, target+".before-restore", "restore is done", "delete that file", "do not run the restore again")
				mustWrapStripError(t, err)
				if _, serr := os.Stat(target); serr != nil {
					t.Errorf("the restored database is not under the target name: %v", serr)
				}
			},
		},
		{
			name:         "the strip fails and the restored copy cannot take the target name",
			stripFails:   true,
			failRenameTo: func(target string) string { return target },
			check: func(t *testing.T, target string, err error) {
				aside := target + ".before-restore"
				mustSay(t, err, aside, "may still hold stored agent tokens")
				mustNotSay(t, err, "done", "delete")
				mustWrapStripError(t, err)
				if !errors.Is(err, errRename) {
					t.Errorf("error %v does not wrap the rename's error", err)
				}
				// The file the error names is the only copy of the database.
				if rows := fileRows(t, aside); rows["person_offline_tokens"] != 1 || rows["apps"] != 1 {
					t.Errorf("before-restore rows = %v, want the replaced database whole", rows)
				}
				mustNotExist(t, target)
			},
		},
		{
			name:         "the strip succeeds and the restored copy cannot take the target name",
			failRenameTo: func(target string) string { return target },
			check: func(t *testing.T, target string, err error) {
				if !errors.Is(err, errRename) {
					t.Fatalf("error %v does not wrap the rename's error", err)
				}
				mustNotSay(t, err, "done", "delete", "token")
			},
		},
		{
			// The strip would succeed, so a strip run before the rename would
			// show as an emptied live database.
			name:         "the replaced database cannot be renamed, so nothing is stripped",
			failRenameTo: func(target string) string { return target + ".before-restore" },
			check: func(t *testing.T, target string, err error) {
				if !errors.Is(err, errRename) {
					t.Fatalf("error %v does not wrap the rename's error", err)
				}
				mustNotSay(t, err, "done", "delete", "token")
				// The live database was not touched: it keeps its token row.
				if rows := fileRows(t, target); rows["person_offline_tokens"] != 1 {
					t.Errorf("live database has %d token rows, want its row kept", rows["person_offline_tokens"])
				}
				mustNotExist(t, target+".before-restore", target+".restoring")
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "javo.db")
			backup := filepath.Join(dir, "backup.db")
			s := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: target})
			if err := s.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			seedAgentAccess(t, s)
			if err := s.Backup(ctx, backup); err != nil {
				t.Fatal(err)
			}
			if tc.stripFails {
				refuseTokenDeletes(t, s.DB())
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if tc.failRenameTo != nil {
				store.FailRestoreRename(t, tc.failRenameTo(target), errRename)
			}
			err := store.RestoreSQLite(ctx, target, backup)
			if err == nil {
				t.Fatal("RestoreSQLite = nil, want an error")
			}
			if strings.Contains(err.Error(), liveSealed) || strings.Contains(err.Error(), waitingSealed) {
				t.Errorf("error %q holds a sealed value", err)
			}
			tc.check(t, target, err)
		})
	}
}

func mustSay(t *testing.T, err error, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("error %q does not say %q", err, p)
		}
	}
}

func mustNotSay(t *testing.T, err error, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(strings.ToLower(err.Error()), p) {
			t.Errorf("error %q says %q", err, p)
		}
	}
}

// mustWrapStripError finds the strip's own SQLite error, the one
// refuseTokenDeletes raises, in err.
func mustWrapStripError(t *testing.T, err error) {
	t.Helper()
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) || !strings.Contains(sqliteErr.Error(), "token rows kept by the test") {
		t.Errorf("error %v does not wrap the strip's error", err)
	}
}

// CheckNoOfflineTokens reads a SQLite file without changing it, and refuses
// one with a row in either token table, naming the file and the count and no
// value (Q82, Q95).
func TestCheckNoOfflineTokens(t *testing.T) {
	t.Parallel()
	// plainCopy seeds a fresh database with seed and copies it with VACUUM
	// INTO alone, as an admin's hand-made copy would be: no strip.
	const latest = -1
	plainCopy := func(t *testing.T, version int64, seed func(*store.Store)) string {
		t.Helper()
		dir := t.TempDir()
		s := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: filepath.Join(dir, "javo.db")})
		migrate := s.Migrate
		if version != latest {
			migrate = func(ctx context.Context) error { return s.MigrateTo(ctx, version) }
		}
		if err := migrate(ctx); err != nil {
			t.Fatal(err)
		}
		seed(s)
		file := filepath.Join(t.TempDir(), "javo-copy.db")
		if _, err := s.DB().ExecContext(ctx, "VACUUM INTO ?", file); err != nil {
			t.Fatal(err)
		}
		return file
	}
	put := func(t *testing.T, person, sealed string) func(*store.Store) {
		return func(s *store.Store) {
			if _, err := s.OfflineTokens().Put(ctx, person, sealed); err != nil {
				t.Fatal(err)
			}
		}
	}
	tests := []struct {
		name      string
		file      func(t *testing.T) string
		holds     bool
		count     string
		readError bool
	}{
		{name: "a backup Store.Backup wrote from a database with stored tokens", file: func(t *testing.T) string {
			dir := t.TempDir()
			s := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: filepath.Join(dir, "javo.db")})
			if err := s.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			seedAgentAccess(t, s)
			file := filepath.Join(t.TempDir(), "javo-backup.db")
			if err := s.Backup(ctx, file); err != nil {
				t.Fatal(err)
			}
			return file
		}},
		{name: "a copy with a live token and a waiting revocation", holds: true, count: "2 in person_offline_tokens", file: func(t *testing.T) string {
			return plainCopy(t, latest, func(s *store.Store) { seedAgentAccess(t, s) })
		}},
		{name: "a copy with a live token only", holds: true, count: "1 in person_offline_tokens", file: func(t *testing.T) string {
			return plainCopy(t, latest, put(t, "alice", liveSealed))
		}},
		{name: "a copy with a waiting revocation only", holds: true, count: "1 in person_offline_tokens", file: func(t *testing.T) string {
			return plainCopy(t, latest, func(s *store.Store) {
				put(t, "bob", waitingSealed)(s)
				if _, err := s.OfflineTokens().MarkRevoking(ctx, model.Actor{Person: "admin"}, "bob"); err != nil {
					t.Fatal(err)
				}
			})
		}},
		{name: "a copy of a database from before migration 00029", file: func(t *testing.T) string {
			return plainCopy(t, 28, func(s *store.Store) { createApp(t, s, "alice", "lab") })
		}},
		{name: "a file that is not a database", readError: true, file: func(t *testing.T) string {
			file := filepath.Join(t.TempDir(), "javo-junk.db")
			if err := os.WriteFile(file, []byte(strings.Repeat("not a database ", 100)), 0o600); err != nil {
				t.Fatal(err)
			}
			return file
		}},
		{name: "a file that is not there", readError: true, file: func(t *testing.T) string {
			return filepath.Join(t.TempDir(), "javo-missing.db")
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file := tc.file(t)
			before, _ := os.ReadFile(file)
			beside, _ := os.ReadDir(filepath.Dir(file))

			err := store.CheckNoOfflineTokens(ctx, file)

			switch {
			case tc.holds:
				if !errors.Is(err, store.ErrHoldsOfflineTokens) {
					t.Fatalf("err = %v, want ErrHoldsOfflineTokens", err)
				}
				mustSay(t, err, filepath.Base(file), tc.count)
			case tc.readError:
				if err == nil || errors.Is(err, store.ErrHoldsOfflineTokens) {
					t.Fatalf("err = %v, want the read error", err)
				}
			default:
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
			}
			if err != nil && (strings.Contains(err.Error(), liveSealed) || strings.Contains(err.Error(), waitingSealed)) {
				t.Errorf("the error holds a sealed value: %v", err)
			}
			after, _ := os.ReadFile(file)
			if !bytes.Equal(before, after) {
				t.Error("the check changed the file")
			}
			if now, _ := os.ReadDir(filepath.Dir(file)); len(now) != len(beside) {
				t.Errorf("the check left files beside the one it read: %v, before %v", now, beside)
			}
		})
	}
}

// CheckNoOfflineTokens judges the main file alone, the bytes the copier
// uploads: a write-ahead log beside it is not read, and nothing is written
// beside the file (Q82).
func TestCheckNoOfflineTokensReadsOnlyTheMainFile(t *testing.T) {
	t.Parallel()
	// walPair leaves a WAL-mode database whose main file holds alice's
	// token row and whose -wal holds the commit that deleted it, and copies
	// the main file (and, with wal, the -wal) into a directory of its own
	// while the store is still open, so nothing is checkpointed.
	walPair := func(t *testing.T, wal bool) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "javo.db")
		s := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: path})
		if err := s.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.OfflineTokens().Put(ctx, "alice", liveSealed); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB().ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.OfflineTokens().Delete(ctx, model.Actor{Person: "admin"}, "alice"); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		file := filepath.Join(dir, "javo-by-hand.db")
		if err := copyBytes(path, file); err != nil {
			t.Fatal(err)
		}
		// Not blind: the main file holds the row the WAL deleted.
		if !fileHolds(t, file, liveSealed) {
			t.Fatal("test is blind: the main file does not hold the token")
		}
		if wal {
			if err := copyBytes(path+"-wal", file+"-wal"); err != nil {
				t.Fatal(err)
			}
		}
		return file
	}
	tests := []struct {
		name string
		wal  bool
	}{
		{"a main file with the -wal that deleted its row", true},
		{"a WAL-mode main file with no -wal or -shm", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file := walPair(t, tc.wal)
			beside, _ := os.ReadDir(filepath.Dir(file))
			before, _ := os.ReadFile(file)

			err := store.CheckNoOfflineTokens(ctx, file)

			if tc.wal && !errors.Is(err, store.ErrHoldsOfflineTokens) {
				t.Errorf("err = %v, want ErrHoldsOfflineTokens: the main file, which is uploaded, holds a row", err)
			}
			if !tc.wal && err == nil {
				t.Errorf("err = nil, want ErrHoldsOfflineTokens or a read error: the main file holds a row")
			}
			if after, _ := os.ReadFile(file); !bytes.Equal(before, after) {
				t.Error("the check changed the file")
			}
			now, _ := os.ReadDir(filepath.Dir(file))
			if len(now) != len(beside) {
				var names []string
				for _, e := range now {
					names = append(names, e.Name())
				}
				t.Errorf("files beside the check's file: %v, want %d", names, len(beside))
			}
		})
	}
}

func copyBytes(from, to string) error {
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, b, 0o600)
}

// oddNames are file names whose characters mean something in a SQLite
// URI: '#' and '?' end the path there, and '%' starts an escape.
var oddNames = []struct{ name, file string }{
	{"a plain name", "javo-plain.db"},
	{"a space", "javo with space.db"},
	{"a hash", "h#x.db"},
	{"a percent escape", "pct%41.db"},
	{"a lone percent", "pct%.db"},
	{"a question mark", "q?x.db"},
}

func dirList(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// seededStore is a migrated SQLite store with seedAgentAccess's rows.
func seededStore(t *testing.T) *store.Store {
	t.Helper()
	s := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: filepath.Join(t.TempDir(), "javo.db")})
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	seedAgentAccess(t, s)
	return s
}

// CheckNoOfflineTokens reads the file it is given, whatever its name (Q82).
func TestCheckNoOfflineTokensAtAnyName(t *testing.T) {
	t.Parallel()
	for _, tc := range oddNames {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := seededStore(t)
			dir := t.TempDir()
			file := filepath.Join(dir, tc.file)
			if _, err := s.DB().ExecContext(ctx, "VACUUM INTO ?", file); err != nil {
				t.Fatal(err)
			}
			if got := dirList(t, dir); !slices.Equal(got, []string{tc.file}) {
				t.Fatalf("setup: files %v, want only %s", got, tc.file)
			}

			err := store.CheckNoOfflineTokens(ctx, file)

			if !errors.Is(err, store.ErrHoldsOfflineTokens) {
				t.Errorf("err = %v, want ErrHoldsOfflineTokens", err)
			}
			if got := dirList(t, dir); !slices.Equal(got, []string{tc.file}) {
				t.Errorf("files after the check: %v, want only %s", got, tc.file)
			}
		})
	}
}

// A backup written under any name holds no offline token (Q81).
func TestBackupAtAnyNameHoldsNoOfflineToken(t *testing.T) {
	t.Parallel()
	for _, tc := range oddNames {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := seededStore(t)
			dir := t.TempDir()
			file := filepath.Join(dir, tc.file)

			if err := s.Backup(ctx, file); err != nil {
				t.Fatalf("Backup: %v", err)
			}

			if got := dirList(t, dir); !slices.Equal(got, []string{tc.file}) {
				t.Errorf("files after the backup: %v, want only %s", got, tc.file)
			}
			if fileHolds(t, file, liveSealed) || fileHolds(t, file, waitingSealed) {
				t.Error("the backup holds a sealed value's bytes")
			}
		})
	}
}

// A restore works from a backup under any name, and keeps the replaced
// database without offline tokens (Q84).
func TestRestoreFromABackupAtAnyName(t *testing.T) {
	t.Parallel()
	for _, tc := range oddNames {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := seededStore(t)
			// The backup is written under a plain name and renamed, so this
			// test does not lean on Backup at an odd name.
			dir := t.TempDir()
			plain := filepath.Join(t.TempDir(), "plain.db")
			if err := s.Backup(ctx, plain); err != nil {
				t.Fatal(err)
			}
			backupFile := filepath.Join(dir, tc.file)
			if err := os.Rename(plain, backupFile); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(t.TempDir(), "javo.db")
			live := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: target})
			if err := live.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			seedAgentAccess(t, live)
			if err := live.Close(); err != nil {
				t.Fatal(err)
			}

			if err := store.RestoreSQLite(ctx, target, backupFile); err != nil {
				t.Fatalf("RestoreSQLite: %v", err)
			}

			if got := dirList(t, dir); !slices.Equal(got, []string{tc.file}) {
				t.Errorf("files beside the backup after the restore: %v, want only %s", got, tc.file)
			}
			if err := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: target}).Ready(ctx); err != nil {
				t.Errorf("restored database is not ready: %v", err)
			}
			if fileHolds(t, target+".before-restore", liveSealed) {
				t.Error("the kept database holds a sealed value's bytes")
			}
		})
	}
}

// A relative path works as an absolute one does.
func TestCheckNoOfflineTokensAtARelativePath(t *testing.T) {
	s := seededStore(t)
	dir := t.TempDir()
	t.Chdir(dir)
	for _, tc := range oddNames {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.DB().ExecContext(ctx, "VACUUM INTO ?", filepath.Join(dir, tc.file)); err != nil {
				t.Fatal(err)
			}
			if err := store.CheckNoOfflineTokens(ctx, tc.file); !errors.Is(err, store.ErrHoldsOfflineTokens) {
				t.Errorf("err = %v, want ErrHoldsOfflineTokens", err)
			}
		})
	}
	want := make([]string, 0, len(oddNames))
	for _, tc := range oddNames {
		want = append(want, tc.file)
	}
	slices.Sort(want)
	if got := dirList(t, dir); !slices.Equal(got, want) {
		t.Errorf("files after the checks: %v, want %v", got, want)
	}
}

// A backup removes the .partial files an earlier backup left behind when
// its process died before the strip, and nothing else (owner 2026-12-02).
func TestBackupRemovesStalePartials(t *testing.T) {
	t.Parallel()
	s := seededStore(t)
	tests := []struct {
		name string
		// file is where the backup is written, in a directory of its own.
		file string
	}{
		{"a scheduled backup name", "javo-20261202T030000Z.db"},
		{"another name in the same directory", "by-hand.db"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stale := filepath.Join(dir, "javo-20261201T030000Z.db.partial")
			if _, err := s.DB().ExecContext(ctx, "VACUUM INTO ?", stale); err != nil {
				t.Fatal(err)
			}
			if !fileHolds(t, stale, liveSealed) {
				t.Fatal("test is blind: the stale partial holds no token")
			}
			kept := map[string]string{
				"javo-20261201T030000Z.db.partial-journal": "journal",
				"notes.txt":                  "unrelated",
				"javo-20261130T030000Z.db":   "an older backup",
				"other.db.partial":           "not named like a scheduled backup",
				"javo-20261130T030000Z.dump": "a pg_dump file",
				"javo-x.db.partial.keep":     "a longer name",
			}
			for name, body := range kept {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// The journal of the stale partial goes with it.
			delete(kept, "javo-20261201T030000Z.db.partial-journal")

			file := filepath.Join(dir, tc.file)
			if err := s.Backup(ctx, file); err != nil {
				t.Fatalf("Backup: %v", err)
			}

			want := []string{tc.file}
			for name := range kept {
				want = append(want, name)
			}
			slices.Sort(want)
			if got := dirList(t, dir); !slices.Equal(got, want) {
				t.Errorf("files after the backup: %v, want %v", got, want)
			}
			if fileHolds(t, file, liveSealed) || fileHolds(t, file, waitingSealed) {
				t.Error("the new backup holds a sealed value's bytes")
			}
		})
	}
}

// Two backups at once into one directory: neither removes the other's
// .partial while it is being written.
func TestConcurrentBackupsKeepEachOthersPartial(t *testing.T) {
	t.Parallel()
	s := seededStore(t)
	dir := t.TempDir()
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = s.Backup(ctx, filepath.Join(dir, fmt.Sprintf("javo-20261202T0300%02dZ.db", i)))
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("backup %d: %v", i, err)
		}
	}
	if got := dirList(t, dir); len(got) != len(errs) {
		t.Errorf("files after the backups: %v, want %d backups", got, len(errs))
	}
}

// A restore never puts an offline token live: the staged copy is emptied
// before it replaces the database, and when that fails nothing is restored
// (owner 2026-12-02).
func TestRestoreFromAPlainCopyBringsNoTokenBack(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// refuse makes the strip of the staged copy fail.
		refuse bool
	}{
		{"a plain copy holding tokens", false},
		{"a plain copy whose tokens cannot be emptied", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := seededStore(t)
			if tc.refuse {
				refuseTokenDeletes(t, src.DB())
			}
			plain := filepath.Join(t.TempDir(), "javo-by-hand.db")
			if _, err := src.DB().ExecContext(ctx, "VACUUM INTO ?", plain); err != nil {
				t.Fatal(err)
			}
			if !fileHolds(t, plain, liveSealed) {
				t.Fatal("test is blind: the plain copy holds no token")
			}
			target := filepath.Join(t.TempDir(), "javo.db")
			live := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: target})
			if err := live.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			createApp(t, live, "dora", "kept")
			if err := live.Close(); err != nil {
				t.Fatal(err)
			}

			err := store.RestoreSQLite(ctx, target, plain)

			if !tc.refuse {
				if err != nil {
					t.Fatalf("RestoreSQLite: %v", err)
				}
				rows := fileRows(t, target)
				if rows["person_offline_tokens"] != 0 || rows["person_offline_revocations"] != 0 {
					t.Errorf("restored database has %d live and %d waiting tokens, want none",
						rows["person_offline_tokens"], rows["person_offline_revocations"])
				}
				if rows["person_agent_blocks"] != 1 || rows["apps"] != 1 {
					t.Errorf("restored database rows = %v, want the backup's block and app", rows)
				}
				if fileHolds(t, target, liveSealed) || fileHolds(t, target, waitingSealed) {
					t.Error("the restored database holds a sealed value's bytes")
				}
				mustNotExist(t, target+".restoring", target+".restoring-journal", target+".restoring-wal", target+".restoring-shm")
				if err := storetest.Open(t, store.Config{Engine: store.EngineSQLite, Path: target}).Ready(ctx); err != nil {
					t.Fatalf("restored database is not ready: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("RestoreSQLite = nil, want the refusal")
			}
			mustSay(t, err, plain, "nothing was restored")
			mustWrapStripError(t, err)
			if strings.Contains(err.Error(), liveSealed) || strings.Contains(err.Error(), waitingSealed) {
				t.Errorf("the error holds a sealed value: %v", err)
			}
			// The live database is as it was (ensureUnused takes it out of
			// write-ahead-log mode first, so its header bytes may differ): its
			// own app, and none of the backup's rows.
			if rows := fileRows(t, target); rows["apps"] != 1 || rows["person_agent_blocks"] != 0 || rows["person_offline_tokens"] != 0 || rows["person_offline_revocations"] != 0 {
				t.Errorf("live database rows = %v, want its own app only", rows)
			}
			if fileHolds(t, target, liveSealed) || fileHolds(t, target, waitingSealed) {
				t.Error("the live database holds a sealed value's bytes")
			}
			mustNotExist(t, target+".before-restore", target+".restoring", target+".restoring-journal", target+".restoring-wal", target+".restoring-shm")
		})
	}
}

// Two backups to one file at once ("Back up now" on a cron tick gets the
// same second-resolution name): the second is refused while the first runs,
// and the file under the final name never holds a token. Not parallel: it
// replaces the hook between the strip and the rename.
func TestTwoBackupsToOneNameLeaveNoToken(t *testing.T) {
	s := seededStore(t)
	file := filepath.Join(t.TempDir(), "javo-20261202T030000Z.db")
	partial := file + ".partial"
	var second error
	var once sync.Once
	store.OnBackupStripped(t, func(string) {
		once.Do(func() {
			// The first backup has stripped its .partial. Start a second
			// backup to the same file and hold the first back until the
			// second returns or has written a full copy over the .partial.
			done := make(chan struct{})
			go func() {
				defer close(done)
				second = s.Backup(ctx, file)
			}()
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				select {
				case <-done:
					return
				default:
				}
				if raw, err := os.ReadFile(partial); err == nil && bytes.Contains(raw, []byte(liveSealed)) {
					return
				}
				time.Sleep(time.Millisecond)
			}
			t.Error("the second backup neither returned nor wrote its copy")
		})
	})

	first := s.Backup(ctx, file)

	if fileHolds(t, file, liveSealed) || fileHolds(t, file, waitingSealed) {
		t.Errorf("the file under the final name holds a sealed value's bytes (first: %v, second: %v)", first, second)
	}
	if first != nil {
		t.Errorf("first backup: %v, want it to finish", first)
	}
	if second == nil || !strings.Contains(second.Error(), "already running") {
		t.Errorf("second backup: %v, want it refused as already running", second)
	}
}

// backupWithin runs s.Backup(file) and fails the test, instead of hanging
// it, when the backup does not return within a few seconds.
func backupWithin(t *testing.T, s *store.Store, file string) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- s.Backup(ctx, file) }()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatalf("Backup(%s) did not return", filepath.Base(file))
		return nil
	}
}

// A backup that fails before it writes, while it looks for stale partials,
// returns its error and lets the next backup to that name run.
func TestBackupThatFailsBeforeWritingReleasesItsName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// fail makes the first backup into dir fail; fix undoes it.
		fail, fix func(t *testing.T, dir string)
		says      string
	}{
		{
			name: "the directory cannot be read",
			fail: func(t *testing.T, dir string) {
				if err := os.Remove(dir); err != nil {
					t.Fatal(err)
				}
			},
			fix: func(t *testing.T, dir string) {
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			says: "no such file",
		},
		{
			name: "a stale partial cannot be removed",
			fail: func(t *testing.T, dir string) {
				if os.Geteuid() == 0 {
					t.Skip("root removes files from a read-only directory")
				}
				if err := os.WriteFile(filepath.Join(dir, "javo-20261201T030000Z.db.partial"), []byte("stale"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(dir, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			},
			fix: func(t *testing.T, dir string) {
				if err := os.Chmod(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			says: "javo-20261201T030000Z.db.partial, left by a backup that did not finish",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := seededStore(t)
			dir := filepath.Join(t.TempDir(), "backups")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "javo-20261202T030000Z.db")
			tc.fail(t, dir)

			err := backupWithin(t, s, file)
			if err == nil || !strings.Contains(err.Error(), tc.says) {
				t.Fatalf("first backup: %v, want an error saying %q", err, tc.says)
			}

			tc.fix(t, dir)
			if err := backupWithin(t, s, file); err != nil {
				t.Fatalf("second backup: %v, want it to run", err)
			}
			if fileHolds(t, file, liveSealed) {
				t.Error("the backup holds a sealed value's bytes")
			}
		})
	}
}
