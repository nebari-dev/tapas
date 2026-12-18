package audit_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/audit"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// The store's export is the queue the exporter reads.
var _ audit.Queue = (*store.AuditExport)(nil)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// The export states of an audit row, as the migration's comment gives them.
const (
	stateWaiting  = 0
	stateSetAside = 1
	stateSent     = 2
)

// fakeSender answers each send as answer says, and keeps every send's IDs
// and, in order, the IDs of every event it accepted.
type fakeSender struct {
	mu     sync.Mutex
	answer func(ids []string) error
	calls  [][]string
	got    []string
}

func (f *fakeSender) Send(_ context.Context, events []audit.Event) error {
	ids := make([]string, len(events))
	for i, e := range events {
		ids[i] = e.ID
	}
	f.mu.Lock()
	answer := f.answer
	f.calls = append(f.calls, ids)
	f.mu.Unlock()
	err := answer(ids)
	if err == nil {
		f.mu.Lock()
		f.got = append(f.got, ids...)
		f.mu.Unlock()
	}
	return err
}

func (f *fakeSender) set(answer func([]string) error) {
	f.mu.Lock()
	f.answer = answer
	f.mu.Unlock()
}

func (f *fakeSender) state() (calls [][]string, got []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls), slices.Clone(f.got)
}

// The answers of the pipeline.
func accept([]string) error { return nil }

// marker stands for what a pipeline's answer may quote, such as a field
// value of an event; it must never reach a log line.
const marker = "MARKER-answer-body-7f3a"

// The sender wraps a *SendError, as the Sender's doc asks, with text of
// its own that the exporter must not log.
func refuseConnection([]string) error {
	return fmt.Errorf("dial tcp 127.0.0.1:4318: connect: connection refused %s: %w", marker, &audit.SendError{})
}

func status(code int) func([]string) error {
	return func([]string) error {
		if code == 400 {
			return fmt.Errorf("status 400 %s: %w", marker, audit.ErrRefused)
		}
		return fmt.Errorf("body %s: %w", marker, &audit.SendError{Status: code})
	}
}

// notSendError is a failure that breaks the Sender's doc: no SendError.
func notSendError([]string) error { return errors.New("broken sender " + marker) }

// refuseIDs answers 400 to a send that holds any of ids, and accepts the rest.
func refuseIDs(ids ...string) func([]string) error {
	return func(sent []string) error {
		for _, id := range sent {
			if slices.Contains(ids, id) {
				return status(400)(sent)
			}
		}
		return nil
	}
}

type fakeMeter struct {
	mu      sync.Mutex
	failed  int
	waiting []audit.Stats
}

func (m *fakeMeter) Waiting(_ context.Context, s audit.Stats, _ time.Time) {
	m.mu.Lock()
	m.waiting = append(m.waiting, s)
	m.mu.Unlock()
}

func (m *fakeMeter) Failed(context.Context) {
	m.mu.Lock()
	m.failed++
	m.mu.Unlock()
}

func (m *fakeMeter) failures() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.failed
}

func (m *fakeMeter) last() audit.Stats {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.waiting) == 0 {
		return audit.Stats{Rows: -1}
	}
	return m.waiting[len(m.waiting)-1]
}

func exporter(q audit.Queue, send audit.Sender, meter audit.Meter, holder string) *audit.Exporter {
	return &audit.Exporter{Rows: q, Send: send, Meter: meter, Holder: holder, Batch: 200, MaxRefused: 3, LeaseFor: 60 * time.Second}
}

// newStore is a fresh store with nothing waiting, so a test sees only its own rows.
func newStore(t *testing.T) *store.Store {
	t.Helper()
	s := storetest.New(t)
	x := s.AuditExport()
	for {
		rows, err := x.Pending(context.Background(), 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 0 {
			return s
		}
		ids := make([]string, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		if err := x.Sent(context.Background(), ids); err != nil {
			t.Fatal(err)
		}
	}
}

// write appends a row of a known action for each ID, a second apart and in
// the order given, so that is the order they wait in.
func write(t *testing.T, s *store.Store, via string, ids ...string) {
	t.Helper()
	for _, id := range ids {
		writeAt(t, s, via, id)
	}
}

var written sync.Map // *store.Store -> int: rows written so far, for their times

func writeAt(t *testing.T, s *store.Store, via, id string) {
	t.Helper()
	n, _ := written.LoadOrStore(s, 0)
	written.Store(s, n.(int)+1)
	at := t0.Add(time.Duration(n.(int)) * time.Second)
	if err := s.Audit().Append(context.Background(), store.AuditEvent{ID: id, At: at, Actor: "alice", Via: via, Action: "app.create", ObjectKind: "app", ObjectID: "a1", Allowed: true}); err != nil {
		t.Fatalf("write %s: %v", id, err)
	}
}

func ids(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%02d", prefix, i+1)
	}
	return out
}

type exportState struct {
	state   int
	failure string
}

func stateOf(t *testing.T, s *store.Store, id string) exportState {
	t.Helper()
	db, err := store.OpenDB(storetest.ConfigOf(t, s))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var r exportState
	if err := db.QueryRowContext(context.Background(), "SELECT export_state, export_failure FROM audit_events WHERE id = $1", id).Scan(&r.state, &r.failure); err != nil {
		t.Fatalf("read export state of %s: %v", id, err)
	}
	return r
}

func wantStates(t *testing.T, s *store.Store, want exportState, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if got := stateOf(t, s, id); got != want {
			t.Errorf("%s: export state %+v, want %+v", id, got, want)
		}
	}
}

func statsOf(t *testing.T, s *store.Store) audit.Stats {
	t.Helper()
	st, err := s.AuditExport().Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func flush(t *testing.T, x *audit.Exporter) int {
	t.Helper()
	n, err := x.Flush(context.Background())
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}
	return n
}

// logLine is one line the exporter logged.
type logLine map[string]any

// captureLog sends the default logger's lines to a buffer for the rest of
// the test. The test must not be parallel.
func captureLog(t *testing.T) func() []logLine {
	t.Helper()
	var buf bytes.Buffer
	var mu sync.Mutex
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&lockedWriter{w: &buf, mu: &mu}, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	return func() []logLine {
		mu.Lock()
		defer mu.Unlock()
		var out []logLine
		for _, raw := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
			if len(raw) == 0 {
				continue
			}
			var l logLine
			if err := json.Unmarshal(raw, &l); err != nil {
				t.Fatalf("log line %q: %v", raw, err)
			}
			out = append(out, l)
		}
		return out
	}
}

type lockedWriter struct {
	w  *bytes.Buffer
	mu *sync.Mutex
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// loggedKeys are the only keys an export log line may have: a row's ID, a
// status or a rule's name, and how many events. Never an event's field
// value, nor the text of a sender's error.
var loggedKeys = []string{"time", "level", "msg", "id", "status", "rule", "events", "newest_id"}

// lines answers the lines with msg, and fails on any line with a key
// outside loggedKeys.
func lines(t *testing.T, all []logLine, msg string) []logLine {
	t.Helper()
	var out []logLine
	for _, l := range all {
		for k := range l {
			if !slices.Contains(loggedKeys, k) {
				t.Errorf("log line %v has key %q", l, k)
			}
		}
		if raw, _ := json.Marshal(l); bytes.Contains(raw, []byte(marker)) {
			t.Errorf("log line %s holds the sender's error text", raw)
		}
		if l["msg"] == msg {
			out = append(out, l)
		}
	}
	return out
}

// A failure that is not a 400 sets nothing aside: every row keeps waiting,
// the failure is counted and logged once, and once the pipeline accepts,
// every row is sent in order, once (F2).
func TestExporterFailureLeavesRowsWaiting(t *testing.T) {
	tests := []struct {
		name       string
		answer     func([]string) error
		wantStatus float64
	}{
		{"no connection", refuseConnection, 0},
		{"500", status(500), 500},
		{"429", status(429), 429},
		{"404", status(404), 404},
		{"an error that is not a SendError", notSendError, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logged := captureLog(t)
			s := newStore(t)
			rows := ids("e", 3)
			write(t, s, "session", rows...)
			send, meter := &fakeSender{answer: tt.answer}, &fakeMeter{}
			x := exporter(s.AuditExport(), send, meter, "gw-1")

			if n := flush(t, x); n != 0 {
				t.Errorf("Flush sent %d, want 0", n)
			}
			wantStates(t, s, exportState{state: stateWaiting}, rows...)
			if st := statsOf(t, s); st.SetAside != 0 || st.Refused != 0 || st.Rows != 3 {
				t.Errorf("Stats = %+v, want 3 waiting, none set aside, none refused", st)
			}
			if got := meter.failures(); got != 1 {
				t.Errorf("Failed counted %d times, want 1", got)
			}
			if got := meter.last(); got.Rows != 3 {
				t.Errorf("Waiting reported %+v, want 3 rows", got)
			}
			if got := lines(t, logged(), "audit.export_failed"); len(got) != 1 || got[0]["events"] != float64(3) || got[0]["status"] != tt.wantStatus {
				t.Errorf("audit.export_failed lines = %v, want one for 3 events with status %v", got, tt.wantStatus)
			}

			send.set(accept)
			if n := flush(t, x); n != 3 {
				t.Errorf("Flush sent %d, want 3", n)
			}
			if _, got := send.state(); !slices.Equal(got, rows) {
				t.Errorf("received %v, want %v", got, rows)
			}
			wantStates(t, s, exportState{state: stateSent}, rows...)
		})
	}
}

// A send cut short by the tick's context, as at shutdown, is no failure:
// it is not counted and no audit.export_failed is logged, and the rows
// keep waiting.
func TestExporterSendCutShortByCancelIsNoFailure(t *testing.T) {
	tests := []struct {
		name   string
		answer error
	}{
		{"no answer", &audit.SendError{}},
		{"an answer", &audit.SendError{Status: 503}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logged := captureLog(t)
			s := newStore(t)
			rows := ids("e", 3)
			write(t, s, "session", rows...)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			send := &fakeSender{answer: func([]string) error {
				cancel()
				return fmt.Errorf("cut short %s: %w", marker, tt.answer)
			}}
			meter := &fakeMeter{}
			x := exporter(s.AuditExport(), send, meter, "gw-1")

			_, _ = x.Flush(ctx) // the store's calls after the cancel may fail
			if got := meter.failures(); got != 0 {
				t.Errorf("Failed counted %d times, want 0", got)
			}
			if got := lines(t, logged(), "audit.export_failed"); len(got) != 0 {
				t.Errorf("audit.export_failed lines = %v, want none", got)
			}
			wantStates(t, s, exportState{state: stateWaiting}, rows...)
		})
	}
}

// A 400 for one event sets it aside with the status, and the ones behind it
// are sent (F2, Q49).
func TestExporterSetsAsideARefusedEvent(t *testing.T) {
	logged := captureLog(t)
	s := newStore(t)
	rows := ids("e", 5)
	write(t, s, "session", rows...)
	send, meter := &fakeSender{answer: refuseIDs("e03")}, &fakeMeter{}
	x := exporter(s.AuditExport(), send, meter, "gw-1")

	if n := flush(t, x); n != 4 {
		t.Errorf("Flush sent %d, want 4", n)
	}
	want := []string{"e01", "e02", "e04", "e05"}
	if _, got := send.state(); !slices.Equal(got, want) {
		t.Errorf("received %v, want %v", got, want)
	}
	wantStates(t, s, exportState{state: stateSent}, want...)
	wantStates(t, s, exportState{state: stateSetAside, failure: "400"}, "e03")
	if st := statsOf(t, s); st.SetAside != 1 || st.Rows != 0 {
		t.Errorf("Stats = %+v, want 1 set aside and none waiting", st)
	}
	if got := meter.last(); got.SetAside != 1 {
		t.Errorf("Waiting reported %+v, want 1 set aside", got)
	}
	if got := meter.failures(); got != 0 {
		t.Errorf("Failed counted %d times, want 0", got)
	}
	got := lines(t, logged(), "audit.export_set_aside")
	if len(got) != 1 || got[0]["id"] != "e03" || got[0]["status"] != float64(400) {
		t.Errorf("audit.export_set_aside lines = %v, want one for e03 with status 400", got)
	}
}

// haltAll writes rows and flushes once while the pipeline refuses every
// event: the first three are set aside and export stops (F2, Q67).
func haltAll(t *testing.T, logged func() []logLine) (*store.Store, *fakeSender, *fakeMeter, *audit.Exporter) {
	t.Helper()
	s := newStore(t)
	write(t, s, "session", ids("e", 6)...)
	send, meter := &fakeSender{answer: status(400)}, &fakeMeter{}
	x := exporter(s.AuditExport(), send, meter, "gw-1")
	if n := flush(t, x); n != 0 {
		t.Errorf("Flush sent %d, want 0", n)
	}
	wantStates(t, s, exportState{state: stateSetAside, failure: "400"}, "e01", "e02", "e03")
	wantStates(t, s, exportState{state: stateWaiting}, "e04", "e05", "e06")
	if st := statsOf(t, s); st.SetAside != 3 || st.Refused != 3 || st.Rows != 3 {
		t.Errorf("Stats = %+v, want 3 set aside, 3 refused, 3 waiting", st)
	}
	if got := meter.failures(); got != 1 {
		t.Errorf("Failed counted %d times, want 1", got)
	}
	if got := lines(t, logged(), "audit.export_halted"); len(got) != 1 || got[0]["id"] != "e04" || got[0]["status"] != float64(400) {
		t.Errorf("audit.export_halted lines = %v, want one for e04", got)
	}
	if got := lines(t, logged(), "audit.export_set_aside"); len(got) != 3 {
		t.Errorf("audit.export_set_aside lines = %v, want 3", got)
	}
	return s, send, meter, x
}

// A 400 for every event sets 3 aside, then halts with the rest waiting;
// once the pipeline accepts again, the probe of the oldest row is accepted,
// the newest is never sent ahead, and every row is stored in order (Q73).
func TestExporterHaltsAndGoesOnOnceAccepted(t *testing.T) {
	logged := captureLog(t)
	s, send, _, x := haltAll(t, logged)
	before, _ := send.state()

	send.set(accept)
	if n := flush(t, x); n != 3 {
		t.Errorf("Flush sent %d, want 3", n)
	}
	calls, got := send.state()
	after := calls[len(before):]
	wantCalls := [][]string{{"e04"}, {"e05", "e06"}}
	if !slices.EqualFunc(after, wantCalls, slices.Equal[[]string]) {
		t.Errorf("sends after the halt = %v, want %v (the oldest alone first)", after, wantCalls)
	}
	if want := []string{"e04", "e05", "e06"}; !slices.Equal(got, want) {
		t.Errorf("received %v, want %v", got, want)
	}
	if st := statsOf(t, s); st.Refused != 0 || st.Rows != 0 || st.SetAside != 3 {
		t.Errorf("Stats = %+v, want none waiting, none refused, 3 set aside", st)
	}
}

// With everything refused, both probes are refused and nothing more is set
// aside: export stays stopped (2F2, Q73).
func TestExporterStaysStoppedWhenBothProbesAreRefused(t *testing.T) {
	logged := captureLog(t)
	s, send, meter, x := haltAll(t, logged)
	before, _ := send.state()

	for range 2 {
		if n := flush(t, x); n != 0 {
			t.Errorf("Flush sent %d, want 0", n)
		}
	}
	calls, _ := send.state()
	after := calls[len(before):]
	wantCalls := [][]string{{"e04"}, {"e06"}, {"e04"}, {"e06"}}
	if !slices.EqualFunc(after, wantCalls, slices.Equal[[]string]) {
		t.Errorf("sends while stopped = %v, want %v (oldest, then newest, each tick)", after, wantCalls)
	}
	wantStates(t, s, exportState{state: stateWaiting}, "e04", "e05", "e06")
	if st := statsOf(t, s); st.SetAside != 3 || st.Refused != 3 {
		t.Errorf("Stats = %+v, want 3 set aside and 3 refused", st)
	}
	if got := meter.failures(); got != 3 {
		t.Errorf("Failed counted %d times, want 3 (the halt and two stopped ticks)", got)
	}
	if got := lines(t, logged(), "audit.export_halted"); len(got) != 3 {
		t.Errorf("audit.export_halted lines = %v, want 3", got)
	}
}

// With old rows refused and new ones accepted, the stop is followed by a
// probe of the oldest row, which is refused, then of the newest, which is
// accepted; export goes on, and every refused row ends set aside with none
// blocking the rest (2F2).
func TestExporterProbesTheNewestWhenTheOldestIsRefused(t *testing.T) {
	logged := captureLog(t)
	s := newStore(t)
	old := ids("o", 5)
	write(t, s, "session", old...)
	write(t, s, "session", "n01", "n02")
	send, meter := &fakeSender{answer: refuseIDs(old...)}, &fakeMeter{}
	x := exporter(s.AuditExport(), send, meter, "gw-1")

	if n := flush(t, x); n != 0 {
		t.Errorf("first Flush sent %d, want 0", n)
	}
	if st := statsOf(t, s); st.Refused != 3 {
		t.Fatalf("after the first Flush Stats = %+v, want 3 refused", st)
	}
	before, _ := send.state()
	if n := flush(t, x); n != 2 {
		t.Errorf("second Flush sent %d, want 2", n)
	}
	calls, got := send.state()
	after := calls[len(before):]
	if len(after) < 2 || !slices.Equal(after[0], []string{"o04"}) || !slices.Equal(after[1], []string{"n02"}) {
		t.Errorf("sends after the stop = %v, want the oldest o04 alone, then the newest n02 alone", after)
	}
	if want := []string{"n02", "n01"}; !slices.Equal(got, want) {
		t.Errorf("received %v, want %v", got, want)
	}
	wantStates(t, s, exportState{state: stateSetAside, failure: "400"}, old...)
	wantStates(t, s, exportState{state: stateSent}, "n01", "n02")
	if st := statsOf(t, s); st.Rows != 0 || st.SetAside != 5 {
		t.Errorf("Stats = %+v, want none waiting and 5 set aside", st)
	}
	lines(t, logged(), "") // checks every line's keys and that none holds the sender's text
}

// The rows of a send the pipeline accepted are marked sent even when the
// tick's context is cancelled meanwhile, so a shutdown does not send them
// again.
func TestExporterMarksAcceptedRowsSentAfterCancel(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	rows := ids("e", 3)
	write(t, s, "session", rows...)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	send := &fakeSender{answer: func([]string) error { cancel(); return nil }}
	x := exporter(s.AuditExport(), send, &fakeMeter{}, "gw-1")

	n, err := x.Flush(ctx)
	if n != 3 {
		t.Errorf("Flush sent %d (err %v), want 3", n, err)
	}
	wantStates(t, s, exportState{state: stateSent}, rows...)
}

// While stopped, invalid rows ahead of the oldest valid one are set aside
// at most a batch a tick, and the probe follows once they are gone.
func TestExporterProbeSetsAsideAtMostABatch(t *testing.T) {
	logged := captureLog(t)
	s, send, _, x := haltAll(t, logged)
	for i, id := range ids("b", 3) { // older than every row so far
		at := t0.Add(-time.Hour + time.Duration(i)*time.Second)
		if err := s.Audit().Append(context.Background(), store.AuditEvent{ID: id, At: at, Actor: "alice", Via: "bogus", Action: "app.create", ObjectKind: "app", ObjectID: "a1", Allowed: true}); err != nil {
			t.Fatal(err)
		}
	}
	x.Batch = 2
	before, _ := send.state()

	flush(t, x)
	if st := statsOf(t, s); st.SetAside != 5 {
		t.Errorf("after one tick Stats = %+v, want 5 set aside (3 refused, 2 invalid)", st)
	}
	if calls, _ := send.state(); len(calls) != len(before) {
		t.Errorf("sends in that tick = %v, want none", calls[len(before):])
	}
	wantStates(t, s, exportState{state: stateWaiting}, "b03")

	flush(t, x)
	wantStates(t, s, exportState{state: stateSetAside, failure: "via.kind.value"}, ids("b", 3)...)
	calls, _ := send.state()
	if after := calls[len(before):]; len(after) == 0 || !slices.Equal(after[0], []string{"e04"}) {
		t.Errorf("sends in the next tick = %v, want the probe of e04 first", after)
	}
}

// An event that fails Validate is set aside with the rule's name and never
// reaches the sender, and four such events in a row do not halt the loop
// (F3, Q63).
func TestExporterSetsAsideInvalidEventsWithoutHalting(t *testing.T) {
	logged := captureLog(t)
	s := newStore(t)
	bad := ids("b", 4)
	write(t, s, "bogus", bad...)
	send, meter := &fakeSender{answer: accept}, &fakeMeter{}
	x := exporter(s.AuditExport(), send, meter, "gw-1")

	if n := flush(t, x); n != 0 {
		t.Errorf("first Flush sent %d, want 0", n)
	}
	wantStates(t, s, exportState{state: stateSetAside, failure: "via.kind.value"}, bad...)
	if st := statsOf(t, s); st.Refused != 0 || st.SetAside != 4 || st.Rows != 0 {
		t.Errorf("after the first Flush Stats = %+v, want none refused, 4 set aside, none waiting", st)
	}

	write(t, s, "session", "v01", "v02")
	if n := flush(t, x); n != 2 {
		t.Errorf("second Flush sent %d, want 2", n)
	}
	calls, _ := send.state()
	if want := [][]string{{"v01", "v02"}}; !slices.EqualFunc(calls, want, slices.Equal[[]string]) {
		t.Errorf("sends = %v, want %v: one batch, no invalid event and no probe", calls, want)
	}
	if got := meter.failures(); got != 0 {
		t.Errorf("Failed counted %d times, want 0", got)
	}
	all := logged()
	if got := lines(t, all, "audit.export_halted"); len(got) != 0 {
		t.Errorf("audit.export_halted lines = %v, want none", got)
	}
	if got := lines(t, all, "audit.export_set_aside"); len(got) != 4 || got[0]["rule"] != "via.kind.value" || got[0]["id"] != "b01" {
		t.Errorf("audit.export_set_aside lines = %v, want 4 naming the row and the rule", got)
	}
}

// A replica whose lease ran out and was taken by another between reading
// the rows and sending them sends nothing: the lease is renewed before
// every send (2F8).
func TestExporterSendsNothingAfterLosingTheLease(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	rows := ids("e", 2)
	write(t, s, "session", rows...)
	q := &takenAfterPending{AuditExport: s.AuditExport(), t: t}
	send := &fakeSender{answer: accept}
	x := exporter(q, send, &fakeMeter{}, "gw-1")
	x.LeaseFor = time.Millisecond

	if n := flush(t, x); n != 0 {
		t.Errorf("Flush sent %d, want 0", n)
	}
	if calls, _ := send.state(); len(calls) != 0 {
		t.Errorf("sent %v after losing the lease, want nothing", calls)
	}
	wantStates(t, s, exportState{state: stateWaiting}, rows...)
}

// takenAfterPending lets the lease run out after Pending and gives it to
// another holder.
type takenAfterPending struct {
	*store.AuditExport
	t *testing.T
}

func (q *takenAfterPending) Pending(ctx context.Context, limit int) ([]audit.Row, error) {
	rows, err := q.AuditExport.Pending(ctx, limit)
	time.Sleep(20 * time.Millisecond)
	taken, lerr := q.AuditExport.Lease(ctx, "gw-2", time.Minute)
	if lerr != nil || !taken {
		q.t.Errorf("the other holder's Lease = %v, %v; want it taken", taken, lerr)
	}
	return rows, err
}

// A send slower than a tick still holds the lease, and a second holder
// sends nothing meanwhile (2F8).
func TestExporterSecondHolderSendsNothingWhileASendRuns(t *testing.T) {
	s := newStore(t)
	rows := ids("e", 3)
	write(t, s, "session", rows...)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	slow := &fakeSender{answer: func([]string) error {
		once.Do(func() { close(entered) })
		<-release
		return nil
	}}
	other, otherMeter := &fakeSender{answer: accept}, &fakeMeter{}
	a := exporter(s.AuditExport(), slow, &fakeMeter{}, "gw-1")
	b := exporter(s.AuditExport(), other, otherMeter, "gw-2")

	done := make(chan int)
	go func() {
		n, err := a.Flush(context.Background())
		if err != nil {
			t.Errorf("first holder's Flush: %v", err)
		}
		done <- n
	}()
	<-entered
	time.Sleep(20 * time.Millisecond) // longer than the ticks of the test's Run
	if n := flush(t, b); n != 0 {
		t.Errorf("second holder's Flush sent %d, want 0", n)
	}
	if calls, _ := other.state(); len(calls) != 0 {
		t.Errorf("second holder sent %v, want nothing", calls)
	}
	if got := otherMeter.last(); got.Rows != 3 {
		t.Errorf("second holder reported %+v, want 3 waiting", got)
	}
	close(release)
	if n := <-done; n != 3 {
		t.Errorf("first holder's Flush sent %d, want 3", n)
	}
	wantStates(t, s, exportState{state: stateSent}, rows...)
}

// failingQueue is the store's export with one method failing.
type failingQueue struct {
	*store.AuditExport
	fail string
}

var errStore = errors.New("database is locked")

func (q failingQueue) Lease(ctx context.Context, holder string, leaseFor time.Duration) (bool, error) {
	if q.fail == "Lease" {
		return false, errStore
	}
	return q.AuditExport.Lease(ctx, holder, leaseFor)
}

func (q failingQueue) Pending(ctx context.Context, limit int) ([]audit.Row, error) {
	if q.fail == "Pending" {
		return nil, errStore
	}
	return q.AuditExport.Pending(ctx, limit)
}

func (q failingQueue) Stats(ctx context.Context) (audit.Stats, error) {
	if q.fail == "Stats" {
		return audit.Stats{}, errStore
	}
	return q.AuditExport.Stats(ctx)
}

func (q failingQueue) Sent(ctx context.Context, ids []string) error {
	if q.fail == "Sent" {
		return errStore
	}
	return q.AuditExport.Sent(ctx, ids)
}

// An error of the store ends the tick with that error, wrapped; the rows
// stay waiting for the next tick.
func TestExporterReturnsStoreErrors(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"Lease", "Stats", "Pending", "Sent"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			rows := ids("e", 2)
			write(t, s, "session", rows...)
			x := exporter(failingQueue{s.AuditExport(), method}, &fakeSender{answer: accept}, &fakeMeter{}, "gw-1")
			if _, err := x.Flush(context.Background()); !errors.Is(err, errStore) {
				t.Errorf("Flush error = %v, want one wrapping %v", err, errStore)
			}
			wantStates(t, s, exportState{state: stateWaiting}, rows...)
		})
	}
}

// Journey 7: 50 writes while the pipeline refuses the connection and then
// answers 500 all succeed, and afterwards the receiver holds exactly their
// IDs, in order, once each. Run stops with its context.
func TestExporterJourney7OutageLosesNothing(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	send, meter := &fakeSender{answer: refuseConnection}, &fakeMeter{}
	x := exporter(s.AuditExport(), send, meter, "gw-1")
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		x.Run(ctx, 5*time.Millisecond)
		close(stopped)
	}()
	defer func() {
		cancel()
		<-stopped
	}()

	// waitFor waits until the sender has been called more than n times,
	// so each answer is seen by a tick.
	waitFor := func(n int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			if calls, _ := send.state(); len(calls) > n {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the exporter did not send within 10s")
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	want := ids("j", 50)
	for i, id := range want {
		if i == 25 {
			calls, _ := send.state()
			waitFor(len(calls))
			send.set(status(500))
			calls, _ = send.state()
			waitFor(len(calls))
		}
		writeAt(t, s, "session", id) // fails the test on any write error
		time.Sleep(time.Millisecond)
	}
	if _, got := send.state(); len(got) != 0 {
		t.Fatalf("received %v during the outage", got)
	}
	send.set(accept)
	deadline := time.Now().Add(10 * time.Second)
	// Until the rows are marked sent, not only received: a Flush ended by
	// the context between the two sends them again at the next start.
	for {
		if _, got := send.state(); len(got) >= len(want) && statsOf(t, s).Rows == 0 {
			break
		}
		if time.Now().After(deadline) {
			_, got := send.state()
			t.Fatalf("after 10s the receiver holds %d of %d", len(got), len(want))
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-stopped
	if _, got := send.state(); !slices.Equal(got, want) {
		t.Errorf("receiver holds %v, want exactly %v", got, want)
	}
	if st := statsOf(t, s); st.Rows != 0 || st.SetAside != 0 {
		t.Errorf("Stats = %+v, want none waiting and none set aside", st)
	}
	if got := meter.failures(); got < 2 {
		t.Errorf("Failed counted %d times, want at least 2", got)
	}
	t.Logf("journey 7: %d writes during the outage, receiver holds %d IDs (%s..%s), %d failed sends counted", len(want), len(want), want[0], want[len(want)-1], meter.failures())
}
