package personmodels_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/personmodels"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
	"github.com/nebari-dev/javo/internal/telemetry"
)

const service = "llm"

var now = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// tokenOf is the fake bearer the fake broker issues for a person.
func tokenOf(person string) string { return "bearer-secret-of-" + person }

// fakeLister is a key manager. With a gate it holds every call until the
// gate is closed.
type fakeLister struct {
	mu     sync.Mutex
	calls  map[string]int // by bearer
	answer []string
	err    error
	gate   chan struct{}
}

func (f *fakeLister) Models(ctx context.Context, bearer string) ([]string, error) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[bearer]++
	f.mu.Unlock()
	if f.gate != nil {
		<-f.gate
	}
	return slices.Clone(f.answer), f.err
}

func (f *fakeLister) callsFor(person string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[tokenOf(person)]
}

func (f *fakeLister) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		n += c
	}
	return n
}

type fakeTokens struct {
	mu  sync.Mutex
	got []agenttoken.Request
	err error
}

func (f *fakeTokens) Token(_ context.Context, r agenttoken.Request) (agenttoken.Issued, error) {
	f.mu.Lock()
	f.got = append(f.got, r)
	f.mu.Unlock()
	if f.err != nil {
		return agenttoken.Issued{}, f.err
	}
	return agenttoken.Issued{Token: tokenOf(r.Person), Expires: now.Add(time.Minute)}, nil
}

func (f *fakeTokens) Status(context.Context, string) (agenttoken.Status, error) {
	return agenttoken.Status{Active: true}, nil
}

// requests are the people's token requests for the key manager's service.
// Only authn builds an agenttoken.Request (Q45, TestOnlyAuthnBuildsARequest),
// so each comes from authn.ApprovalRequest in the person's browser session on
// the gateway's test fixture. personmodels reads only Person from it and
// hands the rest to Tokens.
var requests = struct {
	sync.Mutex
	byPerson map[string]agenttoken.Request
}{byPerson: map[string]agenttoken.Request{}}

func request(t *testing.T, person string) agenttoken.Request {
	t.Helper()
	requests.Lock()
	defer requests.Unlock()
	if r, ok := requests.byPerson[person]; ok {
		return r
	}
	f := apitest.New(t, apitest.Options{})
	var got agenttoken.Request
	var gotErr error
	huma.Register(f.Srv.API, huma.Operation{OperationID: "testModelListRequest", Method: http.MethodGet, Path: "/api/test/model-list-request"},
		func(ctx context.Context, _ *struct{}) (*struct{}, error) {
			got, gotErr = authn.ApprovalRequest(ctx, service)
			return nil, nil
		})
	if w := f.Do(http.MethodGet, "/api/test/model-list-request", "", f.Session(person)); w.Code >= 300 || gotErr != nil {
		t.Fatalf("building %s's request: status %d, %v", person, w.Code, gotErr)
	}
	if got.Person != person || got.Service != service {
		t.Fatalf("authn built %+v, want %s's request for %s", got, person, service)
	}
	requests.byPerson[person] = got
	return got
}

func newSource(t *testing.T, l *fakeLister, tk *fakeTokens) (*personmodels.Source, *store.PersonModels) {
	t.Helper()
	rows := storetest.New(t).PersonModels()
	return &personmodels.Source{
		Rows: rows, Pack: l, Tokens: tk, Service: service,
		Now: func() time.Time { return now },
	}, rows
}

func put(t *testing.T, rows *store.PersonModels, person string, at time.Time, models ...string) {
	t.Helper()
	if err := rows.Put(context.Background(), store.PersonModelList{Person: person, Models: models, FetchedAt: at}); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, rows *store.PersonModels, person string) store.PersonModelList {
	t.Helper()
	got, err := rows.Get(context.Background(), person)
	if err != nil {
		t.Fatalf("Get(%s) = %v", person, err)
	}
	return got
}

// lockedBuffer is a log sink safe to write from a background refresh.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (l *lockedBuffer) lines(msg string) []string {
	var out []string
	for _, line := range strings.Split(l.String(), "\n") {
		if strings.Contains(line, "msg="+msg+" ") || strings.HasSuffix(line, "msg="+msg) {
			out = append(out, line)
		}
	}
	return out
}

func captureLogs(t *testing.T) *lockedBuffer {
	t.Helper()
	var buf lockedBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// installMeter makes the global meter provider an in-memory one for the test.
func installMeter(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	old := otel.GetMeterProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(old) })
	return reader
}

func failures(t *testing.T, reader *sdkmetric.ManualReader) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	var n int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "tapas.ai.model_list.refresh_failures" {
				for _, p := range m.Data.(metricdata.Sum[int64]).DataPoints {
					n += p.Value
				}
			}
		}
	}
	return n
}

func TestForAnswersTheStoredListAndNeverCallsTheKeyManager(t *testing.T) {
	tests := []struct {
		name        string
		stored      *time.Time // nil: no row
		wantFound   bool
		wantModels  []string
		wantRefresh bool
	}{
		{"no row: not found, one background refresh", nil, false, nil, true},
		{"a fresh row: the stored list, no refresh", ptr(now.Add(-time.Minute)), true, []string{"a", "b"}, false},
		{"a row just under the refresh age: no refresh", ptr(now.Add(-personmodels.RefreshAge + time.Second)), true, []string{"a", "b"}, false},
		{"a row at the refresh age: the stored list, one background refresh", ptr(now.Add(-personmodels.RefreshAge)), true, []string{"a", "b"}, true},
		{"an old row: the stored list, one background refresh", ptr(now.Add(-3 * personmodels.RefreshAge)), true, []string{"a", "b"}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// The key manager holds every call, so For answering at all
			// shows it did not wait on one.
			l := &fakeLister{answer: []string{"c"}, gate: make(chan struct{})}
			src, rows := newSource(t, l, &fakeTokens{})
			if tc.stored != nil {
				put(t, rows, "alice", *tc.stored, "a", "b")
			}

			got, found, err := src.For(context.Background(), request(t, "alice"))
			if err != nil {
				t.Fatalf("For() error = %v", err)
			}
			if found != tc.wantFound || !slices.Equal(got, tc.wantModels) {
				t.Errorf("For() = %v, %v; want %v, %v", got, found, tc.wantModels, tc.wantFound)
			}
			close(l.gate)
			src.Wait()

			wantCalls := 0
			if tc.wantRefresh {
				wantCalls = 1
			}
			if n := l.callsFor("alice"); n != wantCalls {
				t.Errorf("key manager called %d times with alice's token, want %d", n, wantCalls)
			}
			if tc.wantRefresh {
				row := get(t, rows, "alice")
				if !slices.Equal(row.Models, []string{"c"}) || !row.FetchedAt.Equal(now) {
					t.Errorf("after the refresh the row is %v at %v, want [c] at %v", row.Models, row.FetchedAt, now)
				}
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

func TestForStartsOneRefreshPerPersonNotOnePerCall(t *testing.T) {
	l := &fakeLister{answer: []string{"m"}, gate: make(chan struct{})}
	src, rows := newSource(t, l, &fakeTokens{})
	put(t, rows, "bob", now.Add(-2*personmodels.RefreshAge), "old")

	callers := map[string]int{"alice": 10, "bob": 5} // alice has no row, bob an old one
	var wg sync.WaitGroup
	for person, n := range callers {
		req := request(t, person)
		for range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, _, err := src.For(context.Background(), req); err != nil {
					t.Errorf("For(%s) error = %v", person, err)
				}
			}()
		}
	}
	wg.Wait()
	close(l.gate)
	src.Wait()

	for person := range callers {
		if n := l.callsFor(person); n != 1 {
			t.Errorf("%s: %d refreshes for %d reads, want 1", person, n, callers[person])
		}
	}

	// Once the first has finished, a row that is old again starts another.
	put(t, rows, "bob", now.Add(-2*personmodels.RefreshAge), "old")
	if _, _, err := src.For(context.Background(), request(t, "bob")); err != nil {
		t.Fatal(err)
	}
	src.Wait()
	if n := l.callsFor("bob"); n != 2 {
		t.Errorf("bob: %d refreshes after the first finished, want 2", n)
	}
}

func TestBackgroundRefreshOutlivesTheRequest(t *testing.T) {
	l := &fakeLister{answer: []string{"m"}, gate: make(chan struct{})}
	src, rows := newSource(t, l, &fakeTokens{})

	ctx, cancel := context.WithCancel(context.Background())
	if _, found, err := src.For(ctx, request(t, "alice")); err != nil || found {
		t.Fatalf("For() = found %v, err %v; want not found", found, err)
	}
	cancel() // the request is over before the key manager answers
	close(l.gate)
	src.Wait()

	if row := get(t, rows, "alice"); !slices.Equal(row.Models, []string{"m"}) {
		t.Errorf("row = %v, want [m] stored after the request ended", row.Models)
	}
}

func TestAFailedRefreshKeepsTheStoredListLogsAndCounts(t *testing.T) {
	signIn := errors.New("sign in to Tapas again")
	tests := []struct {
		name      string
		tokensErr error
		listErr   error
		counted   bool // a counter is configured
	}{
		{"the key manager fails", nil, errors.New("packapi: GET /api/models answered 503"), true},
		{"no token for the person", signIn, nil, true},
		{"no counter configured records nothing and does not panic", nil, errors.New("answered 500"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			reader := installMeter(t)
			l := &fakeLister{answer: []string{"new"}, err: tc.listErr}
			src, rows := newSource(t, l, &fakeTokens{err: tc.tokensErr})
			if tc.counted {
				src.Failures = telemetry.NewModelListRefreshes()
			}
			old := now.Add(-2 * personmodels.RefreshAge)
			put(t, rows, "alice", old, "a", "b")

			got, found, err := src.For(context.Background(), request(t, "alice"))
			if err != nil || !found || !slices.Equal(got, []string{"a", "b"}) {
				t.Fatalf("For() = %v, %v, %v; want [a b], true, nil", got, found, err)
			}
			src.Wait()

			row := get(t, rows, "alice")
			if !slices.Equal(row.Models, []string{"a", "b"}) || !row.FetchedAt.Equal(old) {
				t.Errorf("row = %v at %v, want the stored [a b] at %v kept", row.Models, row.FetchedAt, old)
			}
			lines := logs.lines("ai.model_list_refresh_failed")
			if len(lines) != 1 || !strings.Contains(lines[0], "user=alice") {
				t.Errorf("logged %q, want one ai.model_list_refresh_failed for alice", lines)
			}
			if strings.Contains(logs.String(), tokenOf("alice")) {
				t.Error("the logs carry the person's bearer")
			}
			want := int64(0)
			if tc.counted {
				want = 1
			}
			if n := failures(t, reader); n != want {
				t.Errorf("counted %d failures, want %d", n, want)
			}
		})
	}
}

func TestRefreshStoresTheKeyManagersAnswer(t *testing.T) {
	l := &fakeLister{answer: []string{"openrouter/anthropic/claude-sonnet:beta", "gpt-4o", "hidden"}}
	tk := &fakeTokens{}
	src, rows := newSource(t, l, tk)
	src.Hidden = []string{"hidden"}
	req := request(t, "alice")

	got, err := src.Refresh(context.Background(), req)
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if !slices.Equal(got, l.answer) {
		t.Errorf("Refresh() = %v, want %v", got, l.answer)
	}
	if l.callsFor("alice") != 1 {
		t.Error("the key manager was not called with alice's token")
	}
	if len(tk.got) != 1 || tk.got[0] != req {
		t.Errorf("token requests = %+v, want the request as given, once", tk.got)
	}
	// The row keeps every id the key manager listed, hidden ones too.
	row := get(t, rows, "alice")
	if !slices.Equal(row.Models, l.answer) || !row.FetchedAt.Equal(now) {
		t.Errorf("row = %v at %v, want %v at %v", row.Models, row.FetchedAt, l.answer, now)
	}
}

func TestHiddenIdsAreNeverListedNorTheDefault(t *testing.T) {
	l := &fakeLister{}
	src, rows := newSource(t, l, &fakeTokens{})
	src.Hidden = []string{"text-embedding-3-small", "gpt-4o"}
	put(t, rows, "alice", now, "gpt-4o", "text-embedding-3-small", "Gpt-4o", "openrouter/x:beta")

	got, found, err := src.For(context.Background(), request(t, "alice"))
	if err != nil || !found {
		t.Fatalf("For() found %v, err %v", found, err)
	}
	want := []string{"Gpt-4o", "openrouter/x:beta"} // matched exactly: Gpt-4o is not gpt-4o
	if !slices.Equal(got, want) {
		t.Errorf("For() = %v, want %v", got, want)
	}
	if model, _ := personmodels.Default("gpt-4o", got); model != "Gpt-4o" {
		t.Errorf("Default(hidden platform model) = %q, want the first listed Gpt-4o", model)
	}
	if l.total() != 0 {
		t.Error("For called the key manager for a fresh row")
	}
}

func TestVisible(t *testing.T) {
	tests := []struct {
		name         string
		list, hidden []string
		want         []string
	}{
		{"nothing hidden", []string{"a", "b"}, nil, []string{"a", "b"}},
		{"hidden ids left out, order kept", []string{"a", "x", "b", "y"}, []string{"y", "x"}, []string{"a", "b"}},
		{"exact match only", []string{"GPT-4o", "gpt-4o"}, []string{"gpt-4o"}, []string{"GPT-4o"}},
		{"a hidden id not listed changes nothing", []string{"a"}, []string{"z"}, []string{"a"}},
		{"everything hidden", []string{"a"}, []string{"a"}, []string{}},
		{"no list", nil, []string{"a"}, []string{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := personmodels.Visible(tc.list, tc.hidden); !slices.Equal(got, tc.want) {
				t.Errorf("Visible(%v, %v) = %v, want %v", tc.list, tc.hidden, got, tc.want)
			}
		})
	}
}

func TestDefault(t *testing.T) {
	tests := []struct {
		name        string
		platform    string
		list        []string
		wantModel   string
		wantOrdered []string
	}{
		{"the platform default when listed, first in the order", "b", []string{"a", "b", "c"}, "b", []string{"b", "a", "c"}},
		{"else the list's first", "z", []string{"a", "b"}, "a", []string{"a", "b"}},
		{"matched exactly", "GPT-4o", []string{"gpt-4o", "x"}, "gpt-4o", []string{"gpt-4o", "x"}},
		{"no list: the platform default alone", "p", nil, "p", []string{"p"}},
		{"an empty list: the platform default alone", "p", []string{}, "p", []string{"p"}},
		{"no platform default: the list's first", "", []string{"a", "b"}, "a", []string{"a", "b"}},
		{"neither: nothing", "", nil, "", nil},
		{"duplicates appear once", "a", []string{"b", "a", "b"}, "a", []string{"a", "b"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			model, ordered := personmodels.Default(tc.platform, tc.list)
			if model != tc.wantModel || !slices.Equal(ordered, tc.wantOrdered) {
				t.Errorf("Default(%q, %v) = %q, %v; want %q, %v", tc.platform, tc.list, model, ordered, tc.wantModel, tc.wantOrdered)
			}
		})
	}
}

// Allowed is the one rule for a person's models and default (Q21, Q61):
// hidden ids are left out with a row and without one, an empty visible list
// is no model, and the platform default is the model only when visible.
func TestAllowed(t *testing.T) {
	hidden := []string{"embed", "secret-model"}
	tests := []struct {
		name       string
		platform   string
		stored     []string
		found      bool
		wantModels []string
		wantModel  string
	}{
		{name: "row with visible ids and the default", platform: "p", stored: []string{"a", "embed", "p"}, found: true,
			wantModels: []string{"a", "p"}, wantModel: "p"},
		{name: "default not in the person's list", platform: "p", stored: []string{"embed", "openrouter/x:beta", "a"}, found: true,
			wantModels: []string{"openrouter/x:beta", "a"}, wantModel: "openrouter/x:beta"},
		{name: "default in the list but hidden", platform: "secret-model", stored: []string{"secret-model", "a"}, found: true,
			wantModels: []string{"a"}, wantModel: "a"},
		{name: "ids differing in case are not the default", platform: "p", stored: []string{"P", "q"}, found: true,
			wantModels: []string{"P", "q"}, wantModel: "P"},
		{name: "row with only hidden ids", platform: "p", stored: []string{"embed"}, found: true,
			wantModels: []string{}, wantModel: ""},
		{name: "row with no ids", platform: "p", stored: []string{}, found: true,
			wantModels: []string{}, wantModel: ""},
		{name: "no row, default visible", platform: "p", found: false,
			wantModels: []string{"p"}, wantModel: "p"},
		{name: "no row, default hidden", platform: "secret-model", found: false,
			wantModels: []string{}, wantModel: ""},
		{name: "no row, no platform default", platform: "", found: false,
			wantModels: []string{}, wantModel: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			models, model := personmodels.Allowed(tc.platform, tc.stored, tc.found, hidden)
			if model != tc.wantModel || !slices.Equal(models, tc.wantModels) || models == nil {
				t.Errorf("Allowed(%q, %v, %v) = %#v, %q; want %#v, %q", tc.platform, tc.stored, tc.found, models, model, tc.wantModels, tc.wantModel)
			}
		})
	}
}

// Ordered is Allowed with the default first, each id once.
func TestOrdered(t *testing.T) {
	hidden := []string{"embed"}
	for _, tc := range []struct {
		name       string
		platform   string
		stored     []string
		found      bool
		wantModels []string
		wantModel  string
	}{
		{name: "the default listed later moves first", platform: "p", stored: []string{"a", "embed", "p"}, found: true,
			wantModels: []string{"p", "a"}, wantModel: "p"},
		{name: "the default not listed: the list's first leads", platform: "p", stored: []string{"b", "a"}, found: true,
			wantModels: []string{"b", "a"}, wantModel: "b"},
		{name: "only hidden ids: none", platform: "p", stored: []string{"embed"}, found: true,
			wantModels: []string{}, wantModel: ""},
		{name: "no row: the platform default alone", platform: "p",
			wantModels: []string{"p"}, wantModel: "p"},
		{name: "no row, no platform default: none", platform: "",
			wantModels: []string{}, wantModel: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			models, model := personmodels.Ordered(tc.platform, tc.stored, tc.found, hidden)
			if model != tc.wantModel || !slices.Equal(models, tc.wantModels) {
				t.Errorf("Ordered(%q, %v, %v) = %#v, %q; want %#v, %q", tc.platform, tc.stored, tc.found, models, model, tc.wantModels, tc.wantModel)
			}
		})
	}
}

func TestMaxAgeOverridesTheRefreshAge(t *testing.T) {
	l := &fakeLister{answer: []string{"c"}}
	src, rows := newSource(t, l, &fakeTokens{})
	src.MaxAge = time.Minute
	put(t, rows, "alice", now.Add(-2*time.Minute), "a")
	if _, _, err := src.For(context.Background(), request(t, "alice")); err != nil {
		t.Fatal(err)
	}
	src.Wait()
	if l.callsFor("alice") != 1 {
		t.Error("a row older than MaxAge did not start a refresh")
	}
}

// clock is a Source.Now that a test moves.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func TestAFailedRefreshIsNotRetriedWithinTheGap(t *testing.T) {
	tests := []struct {
		name      string
		tokensErr error
		listErr   error
		wantLevel string // the level of the one log line
		wantCount int64
	}{
		{"the key manager fails", nil, errors.New("packapi: GET /api/models answered 503"), "WARN", 1},
		{"the person must sign in again", fmt.Errorf("minting: %w", agenttoken.ErrSignInAgain), nil, "DEBUG", 0},
		{"the person is blocked", agenttoken.ErrBlocked, nil, "DEBUG", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			reader := installMeter(t)
			l := &fakeLister{answer: []string{"m"}, err: tc.listErr}
			tk := &fakeTokens{err: tc.tokensErr}
			src, _ := newSource(t, l, tk)
			clk := &clock{t: now}
			src.Now = clk.Now
			src.Failures = telemetry.NewModelListRefreshes()
			req := request(t, "alice")

			for range 3 {
				if _, found, err := src.For(context.Background(), req); err != nil || found {
					t.Fatalf("For() = found %v, err %v; want not found", found, err)
				}
				src.Wait()
				clk.Add(10 * time.Second)
			}
			if n := len(tk.got); n != 1 {
				t.Errorf("%d refreshes within the gap, want 1", n)
			}
			lines := logs.lines("ai.model_list_refresh_failed")
			if len(lines) != 1 || !strings.Contains(lines[0], "level="+tc.wantLevel) {
				t.Errorf("logged %q, want one line at %s", lines, tc.wantLevel)
			}
			if n := failures(t, reader); n != tc.wantCount {
				t.Errorf("counted %d failures, want %d", n, tc.wantCount)
			}

			clk.Add(personmodels.RetryGap) // the gap is over
			if _, _, err := src.For(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			src.Wait()
			if n := len(tk.got); n != 2 {
				t.Errorf("%d refreshes after the gap, want 2", n)
			}
		})
	}
}

func TestASuccessfulRefreshEndsTheGap(t *testing.T) {
	l := &fakeLister{answer: []string{"m"}, err: errors.New("answered 503")}
	tk := &fakeTokens{}
	src, rows := newSource(t, l, tk)
	clk := &clock{t: now}
	src.Now = clk.Now
	req := request(t, "alice")

	if _, _, err := src.For(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	src.Wait()
	l.err = nil
	clk.Add(time.Second)
	if _, err := src.Refresh(context.Background(), req); err != nil { // as after a sign-in
		t.Fatalf("Refresh() error = %v", err)
	}
	if err := rows.Delete(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	clk.Add(time.Second)
	if _, _, err := src.For(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	src.Wait()
	if n := len(tk.got); n != 3 {
		t.Errorf("%d token requests, want 3: a success ends the gap", n)
	}
}
