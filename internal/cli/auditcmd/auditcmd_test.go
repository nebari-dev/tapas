package auditcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/audit"
	"github.com/nebari-dev/javo/internal/cli/clitest"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

var (
	ctx = context.Background()
	t0  = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
)

// seed appends an event of a known action at at.
func seed(t *testing.T, db *store.Store, id string, at time.Time) {
	t.Helper()
	if err := db.Audit().Append(ctx, store.AuditEvent{ID: id, At: at, Actor: "alice", Via: "session", Action: "app.create", ObjectKind: "app", ObjectID: "a1", Allowed: true}); err != nil {
		t.Fatal(err)
	}
}

// fixture is a database with the older events old1 and old2 and a newer
// one, new, waiting; and a1 and a2 set aside, a2 first (at 3 ms, a1 at 5),
// though a1's event is the older.
func fixture(t *testing.T) *store.Store {
	t.Helper()
	db := storetest.New(t)
	drain(t, db)
	seed(t, db, "old1", t0.Add(-48*time.Hour))
	seed(t, db, "old2", t0.Add(-24*time.Hour))
	seed(t, db, "new", t0)
	seed(t, db, "a1", t0.Add(-time.Hour))
	seed(t, db, "a2", t0.Add(time.Hour))
	storetest.Exec(t, db, "UPDATE audit_events SET export_state = 1, export_failed_at = 5, export_failure = 'earlier' WHERE id = 'a1'")
	storetest.Exec(t, db, "UPDATE audit_events SET export_state = 1, export_failed_at = 3, export_failure = '400' WHERE id = 'a2'")
	return db
}

// drain marks every row there already is (the store's own) sent.
func drain(t *testing.T, db *store.Store) {
	t.Helper()
	for {
		rows, err := db.AuditExport().Pending(ctx, 200)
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
		if err := db.AuditExport().Sent(ctx, ids); err != nil {
			t.Fatal(err)
		}
	}
}

// state is where the event id stands in export: waiting, set aside, or (it
// is neither, and these tests never send what they seed) not for export.
func state(t *testing.T, db *store.Store, id string) int {
	t.Helper()
	rows, err := db.AuditExport().Pending(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ID == id {
			return waiting
		}
	}
	aside, err := db.AuditExport().SetAsideList(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range aside {
		if r.ID == id {
			return setAside
		}
	}
	return notSent
}

const (
	waiting  = 0
	setAside = 1
	notSent  = 3
)

func run(t *testing.T, db *store.Store, in string, args ...string) (string, error) {
	t.Helper()
	root := clitest.Root(New(clitest.Opener(t, db)))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(in))
	root.SetArgs(append([]string{"audit", "set-aside"}, args...))
	err := root.ExecuteContext(ctx)
	return out.String(), err
}

func TestSetAsideList(t *testing.T) {
	db := fixture(t)
	tests := []struct {
		name     string
		args     []string
		contains []string
		order    []string // appear in this order
		want     []string // the ids of the json list, in order
	}{
		{name: "table in the order set aside", args: []string{"list"},
			contains: []string{"ID", "EVENT TIME", "SET ASIDE AT", "FAILURE", "app.create", "earlier", "400"},
			order:    []string{"a2", "a1"}},
		{name: "json", args: []string{"list", "--output", "json"}, want: []string{"a2", "a1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := run(t, db, "", tt.args...)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			for _, c := range tt.contains {
				if !strings.Contains(out, c) {
					t.Errorf("output lacks %q:\n%s", c, out)
				}
			}
			last := -1
			for _, id := range tt.order {
				i := strings.Index(out, "\n"+id)
				if i <= last {
					t.Errorf("%s is out of order:\n%s", id, out)
				}
				last = i
			}
			if tt.want != nil {
				var got []map[string]any
				if err := json.Unmarshal([]byte(out), &got); err != nil {
					t.Fatalf("not json: %v\n%s", err, out)
				}
				if len(got) != len(tt.want) {
					t.Fatalf("%d events, want %d", len(got), len(tt.want))
				}
				for i, id := range tt.want {
					if got[i]["id"] != id || got[i]["at"] == nil || got[i]["set_aside_at"] == nil || got[i]["action"] != "app.create" || got[i]["failure"] == nil {
						t.Errorf("event %d = %v, want %s with its fields", i, got[i], id)
					}
				}
			}
		})
	}
	if _, err := run(t, db, "", "list", "-o", "yaml"); err == nil {
		t.Error("an unknown --output was accepted")
	}
}

// With export off, as on a default install, nothing is set aside: list is
// empty, and no subcommand changes a row or sends anything (the command has
// no sender; the rows it leaves are still waiting).
func TestSetAside(t *testing.T) {
	t.Run("export_off", func(t *testing.T) {
		db := storetest.New(t)
		before := rowCount(t, db)
		tests := []struct {
			name string
			args []string
			want string
		}{
			{"list", []string{"list"}, "No set-aside events."},
			{"list json", []string{"list", "-o", "json"}, "[]"},
			{"retry all", []string{"retry", "--all"}, "No set-aside events."},
			{"discard all", []string{"discard", "--all"}, "No set-aside events."},
			{"discard waiting, none old", []string{"discard", "--waiting-before", "2000-01-01T00:00:00Z", "--yes"}, "0 waiting events"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				out, err := run(t, db, "", tt.args...)
				if err != nil || !strings.Contains(out, tt.want) {
					t.Fatalf("%v\n%s", err, out)
				}
				if n := rowCount(t, db); n != before {
					t.Errorf("%d audit rows, want %d: nothing was written", n, before)
				}
			})
		}
	})
}

func rowCount(t *testing.T, db *store.Store) int {
	t.Helper()
	events, err := db.Audit().List(ctx, 100000)
	if err != nil {
		t.Fatal(err)
	}
	return len(events)
}

func TestSetAsideRetryAndDiscard(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		in      string
		wantErr string
		out     string
		states  map[string]int
		action  string // the audit rows written, one each
		rows    int
	}{
		{name: "retry by id", args: []string{"retry", "a1"}, out: "1 retried", states: map[string]int{"a1": waiting, "a2": setAside}, action: "audit.set_aside.retry", rows: 1},
		{name: "retry all", args: []string{"retry", "--all"}, out: "2 retried", states: map[string]int{"a1": waiting, "a2": waiting}, action: "audit.set_aside.retry", rows: 2},
		{name: "retry names the same id twice", args: []string{"retry", "a1", "a1"}, out: "1 retried", states: map[string]int{"a1": waiting}, action: "audit.set_aside.retry", rows: 1},
		{name: "discard asks and is answered yes", args: []string{"discard", "a1"}, in: "y\n", out: "Mark 1 set-aside events not for export", states: map[string]int{"a1": notSent, "a2": setAside}, action: "audit.set_aside.discard", rows: 1},
		{name: "discard answered no", args: []string{"discard", "a1"}, in: "n\n", out: "Nothing was changed", states: map[string]int{"a1": setAside, "a2": setAside}},
		{name: "discard with no answer", args: []string{"discard", "--all"}, in: "", out: "Nothing was changed", states: map[string]int{"a1": setAside, "a2": setAside}},
		{name: "discard --yes does not ask", args: []string{"discard", "a1", "--yes"}, out: "1 discarded", states: map[string]int{"a1": notSent, "a2": setAside}, action: "audit.set_aside.discard", rows: 1},
		{name: "discard all", args: []string{"discard", "--all", "--yes"}, out: "2 discarded", states: map[string]int{"a1": notSent, "a2": notSent}, action: "audit.set_aside.discard", rows: 2},
		{name: "an unknown id is reported and the others are done", args: []string{"retry", "nope", "a1"}, out: "nope: not set aside", wantErr: "1 of 2 events were not retried", states: map[string]int{"a1": waiting}, action: "audit.set_aside.retry", rows: 1},
		{name: "a waiting event is left as it is", args: []string{"discard", "new", "a2", "--yes"}, out: "new: not set aside", wantErr: "1 of 2", states: map[string]int{"new": waiting, "a2": notSent}, action: "audit.set_aside.discard", rows: 1},
		{name: "no id and no --all", args: []string{"retry"}, wantErr: "give the IDs"},
		{name: "ids and --all", args: []string{"discard", "a1", "--all", "--yes"}, wantErr: "not both"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := fixture(t)
			out, err := run(t, db, tt.in, tt.args...)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("error %v, want one with %q", err, tt.wantErr)
			}
			if !strings.Contains(out, tt.out) {
				t.Errorf("output lacks %q:\n%s", tt.out, out)
			}
			for id, want := range tt.states {
				if got := state(t, db, id); got != want {
					t.Errorf("%s: state %d, want %d", id, got, want)
				}
			}
			if tt.action != "" {
				events := actionEvents(t, db, tt.action)
				if len(events) != tt.rows {
					t.Errorf("%d %s rows, want %d", len(events), tt.action, tt.rows)
				}
				for _, e := range events {
					if e.Actor != "system:cli" || e.Via != "system" {
						t.Errorf("%s row actor %q via %q, want the CLI", tt.action, e.Actor, e.Via)
					}
				}
			}
		})
	}
}

// actionRows counts the audit rows of action, written by the command line.
func actionRows(t *testing.T, db *store.Store, action string) int {
	t.Helper()
	return len(actionEvents(t, db, action))
}

func actionEvents(t *testing.T, db *store.Store, action string) []store.AuditEvent {
	t.Helper()
	events, err := db.Audit().List(ctx, 100000)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.AuditEvent
	for _, e := range events {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

func TestSetAsideDiscardWaitingBefore(t *testing.T) {
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	tests := []struct {
		name    string
		args    []string
		in      string
		wantErr string
		out     string
		states  map[string]int
		rows    int // audit.waiting.discard rows
	}{
		{name: "shows the number, asks, and discards", args: []string{"discard", "--waiting-before", "2026-02-28T13:00:00Z"}, in: "yes\n",
			out:    "2 waiting events are older than 2026-02-28T13:00:00Z.",
			states: map[string]int{"old1": notSent, "old2": notSent, "new": waiting, "a1": setAside, "a2": setAside}, rows: 1},
		{name: "answered no", args: []string{"discard", "--waiting-before", "2026-02-28T13:00:00Z"}, in: "n\n",
			out:    "2 waiting events are older than",
			states: map[string]int{"old1": waiting, "old2": waiting}},
		{name: "--yes", args: []string{"discard", "--waiting-before", "2026-02-28T13:00:00Z", "--yes"},
			out: "2 waiting events discarded.", states: map[string]int{"old1": notSent, "old2": notSent}, rows: 1},
		{name: "a zone other than UTC", args: []string{"discard", "--waiting-before", "2026-02-27T08:00:00-05:00", "--yes"},
			out: "1 waiting events are older than 2026-02-27T13:00:00Z", states: map[string]int{"old1": notSent, "old2": waiting}, rows: 1},
		{name: "none older writes nothing", args: []string{"discard", "--waiting-before", "2020-01-01T00:00:00Z", "--yes"},
			out: "0 waiting events are older", states: map[string]int{"old1": waiting}},
		{name: "a future time", args: []string{"discard", "--waiting-before", future, "--yes"}, wantErr: "in the future", states: map[string]int{"old1": waiting, "new": waiting}},
		{name: "no zone", args: []string{"discard", "--waiting-before", "2026-02-28T12:00:00", "--yes"}, wantErr: "RFC 3339 time with a zone", states: map[string]int{"old1": waiting}},
		{name: "not a time", args: []string{"discard", "--waiting-before", "yesterday", "--yes"}, wantErr: "RFC 3339", states: map[string]int{"old1": waiting}},
		{name: "with an id", args: []string{"discard", "a1", "--waiting-before", "2026-02-28T13:00:00Z", "--yes"}, wantErr: "takes no ID", states: map[string]int{"a1": setAside, "old1": waiting}},
		{name: "with --all", args: []string{"discard", "--all", "--waiting-before", "2026-02-28T13:00:00Z", "--yes"}, wantErr: "takes no ID", states: map[string]int{"a1": setAside, "old1": waiting}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := fixture(t)
			out, err := run(t, db, tt.in, tt.args...)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("error %v, want one with %q", err, tt.wantErr)
			}
			if !strings.Contains(out, tt.out) {
				t.Errorf("output lacks %q:\n%s", tt.out, out)
			}
			for id, want := range tt.states {
				if got := state(t, db, id); got != want {
					t.Errorf("%s: state %d, want %d", id, got, want)
				}
			}
			if n := actionRows(t, db, "audit.waiting.discard"); n != tt.rows {
				t.Errorf("%d audit.waiting.discard rows, want %d", n, tt.rows)
			}
		})
	}
}

// What the command writes waits, and the next Flush sends it; a retried
// event is sent in its place by its own time.
func TestSetAsideRetryThenFlush(t *testing.T) {
	db := fixture(t)
	if out, err := run(t, db, "", "retry", "a1"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	send := &recorder{}
	x := &audit.Exporter{Rows: db.AuditExport(), Send: send, Meter: nopMeter{}, Holder: "h", Batch: 200, MaxRefused: 3, LeaseFor: time.Minute}
	if _, err := x.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{"old1", "old2", "a1", "new"}
	got := send.ids()
	for _, id := range want {
		if !contains(got, id) {
			t.Errorf("Flush did not send %s; sent %v", id, got)
		}
	}
	if contains(got, "a2") {
		t.Errorf("Flush sent a2, which stays set aside: %v", got)
	}
	if i, j := idx(got, "old2"), idx(got, "a1"); i > j {
		t.Errorf("a1 (an hour before new, a day after old2) was sent before old2: %v", got)
	}
	if actionRows(t, db, "audit.set_aside.retry") != 1 {
		t.Error("the retry's own audit row is missing")
	}
	if !contains(got, firstAuditRow(t, db, "audit.set_aside.retry")) {
		t.Errorf("the retry's audit row was not exported: %v", got)
	}
}

func firstAuditRow(t *testing.T, db *store.Store, action string) string {
	t.Helper()
	events := actionEvents(t, db, action)
	if len(events) == 0 {
		t.Fatalf("no %s row", action)
	}
	return events[0].ID
}

func contains(s []string, v string) bool { return idx(s, v) >= 0 }

func idx(s []string, v string) int {
	for i, x := range s {
		if x == v {
			return i
		}
	}
	return -1
}

type recorder struct {
	mu  sync.Mutex
	got []string
}

func (r *recorder) Send(_ context.Context, events []audit.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range events {
		r.got = append(r.got, e.ID)
	}
	return nil
}

func (r *recorder) ids() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got...)
}

type nopMeter struct{}

func (nopMeter) Waiting(context.Context, audit.Stats, time.Time) {}
func (nopMeter) Failed(context.Context)                          {}
