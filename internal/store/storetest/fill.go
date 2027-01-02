package storetest

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/store"
)

type column struct {
	name, kind, dflt string
	required         bool
	// parent and to are the table and column a foreign key names.
	parent, to string
}

// Fill puts rows made-up rows in every table of the SQLite database at cfg,
// one in a table made for one, with its foreign keys kept, and returns how
// many it made. Among the values are the ones a copy loses easily: missing
// and empty text, quotes, line breaks and characters beyond ASCII, bytes that
// are not text, and numbers beyond 32 bits.
func Fill(t testing.TB, cfg store.Config, rows int) (made int) {
	t.Helper()
	db, err := store.OpenDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("storetest: fill: %s: %v", q, err)
		}
	}
	exec("PRAGMA foreign_keys = OFF")
	tables, single := map[string][]column{}, map[string]bool{}
	for _, r := range all(t, db, "SELECT name, sql FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name <> 'goose_db_version'") {
		name := r[0].(string)
		single[name] = strings.Contains(r[1].(string), "CHECK (id = 1)")
		for _, c := range all(t, db, "SELECT name, type, \"notnull\", COALESCE(dflt_value, ''), pk FROM pragma_table_info(?)", name) {
			tables[name] = append(tables[name], column{name: c[0].(string), kind: strings.ToUpper(c[1].(string)), dflt: c[3].(string),
				required: c[2].(int64) == 1 || c[4].(int64) > 0})
		}
		for _, k := range all(t, db, "SELECT \"from\", \"table\", COALESCE(\"to\", 'id') FROM pragma_foreign_key_list(?)", name) {
			i := slices.IndexFunc(tables[name], func(c column) bool { return c.name == k[0].(string) })
			tables[name][i].parent, tables[name][i].to = k[1].(string), k[2].(string)
		}
	}
	var value func(table string, c column, i int) any
	value = func(table string, c column, i int) any {
		if single[table] {
			i = 0
		}
		if c.parent != "" && (c.parent != table || c.to != c.name) {
			if !c.required && i%3 == 2 {
				return nil
			}
			p := tables[c.parent][slices.IndexFunc(tables[c.parent], func(p column) bool { return p.name == c.to })]
			return value(c.parent, p, i)
		}
		switch {
		case table == "audit_events" && c.name == "action":
			return "storage.seed" // one the audit check knows
		case table == "audit_events" && c.name == "object_kind":
			return "app"
		case !c.required && i%3 == 2:
			return nil
		case c.dflt == "''" && i%3 == 1:
			return ""
		}
		switch c.kind {
		case "TEXT":
			return fmt.Sprintf("%s.%s %d é 漢 'q' \"d\"\n\\N\t%s", table, c.name, i, strings.Repeat("x", i%200))
		case "BYTEA":
			return []byte{0, 0xff, 'x', '\n', byte(i >> 16), byte(i >> 8), byte(i)}
		case "BOOLEAN":
			return i % 2
		case "BIGINT":
			return int64(1_800_000_000_000) + int64(i)
		default:
			return i + 1
		}
	}
	exec("BEGIN")
	for name, cols := range tables {
		n := rows
		if single[name] {
			n = 1
		}
		names := make([]string, len(cols))
		for i, c := range cols {
			names[i] = `"` + c.name + `"`
		}
		q := fmt.Sprintf(`INSERT INTO "%s" (%s) VALUES (?%s)`, name, strings.Join(names, ", "), strings.Repeat(", ?", len(cols)-1))
		for i := range n {
			args := make([]any, len(cols))
			for j, c := range cols {
				args[j] = value(name, c, i)
			}
			exec(q, args...)
		}
		made += n
	}
	exec("COMMIT")
	if bad := all(t, db, "SELECT \"table\", parent FROM pragma_foreign_key_check"); len(bad) > 0 {
		t.Fatalf("storetest: fill: %d rows name a row that is not there, the first %v", len(bad), bad[0])
	}
	return made
}

// all is every row q answers.
func all(t testing.TB, db *sql.DB, q string, args ...any) (out [][]any) {
	t.Helper()
	rows, err := db.Query(q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		row := make([]any, len(cols))
		to := make([]any, len(cols))
		for i := range row {
			to[i] = &row[i]
		}
		if err := rows.Scan(to...); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
