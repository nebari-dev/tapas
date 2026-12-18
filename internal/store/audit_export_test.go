package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/audit"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// The export states of an audit row, as the migration's comment gives them.
const (
	stateWaiting  = 0
	stateSetAside = 1
	stateSent     = 2
	stateNotSent  = 3
)

// exportRow is a row's export columns, read straight from the table.
type exportRow struct {
	state    int
	failedAt int64
	failure  string
}

func readExport(t *testing.T, s *store.Store, id string) exportRow {
	t.Helper()
	var r exportRow
	err := s.DB().QueryRowContext(ctx, "SELECT export_state, export_failed_at, export_failure FROM audit_events WHERE id = $1", id).
		Scan(&r.state, &r.failedAt, &r.failure)
	if err != nil {
		t.Fatalf("read export state of %s: %v", id, err)
	}
	return r
}

// drainExport marks sent every row waiting now, so a test sees only its own rows.
func drainExport(t *testing.T, s *store.Store) {
	t.Helper()
	x := s.AuditExport()
	for {
		rows, err := x.Pending(ctx, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 0 {
			return
		}
		ids := make([]string, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		if err := x.Sent(ctx, ids); err != nil {
			t.Fatal(err)
		}
	}
}

func pendingIDs(t *testing.T, s *store.Store, limit int) []string {
	t.Helper()
	rows, err := s.AuditExport().Pending(ctx, limit)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return ids
}

// appendAt appends a row of a known action at at and answers its ID.
func appendAt(t *testing.T, s *store.Store, id string, at time.Time) string {
	t.Helper()
	if err := s.Audit().Append(ctx, store.AuditEvent{ID: id, At: at, Actor: "alice", Via: "session", Action: "app.create", ObjectKind: "app", ObjectID: "a1", Allowed: true}); err != nil {
		t.Fatal(err)
	}
	return id
}

func newestID(t *testing.T, s *store.Store) string {
	t.Helper()
	events, err := s.Audit().List(ctx, 1)
	if err != nil || len(events) == 0 {
		t.Fatalf("List = %v, %v", events, err)
	}
	return events[0].ID
}

func stats(t *testing.T, s *store.Store) audit.Stats {
	t.Helper()
	st, err := s.AuditExport().Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// Every new row waits for export, whoever wrote it: a store write, Append,
// and a statement that does not name the export columns, as a binary of the
// version before writes it during an upgrade.
func TestNewAuditRowsWaitWhoeverWroteThem(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		write func(t *testing.T, s *store.Store) string
	}{
		{"a store write", func(t *testing.T, s *store.Store) string {
			createApp(t, s, "alice", "lab")
			return newestID(t, s)
		}},
		{"Append", func(t *testing.T, s *store.Store) string {
			return appendAt(t, s, "e1", t0)
		}},
		{"an insert that does not name the export columns", func(t *testing.T, s *store.Store) string {
			storetest.Exec(t, s, `INSERT INTO audit_events (id, at, actor, via, action, object_kind, object_name, object_id,
				object_namespace, object_owner, allowed, detail) VALUES ('old-binary', 1, 'alice', 'session', 'app.create', 'app', '', 'a1', '', '', ?, '{}')`, true)
			return "old-binary"
		}},
		{"a write by the command line", func(t *testing.T, s *store.Store) string {
			if err := s.LocalAccounts().Put(ctx, model.Actor{System: model.SystemCLI}, store.LocalAccount{Username: "newcomer", Hash: "h"}); err != nil {
				t.Fatal(err)
			}
			return newestID(t, s)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			drainExport(t, s)
			id := tt.write(t, s)
			if got := readExport(t, s, id); got != (exportRow{state: stateWaiting}) {
				t.Errorf("export columns = %+v, want waiting", got)
			}
			if got := pendingIDs(t, s, 10); !slices.Equal(got, []string{id}) {
				t.Errorf("Pending = %v, want [%s]", got, id)
			}
			if st := stats(t, s); st.Rows != 1 || st.Oldest.IsZero() {
				t.Errorf("Stats = %+v, want one waiting", st)
			}
		})
	}
}

// The migration marks every row that existed as not for export, and the
// rows written after it wait.
func TestRowsFromBeforeTheMigrationAreNotForExport(t *testing.T) {
	t.Parallel()
	s := storetest.Open(t, storetest.Config(t))
	if err := s.MigrateTo(ctx, 40); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"before-1", "before-2"} {
		storetest.Exec(t, s, `INSERT INTO audit_events (id, at, actor, via, action, object_kind, object_name, object_id,
			object_namespace, object_owner, allowed, detail) VALUES (?, 1, 'alice', 'session', 'app.create', 'app', '', 'a1', '', '', ?, '{}')`, id, true)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"before-1", "before-2"} {
		if got := readExport(t, s, id); got != (exportRow{state: stateNotSent}) {
			t.Errorf("%s: export columns = %+v, want not for export", id, got)
		}
	}
	after := appendAt(t, s, "after", t0)
	if got := pendingIDs(t, s, 10); !slices.Equal(got, []string{after}) {
		t.Errorf("Pending = %v, want only the row written after the migration", got)
	}
	if st := stats(t, s); st != (audit.Stats{Rows: 1, Oldest: t0}) {
		t.Errorf("Stats = %+v", st)
	}
}

// Pending resolves each row's people when it is read: a Keycloak person to
// their subject, a local account's person to people.id, a trusted agent to
// the app ID recorded on the row, a system actor to its component; an
// account object to the people.id of that local account, or nothing.
func TestPendingResolvesIdentifiers(t *testing.T) {
	t.Parallel()
	type people struct{ kc, local model.Person }
	cli := model.Actor{System: model.SystemCLI}
	tests := []struct {
		name string
		// write writes one row and answers it as Pending should, without
		// its ID, time and detail.
		write func(t *testing.T, s *store.Store, p people) audit.Row
	}{
		{"a Keycloak person by session, and the owner", func(t *testing.T, s *store.Store, p people) audit.Row {
			app := createApp(t, s, p.kc.Name, "lab")
			return audit.Row{Action: "app.create", Allowed: true, Via: "session", ActorSubject: "kc-sub", ObjectKind: "app", ObjectID: app.ID, ObjectName: "lab", OwnerSubject: "kc-sub"}
		}},
		{"a local account's person by token", func(t *testing.T, s *store.Store, p people) audit.Row {
			app, err := s.Apps().Create(ctx, model.Actor{Person: p.local.Name, Token: "tok1"}, newApp(p.local.Name, "lab"))
			if err != nil {
				t.Fatal(err)
			}
			return audit.Row{Action: "app.create", Allowed: true, Via: "token:tok1", ActorSubject: p.local.ID, ObjectKind: "app", ObjectID: app.ID, ObjectName: "lab", OwnerSubject: p.local.ID}
		}},
		{"a person removed after the row was written", func(t *testing.T, s *store.Store, p people) audit.Row {
			app := createApp(t, s, p.local.Name, "lab")
			// javo user remove deletes the account, sessions and tokens and
			// leaves the people row.
			if err := s.LocalAccounts().Delete(ctx, cli, "lou"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Sessions().DeleteFor(ctx, cli, p.local.Name); err != nil {
				t.Fatal(err)
			}
			return audit.Row{Action: "app.create", Allowed: true, Via: "session", ActorSubject: p.local.ID, ObjectKind: "app", ObjectID: app.ID, ObjectName: "lab", OwnerSubject: p.local.ID}
		}},
		{"a person Tapas does not know", func(t *testing.T, s *store.Store, p people) audit.Row {
			app := createApp(t, s, "nobody", "lab")
			return audit.Row{Action: "app.create", Allowed: true, Via: "session", ObjectKind: "app", ObjectID: app.ID, ObjectName: "lab"}
		}},
		{"a trusted agent whose app was purged", func(t *testing.T, s *store.Store, p people) audit.Row {
			agent := createApp(t, s, p.kc.Name, "agent")
			made, err := s.Apps().Create(ctx, model.Actor{Person: p.kc.Name, Token: "tok2", App: agent.ObjectName()}, newApp(p.kc.Name, "made"))
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Apps().MarkDeleted(ctx, alice, agent.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.Apps().Purge(ctx, alice, agent.ID); err != nil {
				t.Fatal(err)
			}
			return audit.Row{Action: "app.create", Allowed: true, Via: "trusted", ActorSubject: agent.ID, ObjectKind: "app", ObjectID: made.ID, ObjectName: "made", OwnerSubject: "kc-sub"}
		}},
		{"a trusted agent's appended row", func(t *testing.T, s *store.Store, p people) audit.Row {
			agent := createApp(t, s, p.kc.Name, "agent")
			who, via := store.ActorStrings(model.Actor{Person: p.kc.Name, App: agent.ObjectName()})
			if err := s.Audit().Append(ctx, store.AuditEvent{Actor: who, Via: via, Action: "file.read", ObjectKind: "file", ObjectOwner: who, Allowed: true}); err != nil {
				t.Fatal(err)
			}
			return audit.Row{Action: "file.read", Allowed: true, Via: "trusted", ActorSubject: agent.ID, ObjectKind: "file"}
		}},
		{"a trusted row whose actor has no app: prefix", func(t *testing.T, s *store.Store, p people) audit.Row {
			agent := createApp(t, s, p.kc.Name, "agent")
			// The actor is the app's object name itself, so a lookup that
			// did not need the prefix would find the app.
			if err := s.Audit().Append(ctx, store.AuditEvent{Actor: agent.ObjectName(), Via: "trusted", Action: "file.read", ObjectKind: "file", Allowed: true}); err != nil {
				t.Fatal(err)
			}
			return audit.Row{Action: "file.read", Allowed: true, Via: "trusted", ObjectKind: "file"}
		}},
		{"a system actor", func(t *testing.T, s *store.Store, p people) audit.Row {
			if err := s.LocalAccounts().Put(ctx, cli, store.LocalAccount{Username: "newcomer", Hash: "h"}); err != nil {
				t.Fatal(err)
			}
			return audit.Row{Action: "account.put", Allowed: true, Via: "system", System: "cli", ObjectKind: "account"}
		}},
		{"a person object", func(t *testing.T, s *store.Store, p people) audit.Row {
			if _, _, err := s.OfflineTokens().Block(ctx, alice, p.kc.Name); err != nil {
				t.Fatal(err)
			}
			return audit.Row{Action: "agent_access.revoke", Allowed: true, Via: "session", ObjectKind: "person", ObjectSubject: "kc-sub"}
		}},
		{"an account with a person", func(t *testing.T, s *store.Store, p people) audit.Row {
			if err := s.LocalAccounts().Put(ctx, alice, store.LocalAccount{Username: "lou", Hash: "h2"}); err != nil {
				t.Fatal(err)
			}
			return audit.Row{Action: "account.put", Allowed: true, Via: "session", ObjectKind: "account", ObjectSubject: p.local.ID}
		}},
		{"an account with no person yet", func(t *testing.T, s *store.Store, p people) audit.Row {
			if err := s.LocalAccounts().Put(ctx, alice, store.LocalAccount{Username: "newcomer", Hash: "h"}); err != nil {
				t.Fatal(err)
			}
			return audit.Row{Action: "account.put", Allowed: true, Via: "session", ObjectKind: "account"}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			var p people
			var err error
			if p.kc, err = s.People(uidRange).Ensure(ctx, store.Claims{Issuer: "https://idp.example.com", Subject: "kc-sub", Username: "kim"}); err != nil {
				t.Fatal(err)
			}
			if p.local, err = s.People(uidRange).Ensure(ctx, store.Claims{Issuer: model.LocalIssuer, Subject: "lou", Username: "lou"}); err != nil {
				t.Fatal(err)
			}
			if err := s.LocalAccounts().Put(ctx, alice, store.LocalAccount{Username: "lou", Hash: "h", PersonID: p.local.ID}); err != nil {
				t.Fatal(err)
			}
			drainExport(t, s)
			want := tt.write(t, s, p)
			rows, err := s.AuditExport().Pending(ctx, 100)
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(rows, func(r audit.Row) bool { return r.Action == want.Action && r.Via == want.Via })
			if i < 0 {
				t.Fatalf("Pending %+v has no %s row", rows, want.Action)
			}
			got := rows[i]
			if got.ID == "" || got.At.IsZero() {
				t.Errorf("row %+v: want an ID and a time", got)
			}
			want.ID, want.At, want.Detail = got.ID, got.At, got.Detail
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Pending row\n got %+v\nwant %+v", got, want)
			}
			if err := audit.Translate(got).Validate(); err != nil {
				t.Errorf("the event of %+v is not valid: %v", got, err)
			}
		})
	}
}

// Pending answers the oldest waiting rows by (at, id), also one whose at is
// older than rows already sent; Newest answers the newest waiting row.
func TestPendingAndNewestOrder(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	drainExport(t, s)
	x := s.AuditExport()
	if _, ok, err := x.Newest(ctx); err != nil || ok {
		t.Fatalf("Newest with none waiting = %v, %v", ok, err)
	}
	sent := []string{appendAt(t, s, "s1", t0.Add(2*time.Minute)), appendAt(t, s, "s2", t0.Add(3*time.Minute))}
	if err := x.Sent(ctx, sent); err != nil {
		t.Fatal(err)
	}
	appendAt(t, s, "c-later", t0.Add(4*time.Minute))
	appendAt(t, s, "b-same", t0)
	appendAt(t, s, "a-same", t0)
	appendAt(t, s, "late-but-old", t0.Add(time.Minute))
	if got, want := pendingIDs(t, s, 10), []string{"a-same", "b-same", "late-but-old", "c-later"}; !slices.Equal(got, want) {
		t.Errorf("Pending = %v, want %v", got, want)
	}
	if got, want := pendingIDs(t, s, 2), []string{"a-same", "b-same"}; !slices.Equal(got, want) {
		t.Errorf("Pending(2) = %v, want %v", got, want)
	}
	r, ok, err := x.Newest(ctx)
	if err != nil || !ok || r.ID != "c-later" || !r.At.Equal(t0.Add(4*time.Minute)) {
		t.Errorf("Newest = %+v, %v, %v, want c-later", r, ok, err)
	}
	if st := stats(t, s); st != (audit.Stats{Rows: 4, Oldest: t0}) {
		t.Errorf("Stats = %+v", st)
	}
}

// leaseRow reads the lease's holder and until.
func leaseRow(t *testing.T, s *store.Store) (string, int64) {
	t.Helper()
	var holder string
	var until int64
	if err := s.DB().QueryRowContext(ctx, "SELECT holder, until FROM audit_export_lease WHERE name = 'export'").Scan(&holder, &until); err != nil {
		t.Fatal(err)
	}
	return holder, until
}

// One holder at a time, judged by the database's clock; a lease that ran out
// is taken by another; the holder's own Lease renews it.
func TestAuditExportLease(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		before func(t *testing.T, s *store.Store)
		holder string
		want   bool
	}{
		{name: "a free lease is taken", holder: "pod-a", want: true},
		{name: "another's lease that holds is refused", holder: "pod-b", before: func(t *testing.T, s *store.Store) {
			storetest.Exec(t, s, "INSERT INTO audit_export_lease (name, holder, until) VALUES ('export', 'pod-a', ?)", engineNowMillis(t, s)+3000)
		}},
		{name: "another's lease that ran out is taken", holder: "pod-b", want: true, before: func(t *testing.T, s *store.Store) {
			storetest.Exec(t, s, "INSERT INTO audit_export_lease (name, holder, until) VALUES ('export', 'pod-a', ?)", engineNowMillis(t, s)-3000)
		}},
		{name: "the holder's own lease is renewed", holder: "pod-a", want: true, before: func(t *testing.T, s *store.Store) {
			storetest.Exec(t, s, "INSERT INTO audit_export_lease (name, holder, until) VALUES ('export', 'pod-a', ?)", engineNowMillis(t, s)+3000)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			if tt.before != nil {
				tt.before(t, s)
			}
			// Read by the clock Lease judges with (the store's own fragment):
			// the engine's other clock functions can round a millisecond apart.
			from, err := s.DBNowMillis(ctx)
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.AuditExport().Lease(ctx, tt.holder, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("Lease = %v, want %v", got, tt.want)
			}
			holder, until := leaseRow(t, s)
			if tt.want && (holder != tt.holder || until < from+time.Minute.Milliseconds()) {
				t.Errorf("lease = %s until %d, want %s until at least %d", holder, until, tt.holder, from+time.Minute.Milliseconds())
			}
			if !tt.want && holder == tt.holder {
				t.Errorf("a refused Lease took the lease")
			}
		})
	}
}

// Two holders racing for a free lease: exactly one wins.
func TestAuditExportLeaseRace(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	const holders = 8
	var wg sync.WaitGroup
	won := make([]bool, holders)
	errs := make([]error, holders)
	start := make(chan struct{})
	for i := range holders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			won[i], errs[i] = s.AuditExport().Lease(ctx, fmt.Sprintf("pod-%d", i), time.Minute)
		}()
	}
	close(start)
	wg.Wait()
	winners := 0
	for i := range holders {
		if errs[i] != nil {
			t.Errorf("pod-%d: %v", i, errs[i])
		}
		if won[i] {
			winners++
		}
	}
	if winners != 1 {
		t.Errorf("%d holders took the lease, want 1", winners)
	}
}

// Sent marks only waiting rows sent, is idempotent, and returns the refusals
// in a row to 0 only when it changed a row; SetAside changes only a waiting
// row and counts a refusal only for a row it changed.
func TestAuditExportSentAndSetAside(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// do runs on a store with the rows w1, w2 waiting, a1 set aside, d1
		// not for export, and refused at 2.
		do          func(t *testing.T, x *store.AuditExport) error
		want        map[string]int
		wantFailure map[string]string
		refused     int
	}{
		{name: "Sent marks waiting rows sent and resets the refusals",
			do:      func(t *testing.T, x *store.AuditExport) error { return x.Sent(ctx, []string{"w1", "w2"}) },
			want:    map[string]int{"w1": stateSent, "w2": stateSent},
			refused: 0},
		{name: "Sent twice is Sent once",
			do: func(t *testing.T, x *store.AuditExport) error {
				if err := x.Sent(ctx, []string{"w1"}); err != nil {
					return err
				}
				return x.Sent(ctx, []string{"w1"})
			},
			want:    map[string]int{"w1": stateSent},
			refused: 0},
		{name: "Sent leaves a set-aside row, one not for export and an unknown ID, and the refusals",
			do:      func(t *testing.T, x *store.AuditExport) error { return x.Sent(ctx, []string{"a1", "d1", "missing"}) },
			want:    map[string]int{"a1": stateSetAside, "d1": stateNotSent},
			refused: 2},
		{name: "Sent of no IDs does nothing",
			do:      func(t *testing.T, x *store.AuditExport) error { return x.Sent(ctx, nil) },
			want:    map[string]int{"w1": stateWaiting},
			refused: 2},
		{name: "SetAside refused by the pipeline counts a refusal",
			do:          func(t *testing.T, x *store.AuditExport) error { return x.SetAside(ctx, "w1", "400", true) },
			want:        map[string]int{"w1": stateSetAside, "w2": stateWaiting},
			wantFailure: map[string]string{"w1": "400"},
			refused:     3},
		{name: "SetAside of an event Tapas found invalid counts none",
			do:          func(t *testing.T, x *store.AuditExport) error { return x.SetAside(ctx, "w1", "action.pattern", false) },
			want:        map[string]int{"w1": stateSetAside},
			wantFailure: map[string]string{"w1": "action.pattern"},
			refused:     2},
		{name: "SetAside leaves a row that is no longer waiting, and the count",
			do: func(t *testing.T, x *store.AuditExport) error {
				for _, id := range []string{"a1", "d1", "missing"} {
					if err := x.SetAside(ctx, id, "500", true); err != nil {
						return err
					}
				}
				return nil
			},
			want:        map[string]int{"a1": stateSetAside, "d1": stateNotSent},
			wantFailure: map[string]string{"a1": "earlier", "d1": ""},
			refused:     2},
		{name: "SetAside of a row another replica sent leaves it sent",
			do: func(t *testing.T, x *store.AuditExport) error {
				if err := x.Sent(ctx, []string{"w1"}); err != nil {
					return err
				}
				return x.SetAside(ctx, "w1", "400", true)
			},
			want:        map[string]int{"w1": stateSent},
			wantFailure: map[string]string{"w1": ""},
			refused:     0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			drainExport(t, s)
			for _, id := range []string{"w1", "w2", "a1", "d1"} {
				appendAt(t, s, id, t0)
			}
			storetest.Exec(t, s, "UPDATE audit_events SET export_state = 1, export_failed_at = 5, export_failure = 'earlier' WHERE id = 'a1'")
			storetest.Exec(t, s, "UPDATE audit_events SET export_state = 3 WHERE id = 'd1'")
			storetest.Exec(t, s, "INSERT INTO audit_export_lease (name, holder, until, refused) VALUES ('export', '', 0, 2)")
			start := time.Now()
			if err := tt.do(t, s.AuditExport()); err != nil {
				t.Fatal(err)
			}
			for id, state := range tt.want {
				got := readExport(t, s, id)
				if got.state != state {
					t.Errorf("%s: state %d, want %d", id, got.state, state)
				}
				if failure, ok := tt.wantFailure[id]; ok && got.failure != failure {
					t.Errorf("%s: failure %q, want %q", id, got.failure, failure)
				}
				if tt.wantFailure[id] != "" && tt.wantFailure[id] != "earlier" && got.failedAt < start.UnixMilli() {
					t.Errorf("%s: failed at %d, want the time it was set aside", id, got.failedAt)
				}
			}
			if st := stats(t, s); st.Refused != tt.refused {
				t.Errorf("refused in a row = %d, want %d", st.Refused, tt.refused)
			}
		})
	}
}

// Sent marks a batch of 200 with one statement.
func TestAuditExportSentIsOneStatement(t *testing.T) {
	t.Parallel()
	q := store.SentQuery(200)
	if strings.Count(q, "UPDATE") != 1 || strings.Contains(q, ";") || !strings.Contains(q, "$200)") || strings.Contains(q, "$201") {
		t.Errorf("Sent's statement for 200 IDs:\n%s", q)
	}
	s := storetest.New(t)
	drainExport(t, s)
	ids := make([]string, 200)
	for i := range ids {
		ids[i] = appendAt(t, s, fmt.Sprintf("e%03d", i), t0.Add(time.Duration(i)*time.Millisecond))
	}
	if err := s.AuditExport().Sent(ctx, ids); err != nil {
		t.Fatal(err)
	}
	if st := stats(t, s); st.Rows != 0 {
		t.Errorf("Stats after sending 200 = %+v, want none waiting", st)
	}
}

// Stats counts the waiting rows and their oldest time, the rows set aside
// and the refusals in a row; with nothing it is zero.
func TestAuditExportStats(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	drainExport(t, s)
	if st := stats(t, s); st != (audit.Stats{}) {
		t.Errorf("Stats of nothing = %+v", st)
	}
	appendAt(t, s, "w1", t0.Add(time.Minute))
	appendAt(t, s, "w2", t0)
	appendAt(t, s, "w3", t0.Add(2*time.Minute))
	x := s.AuditExport()
	if err := x.SetAside(ctx, "w3", "400", true); err != nil {
		t.Fatal(err)
	}
	if st := stats(t, s); st != (audit.Stats{Rows: 2, Oldest: t0, SetAside: 1, Refused: 1}) {
		t.Errorf("Stats = %+v", st)
	}
}

// queryText is the statement named name in queries/<file>, without its
// comments.
func queryText(t *testing.T, file, name string) string {
	t.Helper()
	b, err := os.ReadFile("queries/" + file)
	if err != nil {
		t.Fatal(err)
	}
	for _, block := range strings.Split(string(b), "\n\n") {
		if !strings.Contains(block, "-- name: "+name+" ") {
			continue
		}
		var lines []string
		for _, l := range strings.Split(block, "\n") {
			if !strings.HasPrefix(strings.TrimSpace(l), "--") {
				lines = append(lines, l)
			}
		}
		return strings.TrimSuffix(strings.TrimSpace(strings.Join(lines, "\n")), ";")
	}
	t.Fatalf("no query %s in %s", name, file)
	return ""
}

// The queries of waiting and set-aside rows use the two partial indexes on
// both engines. Postgres is told not to scan the table, which on a test's
// few rows it would rather do: what is tested is that the index fits the
// query, so the planner can use it.
func TestAuditExportQueriesUseThePartialIndexes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		query string
		args  []any
		index string
	}{
		{"AuditExportPending", []any{model.LocalIssuer, 200}, "audit_events_waiting"},
		{"AuditExportNewest", []any{model.LocalIssuer}, "audit_events_waiting"},
		{"AuditExportWaitingStats", nil, "audit_events_waiting"},
		{"AuditExportSetAsideCount", nil, "audit_events_set_aside"},
		{"AuditExportSetAsideList", []any{100}, "audit_events_set_aside"},
		{"CountWaitingAuditEventsBefore", []any{t0.UnixMilli()}, "audit_events_waiting"},
		{"DiscardWaitingAuditEvents", []any{t0.UnixMilli()}, "audit_events_waiting"},
		{"AuditExportSwitchNewest", nil, "audit_events_switch"},
	}
	s := storetest.New(t)
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			plan := explain(t, s, queryText(t, "audit_export.sql", tt.query), tt.args...)
			if !strings.Contains(plan, tt.index) {
				t.Errorf("plan does not use %s:\n%s", tt.index, plan)
			}
		})
	}
}

// explain is the engine's plan of query, as text.
func explain(t *testing.T, s *store.Store, query string, args ...any) string {
	t.Helper()
	c, err := s.DB().Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	prefix := "EXPLAIN QUERY PLAN "
	if storetest.Engine() == store.EnginePostgres {
		prefix = "EXPLAIN "
		if _, err := c.ExecContext(ctx, "SET enable_seqscan = off"); err != nil {
			t.Fatal(err)
		}
		defer func() { _, _ = c.ExecContext(context.Background(), "RESET enable_seqscan") }()
	}
	rows, err := c.QueryContext(ctx, prefix+query, args...)
	if err != nil {
		t.Fatalf("explain %s: %v", query, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var plan strings.Builder
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		for _, v := range vals {
			plan.WriteString(v.String + " ")
		}
		plan.WriteString("\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return plan.String()
}

// switchRow is one audit row of the switch, read straight from the table.
type switchRow struct {
	actor, via, action, kind, name string
}

// switchRows answers the rows of the switch, oldest first.
func switchRows(t *testing.T, s *store.Store) []switchRow {
	t.Helper()
	rows, err := s.DB().QueryContext(ctx, "SELECT actor, via, action, object_kind, object_name FROM audit_events"+
		" WHERE action IN ('audit.export.enabled', 'audit.export.disabled') ORDER BY at, id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []switchRow
	for rows.Next() {
		var r switchRow
		if err := rows.Scan(&r.actor, &r.via, &r.action, &r.kind, &r.name); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// The switch writes a row only when export changes from what the newest
// switch row says, none being off: off to on and on to off each write one,
// a restart writes none, and a default install that never turns export on
// writes neither.
func TestAuditExportSwitch(t *testing.T) {
	t.Parallel()
	enabled := switchRow{actor: model.SystemGateway, via: "system", action: "audit.export.enabled", kind: "settings", name: "audit.export"}
	disabled := switchRow{actor: model.SystemGateway, via: "system", action: "audit.export.disabled", kind: "settings", name: "audit.export"}
	tests := []struct {
		name  string
		calls []bool
		want  []switchRow
	}{
		{name: "a default install writes neither row", calls: []bool{false, false}},
		{name: "off to on writes one row", calls: []bool{true}, want: []switchRow{enabled}},
		{name: "a restart with export on writes none", calls: []bool{true, true, true}, want: []switchRow{enabled}},
		{name: "on to off writes one row", calls: []bool{true, false}, want: []switchRow{enabled, disabled}},
		{name: "a restart with export off writes none", calls: []bool{true, false, false}, want: []switchRow{enabled, disabled}},
		{name: "off to on again writes one row", calls: []bool{true, false, true}, want: []switchRow{enabled, disabled, enabled}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			for _, on := range tt.calls {
				if err := s.AuditExport().Switch(ctx, on); err != nil {
					t.Fatalf("Switch(%v): %v", on, err)
				}
			}
			if got := switchRows(t, s); !slices.Equal(got, tt.want) {
				t.Errorf("switch rows = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// The switch changes no other row: the lease, its refusals in a row and the
// export state of the rows that exist are as they were.
func TestAuditExportSwitchChangesNoOtherRow(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		lease bool
	}{
		{name: "with a lease row", lease: true},
		{name: "with no lease row"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			drainExport(t, s)
			waiting := appendAt(t, s, "w1", t0)
			aside := appendAt(t, s, "a1", t0.Add(time.Second))
			storetest.Exec(t, s, "UPDATE audit_events SET export_state = 1, export_failed_at = 5, export_failure = 'earlier' WHERE id = 'a1'")
			if tt.lease {
				storetest.Exec(t, s, "INSERT INTO audit_export_lease (name, holder, until, refused) VALUES ('export', 'pod-a', 1234, 2)")
			}
			if err := s.AuditExport().Switch(ctx, true); err != nil {
				t.Fatal(err)
			}
			if got := readExport(t, s, waiting); got != (exportRow{state: stateWaiting}) {
				t.Errorf("w1 export columns = %+v, want waiting", got)
			}
			if got := readExport(t, s, aside); got != (exportRow{state: stateSetAside, failedAt: 5, failure: "earlier"}) {
				t.Errorf("a1 export columns = %+v, want set aside as it was", got)
			}
			st := stats(t, s)
			if tt.lease {
				if holder, until := leaseRow(t, s); holder != "pod-a" || until != 1234 {
					t.Errorf("lease = %s until %d, want pod-a until 1234", holder, until)
				}
				if st.Refused != 2 {
					t.Errorf("refusals in a row = %d, want 2", st.Refused)
				}
			} else if st.Refused != 0 {
				t.Errorf("refusals in a row = %d, want 0", st.Refused)
			}
			// The lease is still free for a holder to take: pod-a's ran out.
			if took, err := s.AuditExport().Lease(ctx, "pod-b", time.Minute); err != nil || !took {
				t.Errorf("Lease = %v, %v, want true", took, err)
			}
		})
	}
}

// Replicas that start at once with export on write one row between them,
// whether or not the lease row exists yet.
func TestAuditExportSwitchReplicas(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		lease bool
	}{
		{name: "with a lease row", lease: true},
		{name: "with no lease row"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			if tt.lease {
				storetest.Exec(t, s, "INSERT INTO audit_export_lease (name, holder, until, refused) VALUES ('export', 'pod-a', 1234, 0)")
			}
			const replicas = 8
			var wg sync.WaitGroup
			errs := make([]error, replicas)
			start := make(chan struct{})
			for i := range replicas {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					errs[i] = s.AuditExport().Switch(ctx, true)
				}()
			}
			close(start)
			wg.Wait()
			for i, err := range errs {
				if err != nil {
					t.Errorf("replica %d: %v", i, err)
				}
			}
			if got := switchRows(t, s); len(got) != 1 || got[0].action != "audit.export.enabled" {
				t.Errorf("switch rows = %+v, want one audit.export.enabled", got)
			}
		})
	}
}

// Rows written while export was off, by the gateway and by a javo command,
// wait and are sent oldest first once it is on, with both switch rows in
// their place (Q62). Each translates to a valid event; the switch rows are
// the gateway's, about the setting audit.export.
func TestAuditExportSwitchBacklog(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	drainExport(t, s)
	x := s.AuditExport()
	sw := func(on bool) {
		t.Helper()
		if err := x.Switch(ctx, on); err != nil {
			t.Fatal(err)
		}
	}
	var want []string
	sw(true)
	want = append(want, newestID(t, s))
	createApp(t, s, "alice", "on-before")
	want = append(want, newestID(t, s))
	sw(false)
	want = append(want, newestID(t, s))
	createApp(t, s, "alice", "while-off")
	want = append(want, newestID(t, s))
	if err := s.LocalAccounts().Put(ctx, model.Actor{System: model.SystemCLI}, store.LocalAccount{Username: "newcomer", Hash: "h"}); err != nil {
		t.Fatal(err)
	}
	want = append(want, newestID(t, s))
	sw(true)
	want = append(want, newestID(t, s))

	rows, err := x.Pending(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		got = append(got, r.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Pending = %v, want %v", got, want)
	}
	for i, action := range map[int]string{0: "audit.export.enabled", 2: "audit.export.disabled", 5: "audit.export.enabled"} {
		e := audit.Translate(rows[i])
		if err := e.Validate(); err != nil {
			t.Errorf("row %d: Validate: %v", i, err)
		}
		if e.Action != action || e.ActorKind != "system" || e.ActorComponent != "gateway" || e.ViaKind != "system" ||
			e.ObjectKind != "settings" || e.ObjectID != "audit.export" {
			t.Errorf("row %d: event = %+v, want %s by the gateway on settings audit.export", i, e, action)
		}
	}
}

// leaseRows answers how many rows audit_export_lease has.
func leaseRows(t *testing.T, s *store.Store) int {
	t.Helper()
	var n int
	if err := s.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_export_lease").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A Switch that changes nothing takes no lock and writes nothing: a
// never-switched install that keeps export off creates no lease row, and a
// restart with export on leaves the lease row as it was, not even its
// refusals rewritten. A Switch that changes export on Postgres may create
// the lease row it locks.
func TestAuditExportSwitchUnchangedWritesNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		before  []bool
		on      bool
		noLease bool // no lease row before or after
	}{
		{name: "a never-switched install keeping export off", on: false, noLease: true},
		{name: "a restart with export off", before: []bool{true, false}, on: false},
		{name: "a restart with export on", before: []bool{true}, on: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			for _, on := range tt.before {
				if err := s.AuditExport().Switch(ctx, on); err != nil {
					t.Fatal(err)
				}
			}
			leaseBefore := leaseRows(t, s)
			rowsBefore := len(switchRows(t, s))
			// Hold SQLite's write lock, or the lease row's lock on Postgres,
			// for the whole call: a Switch that writes would wait for it and
			// fail with the context's deadline.
			tx, err := s.DB().BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if _, err := tx.ExecContext(ctx, "INSERT INTO audit_export_lease (name, holder, until, refused) VALUES ('export', 'pod-a', 1234, 0)"+
				" ON CONFLICT (name) DO UPDATE SET refused = audit_export_lease.refused"); err != nil {
				t.Fatal(err)
			}
			short, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if err := s.AuditExport().Switch(short, tt.on); err != nil {
				t.Fatalf("Switch(%v) with the lock held elsewhere: %v", tt.on, err)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			if got := len(switchRows(t, s)); got != rowsBefore {
				t.Errorf("switch rows = %d, want %d", got, rowsBefore)
			}
			if got := leaseRows(t, s); got != leaseBefore || (tt.noLease && got != 0) {
				t.Errorf("lease rows = %d, want %d (none: %v)", got, leaseBefore, tt.noLease)
			}
		})
	}
}

// operatorRow is one audit row an operator's command wrote, read straight
// from the table.
type operatorRow struct {
	actor, via, kind, id, name string
	detail                     map[string]any
	state                      int
}

// operatorRows answers the rows of action, oldest first.
func operatorRows(t *testing.T, s *store.Store, action string) []operatorRow {
	t.Helper()
	rows, err := s.DB().QueryContext(ctx, "SELECT actor, via, object_kind, object_id, object_name, detail, export_state FROM audit_events"+
		" WHERE action = $1 ORDER BY at, id", action)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []operatorRow
	for rows.Next() {
		var r operatorRow
		var detail string
		if err := rows.Scan(&r.actor, &r.via, &r.kind, &r.id, &r.name, &detail, &r.state); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(detail), &r.detail); err != nil {
			t.Fatalf("detail %q: %v", detail, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func auditRowCount(t *testing.T, s *store.Store) int {
	t.Helper()
	var n int
	if err := s.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_events").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// setAsideFixture is a store with the rows w1 waiting, a1 set aside (failed
// at 5 for "earlier"), a2 set aside (failed at 3 for "400"), s1 sent and d1
// not for export, nothing else waiting, and refused at 2.
func setAsideFixture(t *testing.T) *store.Store {
	t.Helper()
	s := storetest.New(t)
	drainExport(t, s)
	appendAt(t, s, "w1", t0)
	appendAt(t, s, "a1", t0.Add(time.Minute))
	appendAt(t, s, "a2", t0.Add(2*time.Minute))
	appendAt(t, s, "s1", t0)
	appendAt(t, s, "d1", t0)
	storetest.Exec(t, s, "UPDATE audit_events SET export_state = 1, export_failed_at = 5, export_failure = 'earlier' WHERE id = 'a1'")
	storetest.Exec(t, s, "UPDATE audit_events SET export_state = 1, export_failed_at = 3, export_failure = '400' WHERE id = 'a2'")
	storetest.Exec(t, s, "UPDATE audit_events SET export_state = 2 WHERE id = 's1'")
	storetest.Exec(t, s, "UPDATE audit_events SET export_state = 3 WHERE id = 'd1'")
	storetest.Exec(t, s, "INSERT INTO audit_export_lease (name, holder, until, refused) VALUES ('export', '', 0, 2)")
	return s
}

// SetAsideList answers the set-aside rows only, in the order they were set
// aside, at most limit, each with what the operator needs to decide.
func TestAuditExportSetAsideList(t *testing.T) {
	t.Parallel()
	a2 := store.SetAside{ID: "a2", At: t0.Add(2 * time.Minute), Action: "app.create", FailedAt: time.UnixMilli(3).UTC(), Failure: "400"}
	a1 := store.SetAside{ID: "a1", At: t0.Add(time.Minute), Action: "app.create", FailedAt: time.UnixMilli(5).UTC(), Failure: "earlier"}
	tests := []struct {
		name  string
		limit int
		want  []store.SetAside
	}{
		{"all of them, the first set aside first", 100, []store.SetAside{a2, a1}},
		{"at most limit", 1, []store.SetAside{a2}},
	}
	s := setAsideFixture(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.AuditExport().SetAsideList(ctx, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("SetAsideList(%d) =\n %+v\nwant\n %+v", tt.limit, got, tt.want)
			}
		})
	}
	t.Run("none set aside", func(t *testing.T) {
		s := storetest.New(t)
		got, err := s.AuditExport().SetAsideList(ctx, 100)
		if err != nil || len(got) != 0 {
			t.Errorf("SetAsideList of none = %+v, %v", got, err)
		}
	})
}

// Retry makes a set-aside row wait again and clears its failure; Discard
// marks it not for export and keeps its failure. Each writes its own audit
// row about the event, returns the refusals in a row to 0, and answers
// ErrNotFound, changing nothing, for an ID that is not set aside. No row
// is deleted.
func TestAuditExportRetryAndDiscard(t *testing.T) {
	t.Parallel()
	cli := model.Actor{System: model.SystemCLI}
	type op func(x *store.AuditExport, id string) error
	retry := op(func(x *store.AuditExport, id string) error { return x.Retry(ctx, cli, id) })
	discard := op(func(x *store.AuditExport, id string) error { return x.Discard(ctx, cli, id) })
	type answerCase struct {
		name    string
		do      op
		action  string
		id      string
		want    exportRow // of id, when it is found
		wantErr error
	}
	tests := []answerCase{
		{name: "Retry makes a set-aside row wait again", do: retry, action: "audit.set_aside.retry", id: "a1",
			want: exportRow{state: stateWaiting}},
		{name: "Discard marks a set-aside row not for export and keeps its failure", do: discard, action: "audit.set_aside.discard", id: "a1",
			want: exportRow{state: stateNotSent, failedAt: 5, failure: "earlier"}},
	}
	// Waiting, sent, not for export and unknown.
	for _, id := range []string{"w1", "s1", "d1", "missing"} {
		tests = append(tests,
			answerCase{name: "Retry of " + id, do: retry, action: "audit.set_aside.retry", id: id, wantErr: store.ErrNotFound},
			answerCase{name: "Discard of " + id, do: discard, action: "audit.set_aside.discard", id: id, wantErr: store.ErrNotFound},
		)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := setAsideFixture(t)
			before := map[string]exportRow{}
			for _, id := range []string{"w1", "a1", "a2", "s1", "d1"} {
				before[id] = readExport(t, s, id)
			}
			count := auditRowCount(t, s)
			err := tt.do(s.AuditExport(), tt.id)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			rows := operatorRows(t, s, tt.action)
			if tt.wantErr != nil {
				for id, was := range before {
					if got := readExport(t, s, id); got != was {
						t.Errorf("%s: export %+v, want it unchanged, %+v", id, got, was)
					}
				}
				if st := stats(t, s); st.Refused != 2 {
					t.Errorf("refused in a row = %d, want 2, unchanged", st.Refused)
				}
				if len(rows) != 0 || auditRowCount(t, s) != count {
					t.Errorf("audit rows %+v, %d rows; want none written, %d rows", rows, auditRowCount(t, s), count)
				}
				return
			}
			if got := readExport(t, s, tt.id); got != tt.want {
				t.Errorf("%s: export %+v, want %+v", tt.id, got, tt.want)
			}
			for id, was := range before {
				if got := readExport(t, s, id); id != tt.id && got != was {
					t.Errorf("%s: export %+v, want it unchanged, %+v", id, got, was)
				}
			}
			if st := stats(t, s); st.Refused != 0 {
				t.Errorf("refused in a row = %d, want 0", st.Refused)
			}
			want := []operatorRow{{actor: model.SystemCLI, via: "system", kind: "audit_event", id: tt.id, detail: map[string]any{}, state: stateWaiting}}
			if !reflect.DeepEqual(rows, want) {
				t.Errorf("audit rows %+v, want %+v", rows, want)
			}
			if got := auditRowCount(t, s); got != count+1 {
				t.Errorf("%d audit rows, want %d: the one written and none deleted", got, count+1)
			}
		})
	}
}

// DiscardWaitingBefore marks not for export only the rows waiting from
// before the time, answers how many, returns the refusals in a row to 0 and
// writes one audit row with the number, which itself waits to be exported.
// Set-aside, sent and newer rows keep their state, and no row is deleted.
func TestAuditExportDiscardWaitingBefore(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		before    time.Time
		want      int64
		discarded []string
	}{
		{"the rows waiting from before the time", t0, 3, []string{"old1", "old2", "at"}},
		{"a row at the time is not before it", t0.Add(-time.Hour), 1, []string{"old1"}},
		{"none before the time", t0.Add(-2 * time.Hour), 0, nil},
		{"a time after now leaves the command's own row waiting", time.Now().Add(time.Hour), 5, []string{"old1", "old2", "at", "w1", "new"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := setAsideFixture(t)
			appendAt(t, s, "old1", t0.Add(-90*time.Minute))
			appendAt(t, s, "old2", t0.Add(-time.Minute))
			appendAt(t, s, "at", t0.Add(-time.Hour))
			appendAt(t, s, "new", t0.Add(time.Minute))
			ids := []string{"old1", "old2", "at", "w1", "new", "a1", "a2", "s1", "d1"}
			before := map[string]exportRow{}
			for _, id := range ids {
				before[id] = readExport(t, s, id)
			}
			count := auditRowCount(t, s)
			n, err := s.AuditExport().DiscardWaitingBefore(ctx, model.Actor{System: model.SystemCLI}, tt.before)
			if err != nil {
				t.Fatal(err)
			}
			if n != tt.want {
				t.Errorf("discarded %d, want %d", n, tt.want)
			}
			for _, id := range ids {
				want := before[id]
				if slices.Contains(tt.discarded, id) {
					want.state = stateNotSent
				}
				if got := readExport(t, s, id); got != want {
					t.Errorf("%s: export %+v, want %+v", id, got, want)
				}
			}
			if st := stats(t, s); st.Refused != 0 {
				t.Errorf("refused in a row = %d, want 0", st.Refused)
			}
			want := []operatorRow{{actor: model.SystemCLI, via: "system", kind: "audit_event", detail: map[string]any{"count": float64(tt.want)}, state: stateWaiting}}
			if rows := operatorRows(t, s, "audit.waiting.discard"); !reflect.DeepEqual(rows, want) {
				t.Errorf("audit rows %+v, want %+v", rows, want)
			}
			if got := auditRowCount(t, s); got != count+1 {
				t.Errorf("%d audit rows, want %d: the one written and none deleted", got, count+1)
			}
		})
	}
}

// With no lease row yet (export never ran), Retry, Discard and
// DiscardWaitingBefore still succeed, the refusals in a row read 0, and no
// lease row is created.
func TestAuditExportAnswersWithoutALeaseRow(t *testing.T) {
	t.Parallel()
	cli := model.Actor{System: model.SystemCLI}
	tests := []struct {
		name string
		do   func(x *store.AuditExport) error
	}{
		{"Retry", func(x *store.AuditExport) error { return x.Retry(ctx, cli, "a1") }},
		{"Discard", func(x *store.AuditExport) error { return x.Discard(ctx, cli, "a1") }},
		{"DiscardWaitingBefore", func(x *store.AuditExport) error {
			_, err := x.DiscardWaitingBefore(ctx, cli, t0.Add(time.Minute))
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			drainExport(t, s)
			appendAt(t, s, "w1", t0)
			appendAt(t, s, "a1", t0)
			storetest.Exec(t, s, "UPDATE audit_events SET export_state = 1, export_failed_at = 5, export_failure = '400' WHERE id = 'a1'")
			if n := leaseRows(t, s); n != 0 {
				t.Fatalf("%d lease rows before, want none", n)
			}
			if err := tt.do(s.AuditExport()); err != nil {
				t.Fatal(err)
			}
			if st := stats(t, s); st.Refused != 0 {
				t.Errorf("refused in a row = %d, want 0", st.Refused)
			}
			if n := leaseRows(t, s); n != 0 {
				t.Errorf("%d lease rows, want none created", n)
			}
		})
	}
}

// WaitingBefore counts the rows DiscardWaitingBefore would mark and changes
// nothing.
func TestAuditExportWaitingBefore(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		before time.Time
		want   int64
	}{
		{"the rows waiting from before the time", t0, 3},
		{"a row at the time is not before it", t0.Add(-time.Hour), 1},
		{"none before the time", t0.Add(-2 * time.Hour), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := setAsideFixture(t)
			appendAt(t, s, "old1", t0.Add(-90*time.Minute))
			appendAt(t, s, "old2", t0.Add(-time.Minute))
			appendAt(t, s, "at", t0.Add(-time.Hour))
			count := auditRowCount(t, s)
			got, err := s.AuditExport().WaitingBefore(ctx, tt.before)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("counted %d, want %d", got, tt.want)
			}
			if n := auditRowCount(t, s); n != count {
				t.Errorf("%d audit rows, want %d: counting writes nothing", n, count)
			}
			if st := stats(t, s); st.SetAside != 2 {
				t.Errorf("set aside = %d, want it unchanged", st.SetAside)
			}
		})
	}
}
