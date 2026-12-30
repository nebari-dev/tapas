//go:build !local

package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// copyTable is a table to copy: its columns and their Postgres types.
type copyTable struct {
	name           string
	columns, types []string
}

func (t copyTable) selectSQL() string {
	quoted := make([]string, len(t.columns))
	for i, c := range t.columns {
		quoted[i] = pgx.Identifier{c}.Sanitize()
	}
	return "SELECT " + strings.Join(quoted, ", ") + " FROM " + pgx.Identifier{t.name}.Sanitize()
}

// CopySQLite copies every row of the SQLite database at path into s, a
// Postgres database with the schema of this binary and no rows, and reads
// both again to check that each table has the same rows. It is one
// transaction: on any error, and on a dry run, s is left empty. The SQLite
// database must have this binary's schema too; except on a dry run nothing
// may have it open (ErrDatabaseInUse), so that no later write is left behind.
func (s *Store) CopySQLite(ctx context.Context, path string, dryRun bool) (Copied, error) {
	done, err := s.copySQLite(ctx, path, dryRun)
	if err != nil {
		return Copied{}, fmt.Errorf("store: copy: %w", err)
	}
	return done, nil
}

func (s *Store) copySQLite(ctx context.Context, path string, dryRun bool) (Copied, error) {
	if s.personLockSQL == "" {
		return Copied{}, errors.New("the database to copy into must be Postgres")
	}
	if !dryRun {
		if err := ensureUnused(ctx, path); err != nil {
			return Copied{}, err
		}
	}
	from, err := Open(ctx, Config{Engine: EngineSQLite, Path: path, ReadOnly: true})
	if err != nil {
		return Copied{}, err
	}
	defer from.Close()
	if err := from.Ready(ctx); err != nil {
		return Copied{}, fmt.Errorf("%s is of another version, run javo db upgrade on it (or on a copy) first: %w", path, err)
	}
	// One read transaction, so the check reads what was copied.
	src, err := from.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Copied{}, err
	}
	defer func() { _ = src.Rollback() }()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return Copied{}, err
	}
	defer conn.Close()
	var done Copied
	err = conn.Raw(func(driver any) error {
		tx, err := driver.(*stdlib.Conn).Conn().Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		if done, err = copyAll(ctx, src, tx); err != nil || dryRun {
			return err
		}
		return tx.Commit(ctx)
	})
	return done, err
}

func copyAll(ctx context.Context, src *sql.Tx, dst pgx.Tx) (Copied, error) {
	tables, err := copyTables(ctx, dst)
	if err != nil {
		return Copied{}, err
	}
	for _, t := range tables {
		var has bool
		if err := dst.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+pgx.Identifier{t.name}.Sanitize()+")").Scan(&has); err != nil {
			return Copied{}, err
		}
		if has {
			return Copied{}, fmt.Errorf("the Postgres database has rows already (in %s): copy into a new one", t.name)
		}
	}
	done := Copied{Tables: len(tables)}
	for _, t := range tables {
		n, err := copyRows(ctx, src, dst, t)
		if err != nil {
			return Copied{}, fmt.Errorf("table %s: %w", t.name, err)
		}
		done.Rows += n
	}
	for _, t := range tables {
		if err := checkRows(ctx, src, dst, t); err != nil {
			return Copied{}, fmt.Errorf("table %s: %w", t.name, err)
		}
	}
	return done, nil
}

// copyTables are the tables of the schema, each after those its foreign
// keys name. One that names itself is copied by one statement, at whose end
// Postgres checks it.
func copyTables(ctx context.Context, dst pgx.Tx) ([]copyTable, error) {
	rows, err := dst.Query(ctx, `SELECT c.table_name::text, c.column_name::text, c.data_type::text
		FROM information_schema.columns c JOIN information_schema.tables t USING (table_schema, table_name)
		WHERE c.table_schema = current_schema() AND t.table_type = 'BASE TABLE' AND c.table_name <> 'goose_db_version'
		ORDER BY c.table_name, c.ordinal_position`)
	if err != nil {
		return nil, err
	}
	var left []copyTable
	var name, column, kind string
	if _, err := pgx.ForEachRow(rows, []any{&name, &column, &kind}, func() error {
		if len(left) == 0 || left[len(left)-1].name != name {
			left = append(left, copyTable{name: name})
		}
		t := &left[len(left)-1]
		t.columns, t.types = append(t.columns, column), append(t.types, kind)
		return nil
	}); err != nil {
		return nil, err
	}
	rows, err = dst.Query(ctx, `SELECT c.relname::text, p.relname::text FROM pg_constraint k
		JOIN pg_class c ON c.oid = k.conrelid JOIN pg_class p ON p.oid = k.confrelid
		WHERE k.contype = 'f' AND k.connamespace = current_schema()::regnamespace AND c.oid <> p.oid`)
	if err != nil {
		return nil, err
	}
	needs := map[string][]string{}
	var child, parent string
	if _, err := pgx.ForEachRow(rows, []any{&child, &parent}, func() error {
		needs[child] = append(needs[child], parent)
		return nil
	}); err != nil {
		return nil, err
	}
	var out []copyTable
	placed := map[string]bool{}
	for len(left) > 0 {
		before := len(out)
		left = slices.DeleteFunc(left, func(t copyTable) bool {
			if slices.ContainsFunc(needs[t.name], func(p string) bool { return !placed[p] }) {
				return false
			}
			out, placed[t.name] = append(out, t), true
			return true
		})
		if len(out) == before {
			return nil, fmt.Errorf("the foreign keys of %s go round in a circle", left[0].name)
		}
	}
	return out, nil
}

func copyRows(ctx context.Context, src *sql.Tx, dst pgx.Tx, t copyTable) (int, error) {
	rows, err := src.QueryContext(ctx, t.selectSQL())
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n, err := dst.CopyFrom(ctx, pgx.Identifier{t.name}, t.columns, pgx.CopyFromFunc(func() ([]any, error) {
		if !rows.Next() {
			return nil, rows.Err()
		}
		return sqliteRow(rows, t)
	}))
	return int(n), err
}

// checkRows compares t's rows on both sides, in any order.
func checkRows(ctx context.Context, src *sql.Tx, dst pgx.Tx, t copyTable) error {
	var had, got [][sha256.Size]byte
	rows, err := src.QueryContext(ctx, t.selectSQL())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		row, err := sqliteRow(rows, t)
		if err != nil {
			return err
		}
		had = append(had, rowSum(row))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	copied, err := dst.Query(ctx, t.selectSQL())
	if err != nil {
		return err
	}
	defer copied.Close()
	for copied.Next() {
		row, err := copied.Values()
		if err != nil {
			return err
		}
		got = append(got, rowSum(row))
	}
	if err := copied.Err(); err != nil {
		return err
	}
	order := func(a, b [sha256.Size]byte) int { return slices.Compare(a[:], b[:]) }
	slices.SortFunc(had, order)
	slices.SortFunc(got, order)
	if !slices.Equal(had, got) {
		return fmt.Errorf("the %d rows that arrived are not the %d of the SQLite database", len(got), len(had))
	}
	return nil
}

// sqliteRow is the row rows is at, each value of the type its column has in
// Postgres: SQLite keeps what it was given whatever the column says.
func sqliteRow(rows *sql.Rows, t copyTable) ([]any, error) {
	row, to := make([]any, len(t.columns)), make([]any, len(t.columns))
	for i := range row {
		to[i] = &row[i]
	}
	if err := rows.Scan(to...); err != nil {
		return nil, err
	}
	for i, v := range row {
		if v == nil {
			continue
		}
		ok := false
		switch t.types[i] {
		case "text":
			if b, is := v.([]byte); is {
				row[i] = string(b)
			}
			_, ok = row[i].(string)
		case "bytea":
			if s, is := v.(string); is {
				row[i] = []byte(s)
			}
			_, ok = row[i].([]byte)
		case "boolean":
			if n, is := v.(int64); is && (n == 0 || n == 1) {
				row[i] = n == 1
			}
			_, ok = row[i].(bool)
		case "bigint", "integer", "smallint":
			_, ok = v.(int64)
		}
		if !ok {
			return nil, fmt.Errorf("column %s (%s) holds a %T", t.columns[i], t.types[i], v)
		}
	}
	return row, nil
}

// rowSum is a digest of row that tells missing from empty and one column
// from the next.
func rowSum(row []any) [sha256.Size]byte {
	var b []byte
	field := func(kind byte, v []byte) {
		b = append(binary.BigEndian.AppendUint64(append(b, kind), uint64(len(v))), v...)
	}
	for _, v := range row {
		switch v := v.(type) {
		case nil:
			field('0', nil)
		case string:
			field('s', []byte(v))
		case []byte:
			field('b', v)
		default: // numbers of any width, and booleans
			field('v', fmt.Append(nil, v))
		}
	}
	return sha256.Sum256(b)
}
