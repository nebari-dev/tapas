package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/nebari-dev/javo/internal/model"
	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// ErrDatabaseInUse is returned by RestoreSQLite when another connection, in
// this or another process, has the database open.
var ErrDatabaseInUse = errors.New("store: the database is open by another process; scale the server to 0 and run the restore again")

// backuper takes a backup of the database into a new file. It is chosen once
// in Open for the engine (like notifier).
type backuper func(ctx context.Context, file string) error

// Backup writes a consistent copy of the live database to file, which must
// not exist. With SQLite it is one `VACUUM INTO` (a read transaction, so
// writers keep going); the copy is written under a temporary name and renamed,
// so a crash never leaves a half-written file under the final name. The copy
// holds no offline token: both token tables are emptied and vacuumed in it
// before the rename, and when that fails no file is written (Q81). Postgres
// backups are `pg_dump`, run by the chart's CronJob (site/src/content/docs/admin/backups.mdx).
func (s *Store) Backup(ctx context.Context, file string) error { return s.backup(ctx, file) }

// Copied is what CopySQLite copied, or BackupChecked read back.
type Copied struct {
	Tables, Rows int
	// Bytes is the size of the backup file.
	Bytes int64
}

// BackupChecked is Backup that opens the copy and reads every row of it
// before it gives it the name file: a file of that name is one that was read
// back. On any error there is none.
func (s *Store) BackupChecked(ctx context.Context, file string) (Copied, error) {
	if _, err := os.Stat(file); err == nil {
		return Copied{}, fmt.Errorf("store: backup: %s already exists", file)
	}
	unread := file + unreadSuffix
	if err := removeUnread(filepath.Dir(file)); err != nil {
		return Copied{}, fmt.Errorf("store: backup: %w", err)
	}
	kept := false
	defer func() {
		if !kept {
			for _, end := range []string{"", ".partial", ".partial-journal"} {
				_ = os.Remove(unread + end)
			}
		}
	}()
	if err := s.Backup(ctx, unread); err != nil {
		return Copied{}, err
	}
	got, err := readWhole(ctx, unread)
	if err == nil {
		err = os.Rename(unread, file)
	}
	if err != nil {
		return Copied{}, fmt.Errorf("store: backup: the copy could not be read back, so it is not kept: %w", err)
	}
	kept = true
	return got, nil
}

// unreadSuffix ends the name of a copy BackupChecked has not read back yet.
const unreadSuffix = ".unread"

// removeUnread removes from dir what a BackupChecked that was killed an hour
// ago or more left: a file not yet stripped holds every stored token.
func removeUnread(dir string) error {
	left, err := filepath.Glob(filepath.Join(dir, "*"+unreadSuffix+"*"))
	if err != nil {
		return err
	}
	for _, f := range left {
		if info, err := os.Stat(f); err != nil || time.Since(info.ModTime()) < time.Hour {
			continue
		}
		if err := os.Remove(f); err != nil {
			return err
		}
	}
	return nil
}

// readWhole checks the SQLite database file and reads every value in it.
func readWhole(ctx context.Context, file string) (got Copied, err error) {
	if err := checkSQLiteFile(ctx, file); err != nil {
		return got, err
	}
	info, err := os.Stat(file)
	if err != nil {
		return got, err
	}
	got.Bytes = info.Size()
	db, err := openPlain(file, "ro")
	if err != nil {
		return got, err
	}
	defer db.Close()
	tables, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name <> 'goose_db_version'")
	if err != nil {
		return got, err
	}
	defer tables.Close()
	var names []string
	for tables.Next() {
		var name string
		if err := tables.Scan(&name); err != nil {
			return got, err
		}
		names = append(names, name)
	}
	if err := tables.Err(); err != nil {
		return got, err
	}
	for _, name := range names {
		n, err := readTable(ctx, db, name)
		if err != nil {
			return got, fmt.Errorf("table %s: %w", name, err)
		}
		got.Tables++
		got.Rows += n
	}
	return got, nil
}

func readTable(ctx context.Context, db *sql.DB, name string) (n int, err error) {
	rows, err := db.QueryContext(ctx, `SELECT * FROM "`+name+`"`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return 0, err
	}
	row := make([]any, len(cols))
	for i := range row {
		row[i] = new(any)
	}
	for ; rows.Next(); n++ {
		if err := rows.Scan(row...); err != nil {
			return n, err
		}
	}
	return n, rows.Err()
}

func (s *Store) vacuumInto(ctx context.Context, file string) error {
	if _, err := os.Stat(file); err == nil {
		return fmt.Errorf("store: backup: %s already exists", file)
	}
	partial := file + ".partial"
	done, err := writingPartial(partial)
	if err != nil {
		return fmt.Errorf("store: backup: %w", err)
	}
	defer done()
	_ = os.Remove(partial)
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", partial); err != nil {
		_ = os.Remove(partial)
		return fmt.Errorf("store: backup: %w", err)
	}
	if err := stripOfflineTokens(ctx, partial); err != nil {
		_ = os.Remove(partial)
		return fmt.Errorf("store: backup: emptying the stored agent tokens: %w", err)
	}
	backupStripped(partial)
	if err := os.Rename(partial, file); err != nil {
		_ = os.Remove(partial)
		return fmt.Errorf("store: backup: %w", err)
	}
	return nil
}

// backupStripped is called by vacuumInto between the strip and the rename;
// tests replace it to run a second backup at that moment.
var backupStripped = func(partial string) {}

// stalePartial is the name of a .partial file a scheduled backup writes
// (BackupName plus ".partial"). One left behind by a process that died
// before the strip holds every stored token.
const stalePartial = backupPrefix + "*" + backupSuffix + ".partial"

// partials are the .partial files backups in this process are writing now.
var partials = struct {
	sync.Mutex
	writing map[string]bool
}{writing: map[string]bool{}}

// writingPartial records that a backup is about to write partial, and
// removes from its directory every stale .partial named like a scheduled
// backup's (and its -journal) that no backup in this process is writing.
// Nothing else in the directory is touched. done forgets partial again.
// It refuses when a backup in this process is already writing partial, and
// an error otherwise means a stale file could not be removed; it names the
// file.
func writingPartial(partial string) (done func(), err error) {
	partials.Lock()
	defer partials.Unlock()
	// Names have one-second resolution, so "Back up now" on a cron tick can
	// name the same file: the second would write over the first's .partial
	// between its strip and its rename.
	if partials.writing[partial] {
		return nil, fmt.Errorf("a backup to %s is already running", strings.TrimSuffix(partial, ".partial"))
	}
	partials.writing[partial] = true
	done = func() {
		partials.Lock()
		delete(partials.writing, partial)
		partials.Unlock()
	}
	dir := filepath.Dir(partial)
	// The error paths below forget partial directly: the lock is held here,
	// and done takes it.
	entries, err := os.ReadDir(dir)
	if err != nil {
		delete(partials.writing, partial)
		return nil, err
	}
	for _, e := range entries {
		stale := filepath.Join(dir, e.Name())
		if ok, _ := filepath.Match(stalePartial, e.Name()); !ok || !e.Type().IsRegular() || partials.writing[stale] {
			continue
		}
		for _, f := range []string{stale, stale + "-journal"} {
			if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
				delete(partials.writing, partial)
				return nil, fmt.Errorf("removing %s, left by a backup that did not finish: %w", f, err)
			}
		}
	}
	return done, nil
}

func backupPostgres(context.Context, string) error {
	return errors.New("store: backups of a Postgres database are taken with pg_dump (the chart's backup CronJob); see the Backups page of the admin guide")
}

const (
	backupPrefix = "javo-"
	backupSuffix = ".db"
	backupLayout = "20060102T150405Z"
)

// BackupName is the file name of the backup taken at t. Names sort in time
// order.
func BackupName(t time.Time) string {
	return backupPrefix + t.UTC().Format(backupLayout) + backupSuffix
}

// PruneBackups deletes all but the keep newest backups in dir. Files that are
// not named like backups are left alone.
func PruneBackups(dir string, keep int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if e.Type().IsRegular() && strings.HasPrefix(n, backupPrefix) && strings.HasSuffix(n, backupSuffix) {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	for len(names) > max(keep, 0) {
		if err := os.Remove(filepath.Join(dir, names[0])); err != nil {
			return err
		}
		names = names[1:]
	}
	return nil
}

// BackupFile is one scheduled backup on disk.
type BackupFile struct {
	Name    string
	TakenAt time.Time
	Size    int64
}

// ListBackups returns the backups in dir (files named like BackupName),
// newest first. A directory that does not exist yet holds none.
func ListBackups(dir string) ([]BackupFile, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []BackupFile
	for _, e := range entries {
		n := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(n, backupPrefix) || !strings.HasSuffix(n, backupSuffix) {
			continue
		}
		at, err := time.Parse(backupLayout, strings.TrimSuffix(strings.TrimPrefix(n, backupPrefix), backupSuffix))
		if err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		out = append(out, BackupFile{Name: n, TakenAt: at, Size: info.Size()})
	}
	slices.SortFunc(out, func(a, b BackupFile) int { return b.TakenAt.Compare(a.TakenAt) })
	return out, nil
}

// ReadBackup calls fn with the SQLite backup at file opened as a store. It
// reads a scratch copy beside the file, brought to this binary's schema, so
// a backup taken by an older release reads like a new one and the backup
// itself is never changed; the copy is removed afterwards.
func ReadBackup(ctx context.Context, file string, fn func(*Store) error) error {
	if err := checkSQLiteFile(ctx, file); err != nil {
		return fmt.Errorf("store: %s is not a usable backup: %w", filepath.Base(file), err)
	}
	scratch, err := os.CreateTemp(filepath.Dir(file), ".read-*.partial")
	if err != nil {
		return err
	}
	name := scratch.Name()
	_ = scratch.Close()
	defer func() {
		for _, f := range []string{name, name + "-wal", name + "-shm"} {
			_ = os.Remove(f)
		}
	}()
	if err := copyFile(file, name); err != nil {
		return err
	}
	s, err := Open(ctx, Config{Engine: EngineSQLite, Path: name})
	if err != nil {
		return err
	}
	defer s.Close()
	if err := s.Migrate(ctx); err != nil {
		return err
	}
	return fn(s)
}

// BackupPlan says when and where the server backs up its own database.
type BackupPlan struct {
	Schedule string // standard five-field cron, or @every <duration>
	Dir      string
	Keep     int
	Log      *slog.Logger // nil means slog.Default()
	// After, when set, is given each new backup file once it is written and
	// the old ones pruned: the copy to the backup bucket.
	After func(ctx context.Context, file string)
}

// RunBackups takes a backup into plan.Dir on every tick of plan.Schedule and
// keeps the plan.Keep newest, until ctx ends (then it returns nil). A failed
// backup is logged and the next tick tries again. A schedule that does not
// parse is an error returned at once.
func (s *Store) RunBackups(ctx context.Context, plan BackupPlan) error {
	sched, err := cron.ParseStandard(plan.Schedule)
	if err != nil {
		return fmt.Errorf("backup schedule %q: %w", plan.Schedule, err)
	}
	log := plan.Log
	if log == nil {
		log = slog.Default()
	}
	if err := os.MkdirAll(plan.Dir, 0o750); err != nil {
		return fmt.Errorf("backup directory: %w", err)
	}
	for {
		timer := time.NewTimer(time.Until(sched.Next(now())))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		file := filepath.Join(plan.Dir, BackupName(now()))
		if err := s.Backup(ctx, file); err != nil {
			log.Error("scheduled database backup failed", "error", err)
			continue
		}
		if err := PruneBackups(plan.Dir, plan.Keep); err != nil {
			log.Error("pruning old database backups failed", "error", err)
		}
		log.Info("database backup written", "file", file)
		if plan.After != nil {
			plan.After(ctx, file)
		}
	}
}

// offlineTokenTables are the tables that hold offline tokens, sealed: the
// live ones and those waiting for Keycloak to end them (Q95). No backup and
// no database kept aside at restore holds a row of them (Q81, Q84).
var offlineTokenTables = []string{"person_offline_tokens", "person_offline_revocations"}

// stripOfflineTokens empties person_offline_tokens and
// person_offline_revocations in the SQLite file and vacuums it, so no sealed
// value is left in a free page. It opens the file on a connection of its own,
// so nothing else may have it open. A table that is not there is left out,
// and a file with neither (a database from before migration 00029) is not
// written at all. person_agent_blocks and every other table are kept.
func stripOfflineTokens(ctx context.Context, file string) error {
	db, err := openPlain(file, "rw")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var present []string
	for _, table := range offlineTokenTables {
		var n int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			present = append(present, table)
		}
	}
	if len(present) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	for _, table := range present {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "VACUUM"); err != nil {
		return err
	}
	return db.Close()
}

// rename is os.Rename; tests replace it to make one of RestoreSQLite's
// renames fail.
var rename = os.Rename

// RestoreSQLite replaces the SQLite database at target with the backup file.
// It refuses a file that is not a healthy javo database (no schema), and refuses with
// ErrDatabaseInUse when anything has target open, so stop the server first.
// The staged copy has both offline token tables emptied and vacuumed before
// it replaces target, so no stored token comes back, even from a copy made
// by hand; when they cannot be emptied, nothing is restored and target is
// left as it was.
// The database it replaces is renamed to <target>.before-restore and then,
// under that name, has both offline token tables emptied and vacuumed, every
// other table as it was (Q84). When they cannot be emptied the restore still finishes, and
// RestoreSQLite returns an error that says the restore is done, names
// <target>.before-restore as possibly still holding stored agent tokens, says
// to delete it and not to run the restore again, and wraps the strip's error
// (Q86).
func RestoreSQLite(ctx context.Context, target, backup string) error {
	if err := checkSQLiteFile(ctx, backup); err != nil {
		return fmt.Errorf("store: restore: %s is not a usable backup: %w", backup, err)
	}
	if err := ensureUnused(ctx, target); err != nil {
		return err
	}
	staged := target + ".restoring"
	if err := copyFile(backup, staged); err != nil {
		_ = os.Remove(staged)
		return fmt.Errorf("store: restore: %w", err)
	}
	if err := holdRestored(ctx, staged, filepath.Base(backup)); err != nil {
		_ = os.Remove(staged)
		return fmt.Errorf("store: restore: %w", err)
	}
	// A file Tapas wrote holds no offline token, but a copy made by hand
	// may, and a token revoked since must not come back. When the staged
	// copy cannot be emptied, nothing is restored: the database stays as
	// it was (owner 2026-12-02).
	if err := stripOfflineTokens(ctx, staged); err != nil {
		for _, f := range []string{staged, staged + "-journal", staged + "-wal", staged + "-shm"} {
			_ = os.Remove(f)
		}
		return fmt.Errorf("store: restore: the stored agent tokens in %s could not be removed, so nothing was restored: %w", backup, err)
	}
	aside := target + ".before-restore"
	// The replaced database is renamed first and stripped under its new name,
	// so the strip never touches a database the restore could leave live. A
	// failed strip never blocks the restore (Q86): its error is held, and
	// returned with any later one.
	var stripErr error
	if _, err := os.Stat(target); err == nil {
		if err := rename(target, aside); err != nil {
			_ = os.Remove(staged)
			return fmt.Errorf("store: restore: %w", err)
		}
		stripErr = stripOfflineTokens(ctx, aside)
	}
	// A leftover write-ahead log belongs to the replaced file.
	_ = os.Remove(target + "-wal")
	_ = os.Remove(target + "-shm")
	if err := rename(staged, target); err != nil {
		err = fmt.Errorf("store: restore: %w", err)
		if stripErr != nil {
			err = errors.Join(err, fmt.Errorf("store: restore: %s, the database the restore replaced, may still hold stored agent tokens: %w", aside, stripErr))
		}
		return err
	}
	if stripErr != nil {
		return fmt.Errorf("store: restore: the restore is done, but %s, the database it replaced, may still hold stored agent tokens: delete that file, and do not run the restore again: %w", aside, stripErr)
	}
	return nil
}

// holdRestored brings the restored copy at file to this binary's schema and
// holds every live app in it under the restore name, so that nothing starts
// until an admin releases the restored apps (Apps.Release).
func holdRestored(ctx context.Context, file, name string) error {
	s, err := Open(ctx, Config{Engine: EngineSQLite, Path: file})
	if err != nil {
		return err
	}
	if err := s.Migrate(ctx); err != nil {
		_ = s.Close()
		return err
	}
	if _, err := s.Apps().HoldAll(ctx, model.Actor{System: model.SystemCLI}, name); err != nil {
		_ = s.Close()
		return err
	}
	if err := s.Close(); err != nil {
		return err
	}
	// Closing the last connection folds the write-ahead log into the file.
	_ = os.Remove(file + "-wal")
	_ = os.Remove(file + "-shm")
	return nil
}

func openPlain(file, mode string) (*sql.DB, error) {
	q := url.Values{}
	q.Set("mode", mode)
	return sql.Open("sqlite", sqliteURI(file, q))
}

// sqliteURI is the file: URI that opens the SQLite file at path with the
// parameters q. SQLite ends a URI's path at '?' or '#' and decodes %HH in
// it, and the driver splits its own parameters off at the first '?', so
// those three characters are escaped. An absolute path gets an empty
// authority (file:///path), so a path that begins with "//" is never read
// as one. See https://www.sqlite.org/uri.html.
func sqliteURI(path string, q url.Values) string {
	p := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(path)
	if strings.HasPrefix(p, "/") {
		p = "//" + p
	}
	return "file:" + p + "?" + q.Encode()
}

func checkSQLiteFile(ctx context.Context, file string) error {
	if _, err := os.Stat(file); err != nil {
		return err
	}
	db, err := openPlain(file, "ro")
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New(result)
	}
	// A file with no applied migration is not a javo database (an empty file
	// from a mistyped path passes integrity_check).
	var applied int
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM goose_db_version WHERE is_applied AND version_id > 0").Scan(&applied)
	if err != nil || applied == 0 {
		return errors.New("it has no javo schema (no applied migrations)")
	}
	return nil
}

// ErrHoldsOfflineTokens is CheckNoOfflineTokens's answer for a SQLite file
// with at least one row in person_offline_tokens or
// person_offline_revocations (Q82, Q95).
var ErrHoldsOfflineTokens = errors.New("store: the database file holds stored agent tokens")

// CheckNoOfflineTokens opens the SQLite file read-only, as checkSQLiteFile
// does, and answers nil when neither offline token table holds a row; a
// table that is not there (a database from before migration 00029) holds
// none. Otherwise it answers ErrHoldsOfflineTokens, wrapped with the file's
// base name and the row count and never a value, or the error that kept it
// from reading the file. It reads the main file alone, as it is uploaded,
// never a -wal beside it, and writes nothing, neither to the file nor beside
// it. It counts rows and does not look at free pages (Q85).
func CheckNoOfflineTokens(ctx context.Context, file string) error {
	if _, err := os.Stat(file); err != nil {
		return err
	}
	// immutable=1 makes SQLite read the main file alone, the bytes the
	// copier uploads: a -wal beside it is not read, and no -wal, -shm or
	// lock file is made (https://www.sqlite.org/uri.html#uriimmutable).
	q := url.Values{}
	q.Set("mode", "ro")
	q.Set("immutable", "1")
	db, err := sql.Open("sqlite", sqliteURI(file, q))
	if err != nil {
		return err
	}
	defer db.Close()
	total := 0
	for _, table := range offlineTokenTables {
		var there int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&there); err != nil {
			return fmt.Errorf("store: %s: %w", filepath.Base(file), err)
		}
		if there == 0 {
			continue
		}
		var n int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
			return fmt.Errorf("store: %s: %w", filepath.Base(file), err)
		}
		total += n
	}
	if total > 0 {
		return fmt.Errorf("%s: %w (%d in person_offline_tokens and person_offline_revocations)", filepath.Base(file), ErrHoldsOfflineTokens, total)
	}
	return nil
}

// ensureUnused returns ErrDatabaseInUse when another connection has the
// database open. A write-ahead log database can only leave WAL mode when it
// is the only connection; SQLite answers with the mode it is still in when it
// could not.
func ensureUnused(ctx context.Context, target string) error {
	if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	db, err := openPlain(target, "rw")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&mode); err != nil {
		if strings.Contains(err.Error(), "locked") || strings.Contains(err.Error(), "busy") {
			return ErrDatabaseInUse
		}
		return fmt.Errorf("store: restore: %w", err)
	}
	if !strings.EqualFold(mode, "delete") {
		return ErrDatabaseInUse
	}
	return nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
