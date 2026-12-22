package lokiread

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/audit"
)

const (
	bearer = "bearer-that-must-not-leak"
	day    = 24 * time.Hour
)

// stored is one entry of the stand-in.
type stored struct {
	at   time.Time
	app  string
	body string
	md   map[string]string
}

// loki stands in for the audit route and the Loki behind it. As Loki does, it
// takes start as inclusive and end as exclusive, answers newest first, and
// cuts at limit. Entries that share a time come in no fixed order.
type loki struct {
	entries []stored
	merged  bool                                                            // ignore the encoding flag: metadata among the stream labels
	before  func(w http.ResponseWriter, r *http.Request, n int) (done bool) // n counts requests from 1

	mu   sync.Mutex
	reqs []*http.Request
}

var matcher = regexp.MustCompile(`\| (audit_[a-z_]+)="([^"]*)"`)

func (l *loki) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	l.reqs = append(l.reqs, r)
	n := len(l.reqs)
	l.mu.Unlock()
	if l.before != nil && l.before(w, r, n) {
		return
	}
	v := r.URL.Query()
	start, end, limit := atoi(v.Get("start")), atoi(v.Get("end")), int(atoi(v.Get("limit")))
	if limit > 5000 || v.Get("direction") != "backward" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var hits []stored
	for _, e := range l.entries {
		ns := e.at.UnixNano()
		ok := ns >= start && ns < end
		if app, found := strings.CutPrefix(v.Get("query"), `{app="`); found && !strings.HasPrefix(app, e.app+`"}`) {
			ok = false
		}
		for _, m := range matcher.FindAllStringSubmatch(v.Get("query"), -1) {
			ok = ok && e.md[m[1]] == m[2]
		}
		if ok {
			hits = append(hits, e)
		}
	}
	rand.Shuffle(len(hits), func(i, j int) { hits[i], hits[j] = hits[j], hits[i] })
	slices.SortStableFunc(hits, func(a, b stored) int { return b.at.Compare(a.at) })
	hits = hits[:min(limit, len(hits))]

	type stream struct {
		Stream map[string]string `json:"stream"`
		Values [][]any           `json:"values"`
	}
	streams := []*stream{}
	byApp := map[string]*stream{}
	for _, e := range hits {
		ts := strconv.FormatInt(e.at.UnixNano(), 10)
		if l.merged || r.Header.Get("X-Loki-Response-Encoding-Flags") != "categorize-labels" {
			labels := map[string]string{"app": e.app}
			for k, val := range e.md {
				labels[k] = val
			}
			streams = append(streams, &stream{Stream: labels, Values: [][]any{{ts, e.body}}})
			continue
		}
		s := byApp[e.app]
		if s == nil {
			s = &stream{Stream: map[string]string{"app": e.app}}
			byApp[e.app] = s
			streams = append(streams, s)
		}
		s.Values = append(s.Values, []any{ts, e.body, map[string]any{"structuredMetadata": e.md}})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "success",
		"data": map[string]any{"resultType": "streams", "result": streams}})
}

func (l *loki) requests() []*http.Request {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.reqs)
}

func atoi(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		panic(err)
	}
	return n
}

// saved is a stored event of app tapas; change alters its fields.
func saved(at time.Time, id string, change ...func(map[string]string)) stored {
	md := map[string]string{
		"audit_audit_version": "1", "audit_id": id, "audit_action": "app.create", "audit_result": "allowed",
		"audit_actor_kind": "person", "audit_via_kind": "session", "audit_object_kind": "app",
	}
	for _, c := range change {
		c(md)
	}
	return stored{at: at, app: "tapas", body: body(id, md), md: md}
}

func set(k, v string) func(map[string]string) { return func(md map[string]string) { md[k] = v } }

func body(id string, md map[string]string) string {
	return fmt.Sprintf("%s %x", id, sha256.Sum256(fmt.Append(nil, md)))
}

func serve(t *testing.T, h http.Handler) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, HTTP: srv.Client(), Window: 30 * day, Budget: 10 * time.Second}
}

// readAll pages from the newest to the end and returns every item.
func readAll(t *testing.T, c *Client, q Query) (items []Item, pages int) {
	t.Helper()
	for {
		p, err := c.Events(t.Context(), bearer, q)
		if err != nil {
			t.Fatalf("page %d: %v", pages+1, err)
		}
		pages++
		if len(p.Items) > q.Limit {
			t.Fatalf("page %d has %d items, limit %d", pages, len(p.Items), q.Limit)
		}
		items = append(items, p.Items...)
		if p.Next == nil {
			return items, pages
		}
		if pages > 200 {
			t.Fatal("paging does not end")
		}
		// The cursor travels to the browser and back.
		raw, err := json.Marshal(p.Next)
		if err != nil {
			t.Fatal(err)
		}
		q.Before = &Cursor{}
		if err := json.Unmarshal(raw, q.Before); err != nil {
			t.Fatal(err)
		}
	}
}

func TestClientQuery(t *testing.T) {
	const subject = "6f1c0a52-3b7e-4c1d-9a55-0d2f8e7b4c10"
	tests := []struct {
		name string
		q    Query
		want string // "" when the query is refused before any request
	}{
		{"no filter", Query{}, `{app=~".+"}`},
		{"app", Query{App: "tapas"}, `{app="tapas"}`},
		{"action", Query{Action: "app.create"}, `{app=~".+"} | audit_action="app.create"`},
		{"subject", Query{ActorSubject: subject}, `{app=~".+"} | audit_actor_subject="` + subject + `"`},
		{"object kind", Query{ObjectKind: "app"}, `{app=~".+"} | audit_object_kind="app"`},
		{"object id", Query{ObjectID: "a/b:c-1"}, `{app=~".+"} | audit_object_id="a/b:c-1"`},
		{"result", Query{Result: "refused"}, `{app=~".+"} | audit_result="refused"`},
		{"all", Query{App: "tapas", Action: "job.run", ActorSubject: subject, ObjectKind: "job", ObjectID: "7", Result: "allowed"},
			`{app="tapas"} | audit_action="job.run" | audit_actor_subject="` + subject + `" | audit_object_kind="job" | audit_object_id="7" | audit_result="allowed"`},
		{"app that breaks the pattern", Query{App: `x"} or {app="y`}, ""},
		{"app in uppercase", Query{App: "Tapas"}, ""},
		{"app over 63 characters", Query{App: strings.Repeat("a", 64)}, ""},
		{"app with a last newline", Query{App: "tapas\n"}, ""},
		{"action that breaks the pattern", Query{Action: `a" or audit_id!="`}, ""},
		{"subject that breaks the pattern", Query{ActorSubject: "secret value"}, ""},
		{"object kind that breaks the pattern", Query{ObjectKind: "App"}, ""},
		{"object id that breaks the pattern", Query{ObjectID: "secret`value"}, ""},
		{"result that is neither", Query{Result: "denied"}, ""},
		{"limit of zero", Query{Limit: -1}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := &loki{}
			c := serve(t, l)
			q := tt.q
			q.Limit += 50
			if tt.q.Limit < 0 {
				q.Limit = 0
			}
			q.To = time.Now().Add(-day)
			q.From = q.To.Add(-time.Hour)
			_, err := c.Events(t.Context(), bearer, q)
			reqs := l.requests()
			if tt.want == "" {
				if err == nil || len(reqs) != 0 {
					t.Fatalf("err %v after %d requests, want an error and none", err, len(reqs))
				}
				for _, v := range []string{tt.q.App, tt.q.Action, tt.q.ActorSubject, tt.q.ObjectID} {
					if v != "" && strings.Contains(err.Error(), v) {
						t.Errorf("the error holds the filter's value: %v", err)
					}
				}
				return
			}
			if err != nil || len(reqs) != 1 {
				t.Fatalf("err %v, %d requests", err, len(reqs))
			}
			r := reqs[0]
			if r.Method != http.MethodGet || r.URL.Path != "/loki/api/v1/query_range" {
				t.Errorf("asked %s %s", r.Method, r.URL.Path)
			}
			if got := r.Header.Get("Authorization"); got != "Bearer "+bearer {
				t.Error("the bearer is not the person's")
			}
			got := map[string]string{}
			for k, v := range r.URL.Query() {
				got[k] = strings.Join(v, ",")
			}
			want := map[string]string{"query": tt.want, "limit": "50", "direction": "backward",
				"start": strconv.FormatInt(q.From.UnixNano(), 10), "end": strconv.FormatInt(q.To.UnixNano(), 10)}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("query\n got %v\nwant %v", got, want)
			}
		})
	}
}

func TestClientReadsEveryField(t *testing.T) {
	at := time.Now().Add(-time.Hour).UTC().Round(0)
	count, size := int64(3), int64(9007199254740991)
	full := saved(at, "e-1", set("audit_outcome", "ok"), set("audit_operation", "notion-search"),
		set("audit_count", "3"), set("audit_bytes", "9007199254740991"), set("audit_actor_kind", "system"),
		set("audit_actor_component", "cli"), set("audit_actor_subject", "s-1"), set("audit_via_kind", "token"),
		set("audit_via_token_id", "t-1"), set("audit_object_id", "o-1"), set("audit_object_owner_subject", "s-2"),
		set("audit_source_ip", "192.0.2.10"))
	want := Item{Body: full.body, Event: audit.Event{
		Version: 1, ID: "e-1", Time: at, App: "tapas", Action: "app.create", Result: "allowed", Outcome: "ok",
		Operation: "notion-search", Count: &count, Bytes: &size, ActorKind: "system", ActorComponent: "cli",
		ActorSubject: "s-1", ViaKind: "token", ViaTokenID: "t-1", ObjectKind: "app", ObjectID: "o-1",
		ObjectOwner: "s-2", SourceIP: "192.0.2.10",
	}}
	for _, merged := range []bool{false, true} {
		t.Run(fmt.Sprintf("merged labels %v", merged), func(t *testing.T) {
			c := serve(t, &loki{entries: []stored{full}, merged: merged})
			p, err := c.Events(t.Context(), bearer, Query{Limit: 5})
			if err != nil || len(p.Items) != 1 || !reflect.DeepEqual(p.Items[0], want) {
				t.Fatalf("err %v\n got %+v\nwant %+v", err, p.Items, want)
			}
		})
	}
}

func TestClientPaging(t *testing.T) {
	base := time.Now().Add(-40 * day).Truncate(time.Millisecond)
	run := func(at time.Time, prefix string, n int) (out []stored) {
		for i := range n {
			out = append(out, saved(at, fmt.Sprintf("%s-%04d", prefix, i)))
		}
		return out
	}
	bad := func(e stored) stored { delete(e.md, "audit_action"); return e }
	tests := []struct {
		name    string
		entries []stored
		limit   int
		from    time.Time
		to      time.Time
		want    int
	}{
		{"none", nil, 2, time.Time{}, time.Time{}, 0},
		{"5 in one millisecond across a boundary",
			slices.Concat(run(base.Add(time.Second), "a", 1), run(base, "b", 5), run(base.Add(-time.Second), "c", 1)), 3, time.Time{}, time.Time{}, 7},
		{"more at one time than several pages hold", slices.Concat(run(base, "a", 23), run(base.Add(-1), "b", 2)), 2, time.Time{}, time.Time{}, 25},
		{"one nanosecond apart", slices.Concat(run(base, "a", 1), run(base.Add(1), "b", 1), run(base.Add(2), "c", 1)), 1, time.Time{}, time.Time{}, 3},
		{"limit of 1 with a shared time", run(base, "a", 4), 1, time.Time{}, time.Time{}, 4},
		{"across windows", slices.Concat(run(base, "a", 3), run(base.Add(-100*day), "b", 3), run(base.Add(-300*day), "c", 3)), 2, time.Time{}, time.Time{}, 9},
		{"from is inclusive and to is not", slices.Concat(run(base, "a", 2), run(base.Add(time.Second), "b", 2)), 50, base, base.Add(time.Second), 2},
		{"a time shared by more entries that do not parse than a page asks for",
			slices.Concat(run(base, "a", 2), func() (out []stored) {
				for _, e := range run(base, "x", 30) {
					out = append(out, bad(e))
				}
				return out
			}(), run(base.Add(-time.Hour), "b", 2)), 2, time.Time{}, time.Time{}, 4},
		{"a time shared by more exact repeats than a page asks for",
			slices.Concat(slices.Repeat(run(base, "a", 1), 40), run(base, "b", 2), run(base.Add(-1), "c", 1)), 1, time.Time{}, time.Time{}, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := &loki{entries: tt.entries}
			c := serve(t, l)
			items, _ := readAll(t, c, Query{Limit: tt.limit, From: tt.from, To: tt.to})
			ids := map[string]int{}
			for i, it := range items {
				ids[it.ID]++
				if i > 0 && it.Time.After(items[i-1].Time) {
					t.Errorf("item %d is newer than the one before it", i)
				}
			}
			if len(items) != tt.want || len(ids) != tt.want {
				t.Errorf("%d items, %d IDs, want %d of each", len(items), len(ids), tt.want)
			}
			for _, r := range l.requests() {
				v := r.URL.Query()
				if span := atoi(v.Get("end")) - atoi(v.Get("start")); span <= 0 || span > int64(c.Window) {
					t.Errorf("a request spans %s, the window is %s", time.Duration(span), c.Window)
				}
			}
		})
	}
}

// More entries at one time than Loki returns to one query cannot be paged:
// the call says so and does not skip them.
func TestClientMoreAtOneTimeThanLokiReturns(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	l := &loki{}
	for i := range maxEntries + 1 {
		l.entries = append(l.entries, saved(at, strconv.Itoa(i)))
	}
	c := serve(t, l)
	c.Budget = 5 * time.Minute // large answers are slow under the race detector
	q := Query{Limit: 2000}
	for range 3 {
		p, err := c.Events(t.Context(), bearer, q)
		if err != nil {
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("err %v, want ErrUnavailable", err)
			}
			return
		}
		if p.Next == nil {
			t.Fatal("the read ended with entries left out")
		}
		q.Before = p.Next
	}
	t.Fatal("every page answered: entries were lost")
}

func TestClientRepeatsAndConflicts(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	first := saved(at, "a")
	otherApp := saved(at, "a", set("audit_action", "app.delete"))
	otherApp.app = "other"
	tests := []struct {
		name     string
		entries  []stored
		conflict []bool // per item
	}{
		{"an exact repeat is listed once", []stored{first, first}, []bool{false}},
		{"two bodies of one event conflict", []stored{first, saved(at, "a", set("audit_result", "refused")), saved(at.Add(-1), "b")}, []bool{true, true, false}},
		{"two bodies at different times conflict", []stored{first, saved(at.Add(-time.Minute), "a", set("audit_result", "refused"))}, []bool{true, true}},
		{"one ID in two apps does not conflict", []stored{first, otherApp}, []bool{false, false}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := serve(t, &loki{entries: tt.entries}).Events(t.Context(), bearer, Query{Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			var got []bool
			for _, it := range p.Items {
				got = append(got, it.Conflict)
			}
			if !slices.Equal(got, tt.conflict) {
				t.Errorf("conflicts %v, want %v", got, tt.conflict)
			}
		})
	}
}

func TestClientSkipsWhatDoesNotParse(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	tests := []struct {
		name   string
		change func(map[string]string)
	}{
		{"no ID", func(md map[string]string) { delete(md, "audit_id") }},
		{"a version that is no number", set("audit_audit_version", "one")},
		{"a later version", set("audit_audit_version", "2")},
		{"a count that is no number", set("audit_count", "secret-value")},
		{"bytes that are no number", set("audit_bytes", "1.5")},
		{"a field that breaks its rule", set("audit_action", "Secret Value")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logged bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
			defer slog.SetDefault(old)
			l := &loki{entries: []stored{saved(at, "good-1"), saved(at, "bad", tt.change), saved(at.Add(-1), "good-2")}}
			p, err := serve(t, l).Events(t.Context(), bearer, Query{Limit: 10})
			if err != nil || len(p.Items) != 2 || p.Items[0].ID != "good-1" || p.Items[1].ID != "good-2" {
				t.Fatalf("err %v, items %+v, want the two that parse", err, p.Items)
			}
			if out := logged.String(); !strings.Contains(out, "audit.read_skipped") || !strings.Contains(out, "entries=1") ||
				strings.Contains(strings.ToLower(out), "secret") || strings.Contains(out, "good") {
				t.Errorf("logged %q, want the count of skipped entries and no value", out)
			}
		})
	}
}

// What a call leaves out is counted in the log however the call ends.
func TestClientCountsSkippedWhenItStops(t *testing.T) {
	answer := func(code int) func(http.ResponseWriter, *http.Request) bool {
		return func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(code); return true }
	}
	tests := []struct {
		name string
		late func(http.ResponseWriter, *http.Request) bool // the second window's answer
		want error
	}{
		{"the next window fails", answer(502), ErrUnavailable},
		{"the next window is refused", answer(403), ErrForbidden},
		{"the next window times out", answer(504), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logged bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
			defer slog.SetDefault(old)
			l := &loki{entries: []stored{saved(time.Now().Add(-time.Hour), "bad", set("audit_action", "Secret Value"))},
				before: func(w http.ResponseWriter, r *http.Request, n int) bool { return n > 1 && tt.late(w, r) }}
			_, err := serve(t, l).Events(t.Context(), bearer, Query{Limit: 10})
			check(t, err, tt.want)
			if out := logged.String(); strings.Count(out, "audit.read_skipped") != 1 || !strings.Contains(out, "entries=1") ||
				strings.Contains(out, "Secret") {
				t.Errorf("logged %q, want one line with the count and no value", out)
			}
		})
	}
}

// app says which application wrote an event, so only the stream label the
// audit collector sets may name it.
func TestClientAppIsTheStreamLabel(t *testing.T) {
	e := saved(time.Now().Add(-time.Hour), "a", set("app", "tapas"))
	e.app = "other"
	p, err := serve(t, &loki{entries: []stored{e}}).Events(t.Context(), bearer, Query{Limit: 5})
	if err != nil || len(p.Items) != 1 || p.Items[0].App != "other" {
		t.Errorf("err %v, items %+v, want one of app other", err, p.Items)
	}
}

// The cursor goes into a URL, so Seen holds a short hash and no text.
func TestCursorSeen(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	c := serve(t, &loki{entries: []stored{saved(at, "a"), saved(at, "b"), saved(at, "c")}})
	p, err := c.Events(t.Context(), bearer, Query{Limit: 2})
	if err != nil || p.Next == nil || len(p.Next.Seen) != 2 {
		t.Fatalf("err %v, next %+v, want 2 seen", err, p.Next)
	}
	for _, k := range p.Next.Seen {
		if !regexp.MustCompile(`^[A-Za-z0-9_-]{16}$`).MatchString(k) {
			t.Errorf("seen %q, want 16 characters of URL-safe base64", k)
		}
	}
	of := func(app, id, body string) entry {
		return entry{body: body, fields: map[string]string{"app": app, "audit_id": id}}
	}
	keys := map[string]bool{}
	different := []entry{of("a", "b/c", "d"), of("a/b", "c", "d"), of("a", "b", "c/d"), of("a", "", "b/c/d"),
		of(`a" "b`, "c", "d"), of("a", `b" "c`, "d"), of("a", "b c", "d"), of("a b", "c", "d")}
	for _, e := range different {
		keys[e.key()] = true
	}
	if len(keys) != len(different) {
		t.Errorf("%d keys for %d different entries", len(keys), len(different))
	}
}

// hang answers nothing until the client gives up.
func hang(_ http.ResponseWriter, r *http.Request) bool {
	<-r.Context().Done()
	return true
}

func TestClientErrors(t *testing.T) {
	t.Parallel()
	status := func(code int) func(http.ResponseWriter, *http.Request, int) bool {
		return func(w http.ResponseWriter, r *http.Request, _ int) bool {
			http.Error(w, "body-that-must-not-leak "+bearer, code)
			return true
		}
	}
	write := func(s string) func(http.ResponseWriter, *http.Request, int) bool {
		return func(w http.ResponseWriter, r *http.Request, _ int) bool { _, _ = io.WriteString(w, s); return true }
	}
	const head = `{"status":"success","data":{"resultType":"streams","result":[`
	tests := []struct {
		name     string
		before   func(http.ResponseWriter, *http.Request, int) bool
		want     error
		admitted bool // what Admitted says; its error is want, but for a 403 or a body it does not read
		admitErr error
	}{
		{"401", status(401), ErrUnauthorized, false, ErrUnauthorized},
		{"403", status(403), ErrForbidden, false, nil},
		{"504", status(504), ErrTimeout, false, ErrTimeout},
		{"500", status(500), ErrUnavailable, false, ErrUnavailable},
		{"502", status(502), ErrUnavailable, false, ErrUnavailable},
		{"503", status(503), ErrUnavailable, false, ErrUnavailable},
		{"400", status(400), ErrUnavailable, false, ErrUnavailable},
		{"404", status(404), ErrUnavailable, false, ErrUnavailable},
		{"no answer in time", func(w http.ResponseWriter, r *http.Request, _ int) bool { return hang(w, r) }, ErrTimeout, false, ErrTimeout},
		{"a body that stops in time", func(w http.ResponseWriter, r *http.Request, _ int) bool {
			_, _ = io.WriteString(w, head)
			_ = http.NewResponseController(w).Flush()
			return hang(w, r)
		}, ErrTimeout, true, nil},
		{"a body cut off", func(w http.ResponseWriter, r *http.Request, _ int) bool {
			w.Header().Set("Content-Length", "1000")
			_, _ = io.WriteString(w, head)
			return true
		}, ErrUnavailable, true, nil},
		{"not JSON", write("body-that-must-not-leak"), ErrUnavailable, true, nil},
		{"not a list of streams", write(`{"status":"success","data":{"resultType":"matrix","result":[]}}`), ErrUnavailable, true, nil},
		{"an entry with no time", write(head + `{"stream":{"app":"tapas"},"values":[["body-that-must-not-leak","x"]]}]}}`), ErrUnavailable, true, nil},
		{"an entry outside the range", write(head + `{"stream":{"app":"tapas"},"values":[["1","body-that-must-not-leak"]]}]}}`), ErrUnavailable, true, nil},
		{"over 4 MiB", write(head + `]}}` + strings.Repeat(" ", 4<<20)), ErrUnavailable, true, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := serve(t, &loki{before: tt.before})
			if tt.want == ErrTimeout {
				c.Budget = time.Second
			}
			p, err := c.Events(t.Context(), bearer, Query{Limit: 5})
			check(t, err, tt.want)
			if !reflect.DeepEqual(p, Page{}) {
				t.Errorf("an error came with a page: %+v", p)
			}
			ok, err := c.Admitted(t.Context(), bearer)
			check(t, err, tt.admitErr)
			if ok != tt.admitted {
				t.Errorf("admitted %v, want %v", ok, tt.admitted)
			}
		})
	}
	t.Run("nothing listening", func(t *testing.T) {
		srv := httptest.NewServer(nil)
		srv.Close()
		_, err := (&Client{BaseURL: srv.URL, Window: day, Budget: time.Second}).Events(t.Context(), bearer, Query{Limit: 5})
		check(t, err, ErrUnavailable)
	})
	t.Run("a bad address", func(t *testing.T) {
		_, err := (&Client{BaseURL: "http://user:body-that-must-not-leak@[", Window: day, Budget: time.Second}).Events(t.Context(), bearer, Query{Limit: 5})
		check(t, err, ErrUnavailable)
	})
	t.Run("no window or budget", func(t *testing.T) {
		if _, err := (&Client{}).Events(t.Context(), bearer, Query{Limit: 5}); err == nil {
			t.Error("no error")
		}
	})
}

// check asks for exactly the one sentinel, and for no bearer or body in the text.
func check(t *testing.T, err, want error) {
	t.Helper()
	for _, s := range []error{ErrForbidden, ErrUnauthorized, ErrTimeout, ErrUnavailable} {
		if errors.Is(err, s) != (s == want) {
			t.Errorf("err %v, want %v", err, want)
		}
	}
	if err != nil && (strings.Contains(err.Error(), bearer) || strings.Contains(err.Error(), "must-not-leak")) {
		t.Errorf("the error holds the bearer or a body: %v", err)
	}
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer other.Close()
	c := serve(t, &loki{before: func(w http.ResponseWriter, r *http.Request, _ int) bool {
		w.Header().Set("Location", other.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
		return true
	}})
	_, err := c.Events(t.Context(), bearer, Query{Limit: 5})
	check(t, err, ErrUnavailable)
	_, err = c.Admitted(t.Context(), bearer)
	check(t, err, ErrUnavailable)
	if reached {
		t.Error("the redirect was followed")
	}
}

// A call that runs out of time after n answers gives what it has, or the
// timeout when no answer moved it on.
func TestClientBudget(t *testing.T) {
	t.Parallel()
	now := time.Now()
	newest := saved(now.Add(-time.Hour), "a")
	tests := []struct {
		name    string
		answers int // windows answered before the stand-in stops answering
		late    func(http.ResponseWriter, *http.Request) bool
		entries []stored
		items   int
		want    error
	}{
		{"items found", 1, hang, []stored{newest}, 1, nil},
		{"none found in the windows answered", 2, hang, nil, 0, nil},
		{"items found, then the route's own 504", 1, func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(504); return true }, []stored{newest}, 1, nil},
		{"no window answered", 0, hang, []stored{newest}, 0, ErrTimeout},
		{"items found, then the route fails", 1, func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(502); return true }, []stored{newest}, 0, ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := serve(t, &loki{entries: tt.entries, before: func(w http.ResponseWriter, r *http.Request, n int) bool {
				return n > tt.answers && tt.late(w, r)
			}})
			c.Budget = time.Second
			p, err := c.Events(t.Context(), bearer, Query{Limit: 5})
			check(t, err, tt.want)
			if tt.want != nil {
				return
			}
			if len(p.Items) != tt.items || p.Next == nil {
				t.Fatalf("%d items, next %v, want %d and a next", len(p.Items), p.Next, tt.items)
			}
			reached := now.Add(-time.Duration(tt.answers) * 30 * day)
			if d := p.SearchedTo.Sub(reached); d < 0 || d > time.Hour {
				t.Errorf("searched to %s, want about %s", p.SearchedTo, reached)
			}
		})
	}
}

func TestClientCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	c := serve(t, &loki{entries: []stored{saved(time.Now().Add(-time.Hour), "a")}, before: func(w http.ResponseWriter, r *http.Request, n int) bool {
		if n == 1 {
			return false
		}
		cancel()
		return hang(w, r)
	}})
	p, err := c.Events(ctx, bearer, Query{Limit: 5})
	check(t, err, nil)
	if !errors.Is(err, context.Canceled) || len(p.Items) != 0 {
		t.Errorf("err %v with %d items, want the caller's cancellation and none", err, len(p.Items))
	}
}

// A deadline the caller set is the time running out, as the budget is.
func TestClientCallersDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	c := serve(t, &loki{before: func(w http.ResponseWriter, r *http.Request, _ int) bool { return hang(w, r) }})
	c.Budget = time.Hour
	_, err := c.Events(ctx, bearer, Query{Limit: 5})
	check(t, err, ErrTimeout)
	_, err = c.Admitted(ctx, bearer)
	check(t, err, ErrTimeout)
}

// Matches only 11 months back, and time for 4 windows a call.
func TestClientReachesOldMatches(t *testing.T) {
	t.Parallel()
	now := time.Now()
	l := &loki{entries: []stored{saved(now.Add(-330*day), "old", set("audit_action", "rare"))}}
	for i := range 100 {
		l.entries = append(l.entries, saved(now.Add(-time.Duration(i)*3*day-time.Hour), strconv.Itoa(i)))
	}
	l.before = func(w http.ResponseWriter, r *http.Request, n int) bool { return n%5 == 0 && hang(w, r) }
	c := serve(t, l)
	c.Budget = time.Second
	q := Query{Action: "rare", Limit: 5}
	reached := now.Add(time.Hour)
	var items []Item
	empty := 0
	for page := 1; ; page++ {
		p, err := c.Events(t.Context(), bearer, q)
		if err != nil || page > 10 {
			t.Fatalf("page %d: %v", page, err)
		}
		if !p.SearchedTo.Before(reached) {
			t.Fatalf("page %d searched to %s, no further than %s", page, p.SearchedTo, reached)
		}
		reached = p.SearchedTo
		items = append(items, p.Items...)
		if p.Next == nil {
			break
		}
		if len(p.Items) == 0 {
			empty++
		}
		q.Before = p.Next
	}
	if len(items) != 1 || items[0].ID != "old" || empty == 0 {
		t.Errorf("items %+v after %d empty pages, want the old one after at least one", items, empty)
	}
	if reached.After(now.Add(-365 * day)) {
		t.Errorf("the read ended at %s, before the oldest time kept", reached)
	}
}

func TestClientAdmitted(t *testing.T) {
	l := &loki{}
	ok, err := serve(t, l).Admitted(t.Context(), bearer)
	if !ok || err != nil {
		t.Fatalf("admitted %v, err %v", ok, err)
	}
	v := l.requests()[0].URL.Query()
	if v.Get("limit") != "1" || atoi(v.Get("end"))-atoi(v.Get("start")) != int64(time.Second) || v.Get("query") != `{app=~".+"}` {
		t.Errorf("asked %v, want a limit of 1 over one second", v)
	}
}

// Asked tells an empty answer of the route from one it was not asked for.
func TestClientSaysWhetherTheRouteWasAsked(t *testing.T) {
	t.Parallel()
	now := time.Now()
	for _, tc := range []struct {
		name string
		q    Query
		want bool
	}{
		{"nothing found", Query{Limit: 5}, true},
		{"from is to", Query{From: now, To: now, Limit: 5}, false},
		{"to before the oldest time kept", Query{To: now.Add(-400 * day), Limit: 5}, false},
		{"a cursor before from", Query{From: now, Before: &Cursor{At: now.Add(-day)}, Limit: 5}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l := &loki{}
			p, err := serve(t, l).Events(t.Context(), bearer, tc.q)
			if err != nil || p.Next != nil {
				t.Fatalf("next %v, err %v, want a finished read", p.Next, err)
			}
			if p.Asked != tc.want || len(l.requests()) > 0 != tc.want {
				t.Errorf("asked %v after %d requests, want %v", p.Asked, len(l.requests()), tc.want)
			}
			if d := p.SearchedTo.Sub(Oldest(tc.q, now)).Abs(); d > time.Minute {
				t.Errorf("searched to %s, want what Oldest says: %s", p.SearchedTo, Oldest(tc.q, now))
			}
		})
	}
}
