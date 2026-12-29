package store_test

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// A person's lock key is the same on every call and every replica: FNV-1a
// over a fixed prefix and the name.
func TestPersonLockKeyIsStable(t *testing.T) {
	t.Parallel()
	fnv1a := func(s string) int64 {
		h := fnv.New64a()
		_, _ = h.Write([]byte(s))
		return int64(h.Sum64())
	}
	tests := []struct {
		name   string
		person string
		want   int64 // 0: only checked against the prefixed hash
	}{
		{name: "a plain name has a pinned key", person: "alice", want: 6798124447958868665},
		{name: "the empty name has a pinned key", person: "", want: 251618083271498607},
		{name: "a name with spaces", person: "bob smith"},
		{name: "a name with non-ASCII letters", person: "zoë"},
		{name: "an email-shaped name", person: "carol@example.org"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := store.PersonLockKey(tt.person)
			if again := store.PersonLockKey(tt.person); again != got {
				t.Fatalf("key %d then %d", got, again)
			}
			if want := fnv1a("javo person offline tokens" + tt.person); got != want {
				t.Errorf("key %d, want %d (FNV-1a of the prefix and the name)", got, want)
			}
			if got == fnv1a(tt.person) {
				t.Errorf("key %d is the bare name's hash: no prefix", got)
			}
			if tt.want != 0 && got != tt.want {
				t.Errorf("key %d, want %d", got, tt.want)
			}
		})
	}
	if store.PersonLockKey("alice") == store.PersonLockKey("bob") {
		t.Error("alice and bob share a key")
	}
}

// On Postgres a write for a person waits for whoever holds that person's
// advisory lock, and a write for another person does not.
func TestPersonLockWaitsForTheHolder(t *testing.T) {
	t.Parallel()
	if storetest.Engine() != store.EnginePostgres {
		t.Skip("the advisory lock is Postgres only; SQLite's write transactions are already serial")
	}
	ctx := context.Background()
	s := storetest.New(t)

	holder, err := s.DB().Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if _, err := holder.ExecContext(ctx, "SELECT pg_advisory_lock($1)", store.PersonLockKey("alice")); err != nil {
		t.Fatal(err)
	}

	aliceDone := make(chan error, 1)
	go func() { aliceDone <- s.MutatePerson(ctx, "alice", func() error { return nil }) }()

	bobDone := make(chan error, 1)
	go func() { bobDone <- s.MutatePerson(ctx, "bob", func() error { return nil }) }()
	select {
	case err := <-bobDone:
		if err != nil {
			t.Fatalf("bob: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bob's write waited on alice's lock")
	}

	select {
	case err := <-aliceDone:
		t.Fatalf("alice's write finished while her lock was held (err %v)", err)
	case <-time.After(300 * time.Millisecond):
	}

	if _, err := holder.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", store.PersonLockKey("alice")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-aliceDone:
		if err != nil {
			t.Fatalf("alice: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("alice's write still waits after the lock was released")
	}
}

// A person's write runs its function and commits on both engines, and an
// error from the function rolls it back.
func TestMutatePersonRunsTheWrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tests := []struct {
		name    string
		fnErr   error
		wantErr bool
	}{
		{name: "a write that succeeds returns nil"},
		{name: "a write that fails returns its error", fnErr: context.Canceled, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			ran := false
			err := s.MutatePerson(ctx, "alice", func() error { ran = true; return tt.fnErr })
			if !ran {
				t.Fatal("the write's function did not run")
			}
			if (err != nil) != tt.wantErr {
				t.Fatalf("err %v, want error %v", err, tt.wantErr)
			}
		})
	}
}

// The lease clock is the database's now, in Unix milliseconds.
func TestLeaseClockIsTheDatabaseNowInMillis(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	got, err := s.DBNowMillis(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if d := got - time.Now().UnixMilli(); d < -1000 || d > 1000 {
		t.Errorf("database now %d is %d ms from Go's now", got, d)
	}
}

// Migration 29 adds the offline token tables, and its Down removes them.
func TestMigration00029(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := storetest.Open(t, storetest.Config(t))
	tables := []string{"person_offline_tokens", "person_offline_revocations", "person_agent_blocks"}
	exists := func(table string) bool {
		var n int
		return s.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n) == nil
	}

	if err := s.MigrateTo(ctx, 28); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		if exists(table) {
			t.Errorf("%s exists before migration 29", table)
		}
	}

	if err := s.MigrateTo(ctx, 29); err != nil {
		t.Fatal(err)
	}
	inserts := []struct {
		name  string
		query string
		args  []any
	}{
		{name: "a token row without a lease", query: `INSERT INTO person_offline_tokens (person, sealed, rev, gen, collected_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			args: []any{"alice", "v1.x", "rev-1", "gen-1", int64(1), int64(2)}},
		{name: "a waiting revocation", query: `INSERT INTO person_offline_revocations (id, gen, person, sealed, requested_at) VALUES (?, ?, ?, ?, ?)`,
			args: []any{"id-1", "gen-1", "alice", "v1.x", int64(3)}},
		{name: "a second waiting revocation with the same gen", query: `INSERT INTO person_offline_revocations (id, gen, person, sealed, requested_at) VALUES (?, ?, ?, ?, ?)`,
			args: []any{"id-2", "gen-1", "alice", "v1.y", int64(4)}},
		{name: "a block", query: `INSERT INTO person_agent_blocks (person, blocked_by, blocked_at) VALUES (?, ?, ?)`,
			args: []any{"alice", "admin", int64(5)}},
	}
	for _, in := range inserts {
		storetest.Exec(t, s, in.query, in.args...)
	}
	var lease int64
	if err := s.DB().QueryRowContext(ctx, "SELECT refreshing_until FROM person_offline_tokens").Scan(&lease); err != nil {
		t.Fatal(err)
	}
	if lease != 0 {
		t.Errorf("refreshing_until %d, want the default 0", lease)
	}
	var waiting int
	if err := s.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM person_offline_revocations").Scan(&waiting); err != nil {
		t.Fatal(err)
	}
	if waiting != 2 {
		t.Errorf("%d waiting revocations, want 2", waiting)
	}

	if err := s.MigrateDownTo(ctx, 28); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		if exists(table) {
			t.Errorf("%s exists after migration 29's Down", table)
		}
	}
}

// waitingFor is the person's rows in person_offline_revocations, read
// straight from the table rather than through Revoking.
type waitingRow struct{ id, gen, sealed string }

func waitingFor(t *testing.T, s *store.Store, person string) []waitingRow {
	t.Helper()
	q := "SELECT id, gen, sealed FROM person_offline_revocations WHERE person = ? ORDER BY id"
	if storetest.Engine() == store.EnginePostgres {
		q = "SELECT id, gen, sealed FROM person_offline_revocations WHERE person = $1 ORDER BY id"
	}
	rows, err := s.DB().QueryContext(ctx, q, person)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []waitingRow
	for rows.Next() {
		var w waitingRow
		if err := rows.Scan(&w.id, &w.gen, &w.sealed); err != nil {
			t.Fatal(err)
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// lastAudit is the newest audit row, or the zero event when there is none.
func lastAudit(t *testing.T, s *store.Store) store.AuditEvent {
	t.Helper()
	events, err := s.Audit().List(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 {
		return store.AuditEvent{}
	}
	return events[0]
}

func putToken(t *testing.T, s *store.Store, person, sealed string) store.OfflineToken {
	t.Helper()
	if _, err := s.OfflineTokens().Put(ctx, person, sealed); err != nil {
		t.Fatalf("Put(%s): %v", person, err)
	}
	tok, err := s.OfflineTokens().Get(ctx, person)
	if err != nil {
		t.Fatalf("Get(%s): %v", person, err)
	}
	return tok
}

var admin = model.Actor{Person: "admin"}

// Put stores exactly the value it was given with a new rev and a new gen,
// and Get answers it; a person with no row is ErrNotFound.
func TestOfflineTokensPutStoresTheValueGiven(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	if _, err := s.OfflineTokens().Get(ctx, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get before any Put = %v, want ErrNotFound", err)
	}
	before := time.Now().Add(-time.Second)
	first := putToken(t, s, "alice", "v1.first")
	if first.Person != "alice" || first.Sealed != "v1.first" || first.Rev == "" || first.Gen == "" {
		t.Fatalf("first row %+v", first)
	}
	if first.CollectedAt.Before(before) || !first.CollectedAt.Equal(first.UpdatedAt) {
		t.Errorf("collected %v, updated %v", first.CollectedAt, first.UpdatedAt)
	}
	if first.RefreshingUntil.After(time.Now()) {
		t.Errorf("a new row has a lease until %v", first.RefreshingUntil)
	}
	second := putToken(t, s, "alice", "v1.second")
	if second.Sealed != "v1.second" || second.Rev == first.Rev || second.Gen == first.Gen {
		t.Fatalf("second Put kept the rev or gen: %+v after %+v", second, first)
	}
	if n := auditCount(t, s); n != 0 {
		t.Errorf("%d audit rows after collections, want 0", n)
	}
}

// Rotate is a compare-and-swap on rev: it writes a new rev and keeps the gen;
// a stale rev is ErrConflict and a person with no row is ErrNotFound.
func TestOfflineTokensRotate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		staleOf bool // rotate with a rev that is no longer the row's
		deleted bool // delete the row first
		wantErr error
	}{
		{name: "rotating with the row's rev writes a new rev and keeps the gen"},
		{name: "rotating with an old rev is a conflict", staleOf: true, wantErr: store.ErrConflict},
		{name: "rotating after a delete is not found", deleted: true, wantErr: store.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			tok := putToken(t, s, "alice", "v1.a")
			rev := tok.Rev
			if tt.staleOf {
				newRev, err := s.OfflineTokens().Rotate(ctx, "alice", tok.Rev, "v1.b")
				if err != nil {
					t.Fatal(err)
				}
				tok.Rev, tok.Sealed = newRev, "v1.b"
			}
			if tt.deleted {
				if _, err := s.OfflineTokens().Delete(ctx, admin, "alice"); err != nil {
					t.Fatal(err)
				}
			}
			newRev, err := s.OfflineTokens().Rotate(ctx, "alice", rev, "v1.c")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Rotate = %q, %v; want %v", newRev, err, tt.wantErr)
			}
			got, gerr := s.OfflineTokens().Get(ctx, "alice")
			if tt.deleted {
				if !errors.Is(gerr, store.ErrNotFound) {
					t.Fatalf("Get after a refused rotate of a deleted row = %+v, %v", got, gerr)
				}
				return
			}
			if gerr != nil {
				t.Fatal(gerr)
			}
			if tt.wantErr != nil {
				if got.Rev != tok.Rev || got.Sealed != tok.Sealed {
					t.Errorf("a refused rotate changed the row: %+v", got)
				}
				return
			}
			if newRev == "" || newRev == rev || got.Rev != newRev || got.Sealed != "v1.c" || got.Gen != tok.Gen {
				t.Errorf("after Rotate: new rev %q, row %+v; first %+v", newRev, got, tok)
			}
			if !got.CollectedAt.Equal(tok.CollectedAt) {
				t.Errorf("Rotate moved collected_at from %v to %v", tok.CollectedAt, got.CollectedAt)
			}
		})
	}
}

// Rotate clears the refresh lease as it writes the new rev.
func TestOfflineTokensRotateClearsTheLease(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	tok := putToken(t, s, "alice", "v1.a")
	storetest.Exec(t, s, "UPDATE person_offline_tokens SET refreshing_until = ? WHERE person = ?", time.Now().Add(time.Hour).UnixMilli(), "alice")
	if got, _ := s.OfflineTokens().Get(ctx, "alice"); !got.RefreshingUntil.After(time.Now()) {
		t.Fatalf("the lease was not set: %+v", got)
	}
	if _, err := s.OfflineTokens().Rotate(ctx, "alice", tok.Rev, "v1.b"); err != nil {
		t.Fatal(err)
	}
	got, err := s.OfflineTokens().Get(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.RefreshingUntil.UnixMilli() != 0 {
		t.Errorf("lease %v after Rotate, want cleared", got.RefreshingUntil)
	}
}

// A delete and a new collection give a new rev and a new gen, so neither
// repeats for a person.
func TestOfflineTokensRecollectAfterDeleteHasNewRevAndGen(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	first := putToken(t, s, "alice", "v1.a")
	if ok, err := s.OfflineTokens().Delete(ctx, admin, "alice"); err != nil || !ok {
		t.Fatalf("Delete = %v, %v", ok, err)
	}
	second := putToken(t, s, "alice", "v1.a")
	if second.Rev == first.Rev || second.Gen == first.Gen {
		t.Errorf("re-collection kept rev or gen: %+v then %+v", first, second)
	}
}

// Delete writes agent_access.revoke in its transaction when a row went, and
// nothing when there was none; DeleteRev deletes only the row with that rev
// and is never audited.
func TestOfflineTokensDelete(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		put       bool
		byRev     string // "" Delete; "row" DeleteRev with the row's rev; else that rev
		want      bool
		wantAudit bool
	}{
		{name: "deleting a row audits the revoke", put: true, want: true, wantAudit: true},
		{name: "deleting when there is no row answers false and audits nothing"},
		{name: "deleting by the row's rev deletes it without an audit row", put: true, byRev: "row", want: true},
		{name: "deleting by another rev leaves the row", put: true, byRev: "other"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			var tok store.OfflineToken
			if tt.put {
				tok = putToken(t, s, "alice", "v1.a")
			}
			var got bool
			var err error
			switch tt.byRev {
			case "":
				got, err = s.OfflineTokens().Delete(ctx, admin, "alice")
			case "row":
				got, err = s.OfflineTokens().DeleteRev(ctx, "alice", tok.Rev)
			default:
				got, err = s.OfflineTokens().DeleteRev(ctx, "alice", tt.byRev)
			}
			if err != nil || got != tt.want {
				t.Fatalf("delete = %v, %v; want %v", got, err, tt.want)
			}
			_, gerr := s.OfflineTokens().Get(ctx, "alice")
			if stillThere := gerr == nil; stillThere != (tt.put && !tt.want) {
				t.Errorf("row there after delete: %v (Get err %v)", stillThere, gerr)
			}
			n := auditCount(t, s)
			if !tt.wantAudit {
				if n != 0 {
					t.Errorf("%d audit rows, want 0", n)
				}
				return
			}
			e := lastAudit(t, s)
			if n != 1 || e.Action != "agent_access.revoke" || e.ObjectKind != "person" || e.ObjectName != "alice" || e.Actor != "admin" {
				t.Errorf("%d audit rows, newest %+v", n, e)
			}
		})
	}
}

// List answers every live row, and Expired only those whose token the provider last
// took before the time given.
func TestOfflineTokensListAndExpired(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	old := time.Now().Add(-48 * time.Hour)
	for _, p := range []string{"alice", "bob", "carol"} {
		putToken(t, s, p, "v1."+p)
	}
	storetest.Exec(t, s, "UPDATE person_offline_tokens SET updated_at = ? WHERE person = ?", old.UnixMilli(), "bob")
	// A waiting row is not a live token: neither List nor Expired answers it.
	if _, _, err := s.OfflineTokens().Block(ctx, admin, "carol"); err != nil {
		t.Fatal(err)
	}
	names := func(toks []store.OfflineToken) []string {
		var out []string
		for _, tok := range toks {
			out = append(out, tok.Person)
		}
		return out
	}
	tests := []struct {
		name string
		call func() ([]store.OfflineToken, error)
		want []string
	}{
		{name: "List answers every live row", call: func() ([]store.OfflineToken, error) { return s.OfflineTokens().List(ctx) },
			want: []string{"alice", "bob"}},
		{name: "Expired answers rows last taken before the time", call: func() ([]store.OfflineToken, error) {
			return s.OfflineTokens().Expired(ctx, time.Now().Add(-24*time.Hour))
		}, want: []string{"bob"}},
		{name: "Expired before the oldest row answers none", call: func() ([]store.OfflineToken, error) {
			return s.OfflineTokens().Expired(ctx, old.Add(-time.Hour))
		}},
		{name: "Expired at the oldest row answers none: before is strict", call: func() ([]store.OfflineToken, error) {
			return s.OfflineTokens().Expired(ctx, time.UnixMilli(old.UnixMilli()))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.call()
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(names(got)) != fmt.Sprint(tt.want) {
				t.Errorf("got %v, want %v", names(got), tt.want)
			}
			for _, tok := range got {
				if tok.Sealed != "v1."+tok.Person || tok.Rev == "" || tok.Gen == "" {
					t.Errorf("row %+v", tok)
				}
			}
		})
	}
}

// DeleteGen deletes and audits only when the gen is the row's; after a Put
// replaced the row, or another caller deleted it, it answers false with no
// audit row.
func TestOfflineTokensDeleteGen(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		after func(t *testing.T, s *store.Store)
		want  bool
	}{
		{name: "the row's gen deletes it and audits the revoke", want: true},
		{name: "a gen a Put replaced deletes nothing", after: func(t *testing.T, s *store.Store) { putToken(t, s, "alice", "v1.b") }},
		{name: "a row another caller deleted answers false", after: func(t *testing.T, s *store.Store) {
			if _, err := s.OfflineTokens().DeleteRev(ctx, "alice", mustGet(t, s, "alice").Rev); err != nil {
				t.Fatal(err)
			}
		}},
	}
	janitor := model.Actor{System: "gateway"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			gen := putToken(t, s, "alice", "v1.a").Gen
			if tt.after != nil {
				tt.after(t, s)
			}
			got, err := s.OfflineTokens().DeleteGen(ctx, janitor, "alice", gen)
			if err != nil || got != tt.want {
				t.Fatalf("DeleteGen = %v, %v; want %v", got, err, tt.want)
			}
			n := auditCount(t, s)
			if !tt.want {
				if n != 0 {
					t.Errorf("%d audit rows, want 0", n)
				}
				return
			}
			if _, err := s.OfflineTokens().Get(ctx, "alice"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("Get after DeleteGen = %v", err)
			}
			e := lastAudit(t, s)
			if n != 1 || e.Action != "agent_access.revoke" || e.ObjectName != "alice" || e.Actor != "gateway" || e.Via != "system" {
				t.Errorf("%d audit rows, newest %+v", n, e)
			}
		})
	}
}

func mustGet(t *testing.T, s *store.Store, person string) store.OfflineToken {
	t.Helper()
	tok, err := s.OfflineTokens().Get(ctx, person)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// Block sets the block, moves the live row into person_offline_revocations
// unchanged with a new id, and audits agent_access.revoke, together; with no
// live row it still sets the block and audits.
func TestOfflineTokensBlock(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		put       bool
		wantMoved bool
	}{
		{name: "blocking a person with a token moves the token", put: true, wantMoved: true},
		{name: "blocking a person with no token moves nothing and still audits"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			var tok store.OfflineToken
			if tt.put {
				tok = putToken(t, s, "alice", "v1.AbC+/= byte for byte")
			}
			moved, ok, err := s.OfflineTokens().Block(ctx, admin, "alice")
			if err != nil || ok != tt.wantMoved {
				t.Fatalf("Block = %+v, %v, %v; want moved %v", moved, ok, err, tt.wantMoved)
			}
			if blocked, err := s.OfflineTokens().Blocked(ctx, "alice"); err != nil || !blocked {
				t.Fatalf("Blocked = %v, %v", blocked, err)
			}
			if _, err := s.OfflineTokens().Get(ctx, "alice"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("Get after Block = %v, want ErrNotFound", err)
			}
			waiting := waitingFor(t, s, "alice")
			if !tt.wantMoved {
				if len(waiting) != 0 || moved != (store.OfflineRevocation{}) {
					t.Errorf("moved %+v, waiting %+v; want none", moved, waiting)
				}
			} else {
				want := waitingRow{id: moved.ID, gen: tok.Gen, sealed: tok.Sealed}
				if len(waiting) != 1 || waiting[0] != want {
					t.Errorf("waiting %+v, want [%+v]", waiting, want)
				}
				if moved.ID == "" || moved.ID == tok.Rev || moved.ID == tok.Gen || moved.Person != "alice" ||
					moved.Gen != tok.Gen || moved.Sealed != tok.Sealed || moved.RequestedAt.IsZero() {
					t.Errorf("moved %+v from %+v", moved, tok)
				}
				if _, err := s.OfflineTokens().Rotate(ctx, "alice", tok.Rev, "v1.b"); !errors.Is(err, store.ErrNotFound) {
					t.Errorf("Rotate after Block = %v, want ErrNotFound", err)
				}
			}
			e := lastAudit(t, s)
			if n := auditCount(t, s); n != 1 || e.Action != "agent_access.revoke" || e.ObjectKind != "person" || e.ObjectName != "alice" || e.Actor != "admin" {
				t.Errorf("%d audit rows, newest %+v", n, e)
			}
		})
	}
}

// A Put for a blocked person writes no live row, adds one waiting row holding
// exactly the value given with a new gen and id, answers it with ErrBlocked
// and writes no audit row; after Unblock a Put stores a live row again.
func TestOfflineTokensPutForABlockedPerson(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	if _, _, err := s.OfflineTokens().Block(ctx, admin, "alice"); err != nil {
		t.Fatal(err)
	}
	audits := auditCount(t, s)
	var gens []string
	for i, sealed := range []string{"v1.refused-1", "v1.refused-2"} {
		w, err := s.OfflineTokens().Put(ctx, "alice", sealed)
		if !errors.Is(err, store.ErrBlocked) {
			t.Fatalf("Put %d for a blocked person = %+v, %v; want ErrBlocked", i, w, err)
		}
		if w.ID == "" || w.Gen == "" || w.Person != "alice" || w.Sealed != sealed || w.RequestedAt.IsZero() {
			t.Errorf("waiting row %+v", w)
		}
		gens = append(gens, w.Gen)
		if _, err := s.OfflineTokens().Get(ctx, "alice"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Get after a refused Put = %v, want ErrNotFound", err)
		}
		waiting := waitingFor(t, s, "alice")
		if len(waiting) != i+1 || waiting[i] != (waitingRow{id: w.ID, gen: w.Gen, sealed: sealed}) {
			t.Errorf("waiting %+v after refused Put %d (%+v)", waiting, i, w)
		}
	}
	if gens[0] == gens[1] {
		t.Errorf("two refused collections share gen %s", gens[0])
	}
	if n := auditCount(t, s); n != audits {
		t.Errorf("%d audit rows after refused Puts, want %d", n, audits)
	}

	if ok, err := s.OfflineTokens().Unblock(ctx, admin, "alice"); err != nil || !ok {
		t.Fatalf("Unblock = %v, %v", ok, err)
	}
	if w, err := s.OfflineTokens().Put(ctx, "alice", "v1.allowed"); err != nil || w != (store.OfflineRevocation{}) {
		t.Fatalf("Put after Unblock = %+v, %v", w, err)
	}
	if got := mustGet(t, s, "alice"); got.Sealed != "v1.allowed" || got.Gen == gens[0] || got.Gen == gens[1] {
		t.Errorf("live row after Unblock %+v", got)
	}
	if n := len(waitingFor(t, s, "alice")); n != 2 {
		t.Errorf("%d waiting rows after a live Put, want the 2 refused ones kept", n)
	}
}

// Unblock audits agent_access.unblock only when a block went.
func TestOfflineTokensUnblock(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		blocked bool
		want    bool
	}{
		{name: "unblocking a blocked person audits the unblock", blocked: true, want: true},
		{name: "unblocking a person with no block answers false and audits nothing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			if tt.blocked {
				if _, _, err := s.OfflineTokens().Block(ctx, admin, "alice"); err != nil {
					t.Fatal(err)
				}
			}
			before := auditCount(t, s)
			got, err := s.OfflineTokens().Unblock(ctx, admin, "alice")
			if err != nil || got != tt.want {
				t.Fatalf("Unblock = %v, %v; want %v", got, err, tt.want)
			}
			if blocked, err := s.OfflineTokens().Blocked(ctx, "alice"); err != nil || blocked {
				t.Errorf("Blocked after Unblock = %v, %v", blocked, err)
			}
			n := auditCount(t, s)
			if !tt.want {
				if n != before {
					t.Errorf("%d audit rows, want %d", n, before)
				}
				return
			}
			e := lastAudit(t, s)
			if n != before+1 || e.Action != "agent_access.unblock" || e.ObjectKind != "person" || e.ObjectName != "alice" || e.Actor != "admin" {
				t.Errorf("%d audit rows, newest %+v", n, e)
			}
		})
	}
}

// Blocked is per person.
func TestOfflineTokensBlockedIsPerPerson(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	if _, _, err := s.OfflineTokens().Block(ctx, admin, "alice"); err != nil {
		t.Fatal(err)
	}
	for person, want := range map[string]bool{"alice": true, "bob": false} {
		if got, err := s.OfflineTokens().Blocked(ctx, person); err != nil || got != want {
			t.Errorf("Blocked(%s) = %v, %v; want %v", person, got, err, want)
		}
	}
	if w, err := s.OfflineTokens().Put(ctx, "bob", "v1.bob"); err != nil || w != (store.OfflineRevocation{}) {
		t.Errorf("Put for an unblocked person = %+v, %v", w, err)
	}
}

// Two Puts for one person at once both succeed and leave exactly one live
// row, the one the later commit wrote: its value and a gen neither earlier.
func TestOfflineTokensConcurrentPutsLeaveOneRow(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for i := range 20 {
		person := fmt.Sprintf("p%d", i)
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for j := range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, errs[j] = s.OfflineTokens().Put(ctx, person, fmt.Sprintf("v1.%d", j))
			}()
		}
		close(start)
		wg.Wait()
		for j, err := range errs {
			if err != nil {
				t.Fatalf("%s: Put %d = %v", person, j, err)
			}
		}
		live, err := s.OfflineTokens().List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var rows []store.OfflineToken
		for _, tok := range live {
			if tok.Person == person {
				rows = append(rows, tok)
			}
		}
		if len(rows) != 1 || (rows[0].Sealed != "v1.0" && rows[0].Sealed != "v1.1") {
			t.Fatalf("%s: live rows %+v, want one of the two values", person, rows)
		}
		// The row is whole: a Rotate with its rev succeeds and keeps its gen.
		if _, err := s.OfflineTokens().Rotate(ctx, person, rows[0].Rev, "v1.r"); err != nil {
			t.Fatalf("%s: Rotate of the surviving row = %v", person, err)
		}
		if got := mustGet(t, s, person); got.Gen != rows[0].Gen {
			t.Errorf("%s: gen %s after Rotate, want %s", person, got.Gen, rows[0].Gen)
		}
	}
}

// On Postgres, a sign-in's Put and an admin's Block for one person started
// together never leave a live row for the blocked person: either the Put
// commits first and the Block moves its row, or the Put sees the block and
// adds a waiting row (Q100, Q109). Either way the token waits exactly once.
func TestOfflineTokensPutRacingBlockNeverLeavesALiveRow(t *testing.T) {
	t.Parallel()
	if storetest.Engine() != store.EnginePostgres {
		t.Skip("Postgres only: SQLite's write transactions are serial")
	}
	s := storetest.New(t)
	for i := range 200 {
		person := fmt.Sprintf("p%d", i)
		sealed := "v1." + person
		start := make(chan struct{})
		var wg sync.WaitGroup
		var putErr, blockErr error
		var moved bool
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, putErr = s.OfflineTokens().Put(ctx, person, sealed)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, moved, blockErr = s.OfflineTokens().Block(ctx, admin, person)
		}()
		close(start)
		wg.Wait()
		if blockErr != nil || (putErr != nil && !errors.Is(putErr, store.ErrBlocked)) {
			t.Fatalf("%s: Put = %v, Block = %v", person, putErr, blockErr)
		}
		if _, err := s.OfflineTokens().Get(ctx, person); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("%s: a blocked person has a live row (Get err %v, Put %v)", person, err, putErr)
		}
		waiting := waitingFor(t, s, person)
		if len(waiting) != 1 || waiting[0].sealed != sealed {
			t.Fatalf("%s: waiting %+v, want the one token", person, waiting)
		}
		if moved == errors.Is(putErr, store.ErrBlocked) {
			t.Fatalf("%s: Block moved %v and Put answered %v: exactly one should hold the token", person, moved, putErr)
		}
	}
}

// On Postgres every write method that names a person takes the person's
// advisory lock before any statement of its own: while another connection
// holds the lock it waits without having touched the offline token tables,
// the same method for another person finishes at once, and it finishes once
// the lock is released.
func TestOfflineTokensWritesTakeThePersonLockFirst(t *testing.T) {
	t.Parallel()
	if storetest.Engine() != store.EnginePostgres {
		t.Skip("the advisory lock is Postgres only; SQLite's write transactions are already serial")
	}
	tests := []struct {
		name string
		seed func(t *testing.T, s *store.Store, person string) seeded
		call func(s *store.Store, person string, sd seeded) error
	}{
		{name: "Put", call: func(s *store.Store, p string, _ seeded) error {
			_, err := s.OfflineTokens().Put(ctx, p, "v1.x")
			return err
		}},
		{name: "Rotate", seed: seedToken, call: func(s *store.Store, p string, sd seeded) error {
			_, err := s.OfflineTokens().Rotate(ctx, p, sd.rev, "v1.y")
			return err
		}},
		{name: "Delete", seed: seedToken, call: func(s *store.Store, p string, _ seeded) error {
			_, err := s.OfflineTokens().Delete(ctx, admin, p)
			return err
		}},
		{name: "DeleteRev", seed: seedToken, call: func(s *store.Store, p string, sd seeded) error {
			_, err := s.OfflineTokens().DeleteRev(ctx, p, sd.rev)
			return err
		}},
		{name: "DeleteGen", seed: seedToken, call: func(s *store.Store, p string, sd seeded) error {
			_, err := s.OfflineTokens().DeleteGen(ctx, admin, p, sd.gen)
			return err
		}},
		{name: "Block", seed: seedToken, call: func(s *store.Store, p string, _ seeded) error {
			_, _, err := s.OfflineTokens().Block(ctx, admin, p)
			return err
		}},
		{name: "Unblock", seed: func(t *testing.T, s *store.Store, p string) seeded {
			if _, _, err := s.OfflineTokens().Block(ctx, admin, p); err != nil {
				t.Fatal(err)
			}
			return seeded{}
		}, call: func(s *store.Store, p string, _ seeded) error {
			_, err := s.OfflineTokens().Unblock(ctx, admin, p)
			return err
		}},
		{name: "MarkRevoking", seed: seedToken, call: func(s *store.Store, p string, _ seeded) error {
			_, err := s.OfflineTokens().MarkRevoking(ctx, admin, p)
			return err
		}},
		{name: "AddRevoking", call: func(s *store.Store, p string, _ seeded) error {
			_, err := s.OfflineTokens().AddRevoking(ctx, p, "gen-1", "v1.rotated")
			return err
		}},
		{name: "DeleteRevoking", seed: func(t *testing.T, s *store.Store, p string) seeded {
			sd := seedToken(t, s, p)
			w, err := s.OfflineTokens().MarkRevoking(ctx, admin, p)
			if err != nil {
				t.Fatal(err)
			}
			sd.id = w.ID
			return sd
		}, call: func(s *store.Store, p string, sd seeded) error {
			_, err := s.OfflineTokens().DeleteRevoking(ctx, p, sd.id)
			return err
		}},
		{name: "Lease", seed: seedToken, call: func(s *store.Store, p string, sd seeded) error {
			_, err := s.OfflineTokens().Lease(ctx, p, sd.rev, time.Minute)
			return err
		}},
		{name: "Release", seed: func(t *testing.T, s *store.Store, p string) seeded {
			sd := seedToken(t, s, p)
			if ok, err := s.OfflineTokens().Lease(ctx, p, sd.rev, time.Minute); err != nil || !ok {
				t.Fatalf("Lease = %v, %v", ok, err)
			}
			return sd
		}, call: func(s *store.Store, p string, sd seeded) error {
			return s.OfflineTokens().Release(ctx, p, sd.rev)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			sd := map[string]seeded{}
			for _, p := range []string{"alice", "bob"} {
				if tt.seed != nil {
					sd[p] = tt.seed(t, s, p)
				}
			}

			holder, err := s.DB().Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Close()
			key := store.PersonLockKey("alice")
			if _, err := holder.ExecContext(ctx, "SELECT pg_advisory_lock($1)", key); err != nil {
				t.Fatal(err)
			}

			aliceDone := make(chan error, 1)
			go func() { aliceDone <- tt.call(s, "alice", sd["alice"]) }()

			// Wait until alice's write is queued on the advisory lock.
			deadline := time.Now().Add(5 * time.Second)
			for {
				var waiting int
				if err := holder.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_locks
					WHERE locktype = 'advisory' AND NOT granted
					AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting > 0 {
					break
				}
				select {
				case err := <-aliceDone:
					t.Fatalf("alice's write finished while her lock was held (err %v)", err)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("alice's write never waited on the advisory lock")
				}
				time.Sleep(10 * time.Millisecond)
			}
			// While it waits it holds no lock on the offline token tables: it
			// ran no statement on them before taking the person's lock.
			var touched int
			if err := holder.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_locks
				WHERE locktype = 'relation' AND pid <> pg_backend_pid()
				AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
				AND relation IN (SELECT oid FROM pg_class WHERE relname IN
					('person_offline_tokens', 'person_offline_revocations', 'person_agent_blocks', 'audit_events'))`).Scan(&touched); err != nil {
				t.Fatal(err)
			}
			if touched != 0 {
				t.Errorf("alice's write holds %d table locks while it waits for the person lock: a statement ran first", touched)
			}

			bobDone := make(chan error, 1)
			go func() { bobDone <- tt.call(s, "bob", sd["bob"]) }()
			select {
			case err := <-bobDone:
				if err != nil {
					t.Fatalf("bob: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("bob's write waited on alice's lock")
			}

			if _, err := holder.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", key); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-aliceDone:
				if err != nil {
					t.Fatalf("alice: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("alice's write still waits after the lock was released")
			}
		})
	}
}

// seeded is what a lock test reads from the rows it wrote first: the live
// row's rev and gen, and a waiting row's id.
type seeded struct{ rev, gen, id string }

func seedToken(t *testing.T, s *store.Store, person string) seeded {
	t.Helper()
	tok := putToken(t, s, person, "v1."+person)
	return seeded{rev: tok.Rev, gen: tok.Gen}
}

// MarkRevoking moves the live row into person_offline_revocations with its
// sealed value byte for byte, its gen and a new id, deletes it from the live
// table and writes agent_access.revoke, together (Q87, Q94, Q95, Q101); with
// no live row it answers ErrNotFound and audits nothing.
func TestOfflineTokensMarkRevoking(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		put     bool
		wantErr error
	}{
		{name: "marking a live row moves it and audits the revoke", put: true},
		{name: "marking with no live row is not found and audits nothing", wantErr: store.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			var tok store.OfflineToken
			if tt.put {
				tok = putToken(t, s, "alice", "v1.AbC+/= byte for byte")
			}
			putToken(t, s, "bob", "v1.bob") // another person's row is left alone
			before := time.Now().Add(-time.Second)
			moved, err := s.OfflineTokens().MarkRevoking(ctx, alice, "alice")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("MarkRevoking = %+v, %v; want %v", moved, err, tt.wantErr)
			}
			if got := mustGet(t, s, "bob"); got.Sealed != "v1.bob" {
				t.Errorf("bob's row after alice's revoke: %+v", got)
			}
			if len(waitingFor(t, s, "bob")) != 0 {
				t.Error("alice's revoke moved bob's row")
			}
			if tt.wantErr != nil {
				if moved != (store.OfflineRevocation{}) || len(waitingFor(t, s, "alice")) != 0 {
					t.Errorf("moved %+v, waiting %+v; want none", moved, waitingFor(t, s, "alice"))
				}
				if n := auditCount(t, s); n != 0 {
					t.Errorf("%d audit rows, want 0", n)
				}
				return
			}
			if moved.ID == "" || moved.ID == tok.Rev || moved.ID == tok.Gen || moved.Person != "alice" ||
				moved.Gen != tok.Gen || moved.Sealed != tok.Sealed || moved.RequestedAt.Before(before) {
				t.Errorf("moved %+v from %+v", moved, tok)
			}
			want := waitingRow{id: moved.ID, gen: tok.Gen, sealed: tok.Sealed}
			if waiting := waitingFor(t, s, "alice"); len(waiting) != 1 || waiting[0] != want {
				t.Errorf("waiting %+v, want [%+v]", waiting, want)
			}
			if _, err := s.OfflineTokens().Get(ctx, "alice"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("Get after MarkRevoking = %v, want ErrNotFound", err)
			}
			if _, err := s.OfflineTokens().Rotate(ctx, "alice", tok.Rev, "v1.b"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("Rotate after MarkRevoking = %v, want ErrNotFound", err)
			}
			e := lastAudit(t, s)
			if n := auditCount(t, s); n != 1 || e.Action != "agent_access.revoke" || e.ObjectKind != "person" ||
				e.ObjectName != "alice" || e.Actor != "alice" || e.Via != "session" {
				t.Errorf("%d audit rows, newest %+v", n, e)
			}
		})
	}
}

// A MarkRevoking that fails part-way changes neither table and writes no
// audit row: the delete, the insert and the audit row are one transaction.
// Not parallel: it forces newID, which every store test shares.
func TestOfflineTokensMarkRevokingFailingPartWayChangesNothing(t *testing.T) {
	tests := []struct {
		name  string
		force func(t *testing.T, s *store.Store) []string // the ids newID answers next
	}{
		{name: "the waiting row's insert fails", force: func(t *testing.T, s *store.Store) []string {
			// bob's waiting row already has the id the move would take.
			putToken(t, s, "bob", "v1.bob")
			w, err := s.OfflineTokens().MarkRevoking(ctx, admin, "bob")
			if err != nil {
				t.Fatal(err)
			}
			return []string{w.ID}
		}},
		{name: "the audit row's insert fails", force: func(t *testing.T, s *store.Store) []string {
			return []string{"fresh-waiting-id", lastAudit(t, s).ID}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := storetest.New(t)
			if _, _, err := s.OfflineTokens().Block(ctx, admin, "carol"); err != nil { // an audit row to collide with
				t.Fatal(err)
			}
			tok := putToken(t, s, "alice", "v1.alice")
			ids := tt.force(t, s)
			audits := auditCount(t, s)
			store.ForceNextIDs(t, ids...)
			if moved, err := s.OfflineTokens().MarkRevoking(ctx, admin, "alice"); err == nil {
				t.Fatalf("MarkRevoking = %+v, nil; want the forced failure", moved)
			}
			if got := mustGet(t, s, "alice"); got != tok {
				t.Errorf("live row %+v after a failed mark, want %+v", got, tok)
			}
			if waiting := waitingFor(t, s, "alice"); len(waiting) != 0 {
				t.Errorf("waiting %+v after a failed mark, want none", waiting)
			}
			if n := auditCount(t, s); n != audits {
				t.Errorf("%d audit rows after a failed mark, want %d", n, audits)
			}
		})
	}
}

// Get, List and Expired never answer a waiting row, and Revoking answers
// only waiting rows: every person's, from a revoke, a block, a refused Put
// and AddRevoking.
func TestOfflineTokensRevokingAnswersOnlyWaitingRows(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for _, p := range []string{"alice", "bob", "carol", "dave"} {
		putToken(t, s, p, "v1."+p)
	}
	storetest.Exec(t, s, "UPDATE person_offline_tokens SET collected_at = ?", time.Now().Add(-48*time.Hour).UnixMilli())
	marked, err := s.OfflineTokens().MarkRevoking(ctx, alice, "alice")
	if err != nil {
		t.Fatal(err)
	}
	blocked, _, err := s.OfflineTokens().Block(ctx, admin, "bob")
	if err != nil {
		t.Fatal(err)
	}
	refused, err := s.OfflineTokens().Put(ctx, "bob", "v1.bob-refused")
	if !errors.Is(err, store.ErrBlocked) {
		t.Fatalf("Put for blocked bob = %v", err)
	}
	added, err := s.OfflineTokens().AddRevoking(ctx, "carol", "gen-of-a-mint", "v1.carol-rotated")
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{"alice", "bob"} {
		if tok, err := s.OfflineTokens().Get(ctx, p); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Get(%s) = %+v, %v; want ErrNotFound", p, tok, err)
		}
	}
	names := func(toks []store.OfflineToken) string {
		var out []string
		for _, tok := range toks {
			out = append(out, tok.Person+"="+tok.Sealed)
		}
		return fmt.Sprint(out)
	}
	live := "[carol=v1.carol dave=v1.dave]"
	if got, err := s.OfflineTokens().List(ctx); err != nil || names(got) != live {
		t.Errorf("List = %s, %v; want %s", names(got), err, live)
	}
	if got, err := s.OfflineTokens().Expired(ctx, time.Now()); err != nil || names(got) != live {
		t.Errorf("Expired = %s, %v; want %s", names(got), err, live)
	}

	got, err := s.OfflineTokens().Revoking(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]store.OfflineRevocation{}
	for _, w := range got {
		byID[w.ID] = w
	}
	want := []store.OfflineRevocation{marked, blocked, refused, added}
	if len(got) != len(want) || len(byID) != len(want) {
		t.Fatalf("Revoking = %+v, want %+v", got, want)
	}
	for _, w := range want {
		g, ok := byID[w.ID]
		if !ok || g.Person != w.Person || g.Gen != w.Gen || g.Sealed != w.Sealed || !g.RequestedAt.Equal(w.RequestedAt) {
			t.Errorf("Revoking has %+v for id %s, want %+v", g, w.ID, w)
		}
	}
}

// AddRevoking adds a waiting row with the gen given and a new id beside one
// that has the same gen (Q103, Q108), and writes no audit row.
func TestOfflineTokensAddRevokingBesideTheSameGen(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	tok := putToken(t, s, "alice", "v1.collected")
	marked, err := s.OfflineTokens().MarkRevoking(ctx, alice, "alice")
	if err != nil {
		t.Fatal(err)
	}
	audits := auditCount(t, s)
	before := time.Now().Add(-time.Second)
	added, err := s.OfflineTokens().AddRevoking(ctx, "alice", tok.Gen, "v1.rotated")
	if err != nil {
		t.Fatal(err)
	}
	if added.ID == "" || added.ID == marked.ID || added.Gen != tok.Gen || added.Person != "alice" ||
		added.Sealed != "v1.rotated" || added.RequestedAt.Before(before) {
		t.Errorf("added %+v beside %+v", added, marked)
	}
	want := []waitingRow{{marked.ID, tok.Gen, "v1.collected"}, {added.ID, tok.Gen, "v1.rotated"}}
	if got := waitingFor(t, s, "alice"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("waiting %+v, want %+v", got, want)
	}
	if _, err := s.OfflineTokens().Get(ctx, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get after AddRevoking = %v, want ErrNotFound", err)
	}
	if n := auditCount(t, s); n != audits {
		t.Errorf("%d audit rows after AddRevoking, want %d", n, audits)
	}
}

// DeleteRevoking deletes only the waiting row with the id given, for that
// person, and writes no audit row (Q94).
func TestOfflineTokensDeleteRevoking(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		person string
		id     func(first, second store.OfflineRevocation) string
		want   bool
	}{
		{name: "the first row's id deletes only it", person: "alice",
			id: func(f, _ store.OfflineRevocation) string { return f.ID }, want: true},
		{name: "the second row's id deletes only it", person: "alice",
			id: func(_, s store.OfflineRevocation) string { return s.ID }, want: true},
		{name: "an unknown id deletes nothing", person: "alice",
			id: func(_, _ store.OfflineRevocation) string { return "no-such-id" }},
		{name: "another person's name with the row's id deletes nothing", person: "bob",
			id: func(f, _ store.OfflineRevocation) string { return f.ID }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			tok := putToken(t, s, "alice", "v1.a")
			first, err := s.OfflineTokens().MarkRevoking(ctx, alice, "alice")
			if err != nil {
				t.Fatal(err)
			}
			second, err := s.OfflineTokens().AddRevoking(ctx, "alice", tok.Gen, "v1.b")
			if err != nil {
				t.Fatal(err)
			}
			audits := auditCount(t, s)
			id := tt.id(first, second)
			got, err := s.OfflineTokens().DeleteRevoking(ctx, tt.person, id)
			if err != nil || got != tt.want {
				t.Fatalf("DeleteRevoking(%s, %s) = %v, %v; want %v", tt.person, id, got, err, tt.want)
			}
			var left []string
			for _, w := range waitingFor(t, s, "alice") {
				left = append(left, w.id)
			}
			wantLeft := []string{first.ID, second.ID}
			if tt.want {
				wantLeft = nil
				for _, w := range []string{first.ID, second.ID} {
					if w != id {
						wantLeft = append(wantLeft, w)
					}
				}
			}
			if fmt.Sprint(left) != fmt.Sprint(wantLeft) {
				t.Errorf("waiting ids %v, want %v", left, wantLeft)
			}
			if n := auditCount(t, s); n != audits {
				t.Errorf("%d audit rows after DeleteRevoking, want %d", n, audits)
			}
		})
	}
}

// A Put after a MarkRevoking writes a new live row and leaves the waiting
// row; a second revoke then adds a second waiting row (Q95).
func TestOfflineTokensPutAfterMarkRevokingKeepsTheWaitingRow(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	putToken(t, s, "alice", "v1.first")
	first, err := s.OfflineTokens().MarkRevoking(ctx, alice, "alice")
	if err != nil {
		t.Fatal(err)
	}
	tok := putToken(t, s, "alice", "v1.second")
	if tok.Sealed != "v1.second" || tok.Gen == first.Gen {
		t.Errorf("live row %+v after re-collection; the first had gen %s", tok, first.Gen)
	}
	if got := waitingFor(t, s, "alice"); len(got) != 1 || got[0] != (waitingRow{first.ID, first.Gen, "v1.first"}) {
		t.Errorf("waiting %+v after a Put, want the first revoke's row", got)
	}
	second, err := s.OfflineTokens().MarkRevoking(ctx, alice, "alice")
	if err != nil {
		t.Fatal(err)
	}
	want := []waitingRow{{first.ID, first.Gen, "v1.first"}, {second.ID, tok.Gen, "v1.second"}}
	if got := waitingFor(t, s, "alice"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("waiting %+v after a second revoke, want %+v", got, want)
	}
	if n := auditCount(t, s); n != 2 {
		t.Errorf("%d audit rows after two revokes, want 2", n)
	}
}

// On both engines, a MarkRevoking racing a Put for one person never leaves
// the token Put wrote in neither table: it is either live or waiting (Q101).
// The mark moves exactly the row its delete removed, once.
func TestOfflineTokensMarkRevokingRacingPutNeverLosesTheNewToken(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for i := range 100 {
		person := fmt.Sprintf("p%d", i)
		putToken(t, s, person, "v1.old-"+person)
		newer := "v1.new-" + person
		start := make(chan struct{})
		var wg sync.WaitGroup
		var putErr, markErr error
		var moved store.OfflineRevocation
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, putErr = s.OfflineTokens().Put(ctx, person, newer)
		}()
		go func() {
			defer wg.Done()
			<-start
			moved, markErr = s.OfflineTokens().MarkRevoking(ctx, alice, person)
		}()
		close(start)
		wg.Wait()
		if putErr != nil || markErr != nil {
			t.Fatalf("%s: Put = %v, MarkRevoking = %v", person, putErr, markErr)
		}
		waiting := waitingFor(t, s, person)
		if len(waiting) != 1 || waiting[0] != (waitingRow{moved.ID, moved.Gen, moved.Sealed}) {
			t.Fatalf("%s: waiting %+v, want exactly the moved row %+v", person, waiting, moved)
		}
		live, err := s.OfflineTokens().Get(ctx, person)
		switch {
		case err == nil && live.Sealed == newer:
			if moved.Sealed != "v1.old-"+person {
				t.Fatalf("%s: the new token is live and the mark moved %q, want the old one", person, moved.Sealed)
			}
		case errors.Is(err, store.ErrNotFound):
			if moved.Sealed != newer {
				t.Fatalf("%s: no live row and the mark moved %q: the new token is in neither table", person, moved.Sealed)
			}
		default:
			t.Fatalf("%s: live row %+v, %v", person, live, err)
		}
	}
}

// Two MarkRevoking for one person at once move the row once and write one
// audit row; the other answers ErrNotFound (Q101).
func TestOfflineTokensConcurrentMarkRevokingMovesOnce(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for i := range 50 {
		person := fmt.Sprintf("p%d", i)
		tok := putToken(t, s, person, "v1."+person)
		audits := auditCount(t, s)
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for j := range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, errs[j] = s.OfflineTokens().MarkRevoking(ctx, alice, person)
			}()
		}
		close(start)
		wg.Wait()
		var ok, notFound int
		for j, err := range errs {
			switch {
			case err == nil:
				ok++
			case errors.Is(err, store.ErrNotFound):
				notFound++
			default:
				t.Fatalf("%s: MarkRevoking %d = %v", person, j, err)
			}
		}
		if ok != 1 || notFound != 1 {
			t.Fatalf("%s: %d moved and %d not found, want 1 and 1", person, ok, notFound)
		}
		if waiting := waitingFor(t, s, person); len(waiting) != 1 || waiting[0].gen != tok.Gen || waiting[0].sealed != tok.Sealed {
			t.Fatalf("%s: waiting %+v, want the one row", person, waiting)
		}
		if n := auditCount(t, s); n != audits+1 {
			t.Fatalf("%s: %d audit rows, want %d", person, n, audits+1)
		}
	}
}

// engineNowMillis reads the database's now in Unix milliseconds with the
// engine's own clock function, written here apart from the store's fragment
// (Q105).
func engineNowMillis(t *testing.T, s *store.Store) int64 {
	t.Helper()
	query := "SELECT CAST(unixepoch('subsec') * 1000 AS INTEGER)"
	if storetest.Engine() == store.EnginePostgres {
		query = "SELECT (EXTRACT(EPOCH FROM clock_timestamp()) * 1000)::bigint"
	}
	var ms int64
	if err := s.DB().QueryRowContext(ctx, query).Scan(&ms); err != nil {
		t.Fatal(err)
	}
	return ms
}

// setLease writes refreshing_until as the database's now plus offset, so a
// test can place a lease before or after the database's now.
func setLease(t *testing.T, s *store.Store, person string, offset time.Duration) {
	t.Helper()
	storetest.Exec(t, s, "UPDATE person_offline_tokens SET refreshing_until = ? WHERE person = ?",
		engineNowMillis(t, s)+offset.Milliseconds(), person)
}

// Lease takes the refresh lease once while it holds and again after it
// passed, judged by the database's clock; it refuses another rev and a row a
// revoke or a block moved; it changes neither rev nor gen (Q89, Q105).
func TestOfflineTokensLease(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		before  func(t *testing.T, s *store.Store, tok store.OfflineToken)
		rev     func(tok store.OfflineToken) string // the rev Lease is given; the row's when nil
		want    bool
		removed bool // the live row is gone after before
	}{
		{name: "a row with no lease is leased", want: true},
		{name: "a row whose lease holds is refused", before: func(t *testing.T, s *store.Store, tok store.OfflineToken) {
			if ok, err := s.OfflineTokens().Lease(ctx, "alice", tok.Rev, time.Minute); err != nil || !ok {
				t.Fatalf("first Lease = %v, %v", ok, err)
			}
		}},
		{name: "a lease a few seconds ahead of the database's now is refused", before: func(t *testing.T, s *store.Store, _ store.OfflineToken) {
			setLease(t, s, "alice", 3*time.Second)
		}},
		{name: "a lease that passed by the database's now is taken again", want: true, before: func(t *testing.T, s *store.Store, _ store.OfflineToken) {
			setLease(t, s, "alice", -3*time.Second)
		}},
		{name: "a lease taken for a moment is taken again once it passed", want: true, before: func(t *testing.T, s *store.Store, tok store.OfflineToken) {
			if ok, err := s.OfflineTokens().Lease(ctx, "alice", tok.Rev, time.Millisecond); err != nil || !ok {
				t.Fatalf("first Lease = %v, %v", ok, err)
			}
			until := mustGet(t, s, "alice").RefreshingUntil.UnixMilli()
			// Wait by the clock Lease judges with (the store's own fragment):
			// the engine's other clock functions can round a millisecond apart.
			for {
				ms, err := s.DBNowMillis(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if ms > until {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
		}},
		{name: "another rev is refused", rev: func(store.OfflineToken) string { return "not-the-rev" }},
		{name: "a row a revoke moved is refused", removed: true, before: func(t *testing.T, s *store.Store, _ store.OfflineToken) {
			if _, err := s.OfflineTokens().MarkRevoking(ctx, admin, "alice"); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a row a block moved is refused", removed: true, before: func(t *testing.T, s *store.Store, _ store.OfflineToken) {
			if _, _, err := s.OfflineTokens().Block(ctx, admin, "alice"); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			tok := putToken(t, s, "alice", "v1.a")
			bob := putToken(t, s, "bob", "v1.b")
			if tt.before != nil {
				tt.before(t, s, tok)
			}
			rev := tok.Rev
			if tt.rev != nil {
				rev = tt.rev(tok)
			}
			var prior store.OfflineToken
			if !tt.removed {
				prior = mustGet(t, s, "alice")
			}
			got, err := s.OfflineTokens().Lease(ctx, "alice", rev, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("Lease = %v, want %v", got, tt.want)
			}
			if tt.removed {
				if _, err := s.OfflineTokens().Get(ctx, "alice"); !errors.Is(err, store.ErrNotFound) {
					t.Errorf("Get after a refused lease of a moved row = %v, want ErrNotFound", err)
				}
				if _, err := s.OfflineTokens().Rotate(ctx, "alice", tok.Rev, "v1.c"); !errors.Is(err, store.ErrNotFound) {
					t.Errorf("Rotate after the move = %v, want ErrNotFound", err)
				}
				return
			}
			after := mustGet(t, s, "alice")
			if after.Rev != tok.Rev || after.Gen != tok.Gen || after.Sealed != tok.Sealed || !after.UpdatedAt.Equal(tok.UpdatedAt) {
				t.Errorf("Lease changed the row: %+v, was %+v", after, tok)
			}
			if !tt.want && !after.RefreshingUntil.Equal(prior.RefreshingUntil) {
				t.Errorf("a refused Lease moved the lease from %v to %v", prior.RefreshingUntil, after.RefreshingUntil)
			}
			if tt.want && !after.RefreshingUntil.After(prior.RefreshingUntil) {
				t.Errorf("a taken Lease left the lease at %v", after.RefreshingUntil)
			}
			if b := mustGet(t, s, "bob"); b != bob {
				t.Errorf("alice's Lease changed bob's row: %+v, was %+v", b, bob)
			}
			if n := auditCount(t, s); n != 0 {
				t.Errorf("%d audit rows after a Lease, want 0", n)
			}
		})
	}
}

// refreshing_until after Lease is the database's now plus the length given,
// within a second, read with the engine's own clock function (Q105).
func TestOfflineTokensLeaseIsTheDatabaseNowPlusTheLength(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		leaseFor time.Duration
	}{
		{name: "thirty seconds", leaseFor: 30 * time.Second},
		{name: "an hour", leaseFor: time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			tok := putToken(t, s, "alice", "v1.a")
			if ok, err := s.OfflineTokens().Lease(ctx, "alice", tok.Rev, tt.leaseFor); err != nil || !ok {
				t.Fatalf("Lease = %v, %v", ok, err)
			}
			dbNow := engineNowMillis(t, s)
			until := mustGet(t, s, "alice").RefreshingUntil.UnixMilli()
			if d := until - (dbNow + tt.leaseFor.Milliseconds()); d < -1000 || d > 1000 {
				t.Errorf("refreshing_until %d is %d ms from the database's now %d plus %v", until, d, dbNow, tt.leaseFor)
			}
		})
	}
}

// Release clears the lease where the row has rev and does nothing to a row
// with another rev; Rotate clears a lease Lease took (Q89).
func TestOfflineTokensReleaseAndRotateClearTheLease(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		clear     func(s *store.Store, tok store.OfflineToken) error
		wantClear bool
	}{
		{name: "Release with the row's rev clears it", wantClear: true, clear: func(s *store.Store, tok store.OfflineToken) error {
			return s.OfflineTokens().Release(ctx, "alice", tok.Rev)
		}},
		{name: "Release with another rev does nothing", clear: func(s *store.Store, _ store.OfflineToken) error {
			return s.OfflineTokens().Release(ctx, "alice", "not-the-rev")
		}},
		{name: "Release for another person does nothing", clear: func(s *store.Store, tok store.OfflineToken) error {
			return s.OfflineTokens().Release(ctx, "bob", tok.Rev)
		}},
		{name: "Rotate with the row's rev clears it", wantClear: true, clear: func(s *store.Store, tok store.OfflineToken) error {
			_, err := s.OfflineTokens().Rotate(ctx, "alice", tok.Rev, "v1.rotated")
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			tok := putToken(t, s, "alice", "v1.a")
			putToken(t, s, "bob", "v1.b")
			if ok, err := s.OfflineTokens().Lease(ctx, "alice", tok.Rev, time.Hour); err != nil || !ok {
				t.Fatalf("Lease = %v, %v", ok, err)
			}
			held := mustGet(t, s, "alice")
			if err := tt.clear(s, tok); err != nil {
				t.Fatal(err)
			}
			got := mustGet(t, s, "alice")
			if tt.wantClear {
				if got.RefreshingUntil.UnixMilli() != 0 {
					t.Errorf("lease %v, want cleared", got.RefreshingUntil)
				}
				if ok, err := s.OfflineTokens().Lease(ctx, "alice", got.Rev, time.Minute); err != nil || !ok {
					t.Errorf("Lease after the clear = %v, %v; want true", ok, err)
				}
				return
			}
			if got != held {
				t.Errorf("row %+v, want it unchanged from %+v", got, held)
			}
		})
	}
}

// Release on a row a revoke moved answers nil and changes nothing.
func TestOfflineTokensReleaseAfterAMoveDoesNothing(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	tok := putToken(t, s, "alice", "v1.a")
	if ok, err := s.OfflineTokens().Lease(ctx, "alice", tok.Rev, time.Hour); err != nil || !ok {
		t.Fatalf("Lease = %v, %v", ok, err)
	}
	if _, err := s.OfflineTokens().MarkRevoking(ctx, admin, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := s.OfflineTokens().Release(ctx, "alice", tok.Rev); err != nil {
		t.Errorf("Release after a move = %v, want nil", err)
	}
	if _, err := s.OfflineTokens().Get(ctx, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get after Release of a moved row = %v, want ErrNotFound", err)
	}
	if w := waitingFor(t, s, "alice"); len(w) != 1 || w[0].sealed != tok.Sealed {
		t.Errorf("waiting %+v after Release, want the moved row alone", w)
	}
}
