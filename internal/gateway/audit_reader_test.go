package gateway_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/nebari-dev/javo/internal/audit/lokiread"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/gateway"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

const auditService = "audit"

// lokiEvent is one event of the stand-in's store.
type lokiEvent struct {
	at      time.Time
	app, id string
	md      map[string]string // over the fields every event has
}

// auditRoute stands in for the audit route and the Loki behind it: it admits
// the bearers in admits, answers newest first and cuts at limit. status,
// when it is not 0, is its answer to everyone.
type auditRoute struct {
	events []lokiEvent
	admits []string
	status int
	hang   bool

	mu      sync.Mutex
	bearers []string
}

var auditMatcher = regexp.MustCompile(`\| (audit_[a-z_]+)="([^"]*)"`)

func (l *auditRoute) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	l.mu.Lock()
	l.bearers = append(l.bearers, bearer)
	l.mu.Unlock()
	switch {
	case l.hang:
		<-r.Context().Done()
		return
	case l.status != 0:
		http.Error(w, "MARKER-BODY", l.status)
		return
	case !slices.Contains(l.admits, bearer):
		http.Error(w, "MARKER-BODY", http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	num := func(k string) int64 { n, _ := strconv.ParseInt(q.Get(k), 10, 64); return n }
	type stream struct {
		Stream map[string]string `json:"stream"`
		Values [][]any           `json:"values"`
	}
	events := slices.Clone(l.events)
	slices.SortStableFunc(events, func(a, b lokiEvent) int { return b.at.Compare(a.at) })
	streams, n := []stream{}, int64(0)
	for _, e := range events {
		md := map[string]string{
			"audit_audit_version": "1", "audit_id": e.id, "audit_action": "app.create", "audit_result": "allowed",
			"audit_actor_kind": "person", "audit_via_kind": "session", "audit_object_kind": "app",
		}
		for k, v := range e.md {
			md[k] = v
		}
		ok := e.at.UnixNano() >= num("start") && e.at.UnixNano() < num("end") && n < num("limit")
		if app, found := strings.CutPrefix(q.Get("query"), `{app="`); found {
			ok = ok && strings.HasPrefix(app, e.app+`"}`)
		}
		for _, m := range auditMatcher.FindAllStringSubmatch(q.Get("query"), -1) {
			ok = ok && md[m[1]] == m[2]
		}
		if ok {
			n++
			streams = append(streams, stream{map[string]string{"app": e.app},
				[][]any{{strconv.FormatInt(e.at.UnixNano(), 10), fmt.Sprintf("%s %v", e.id, md), map[string]any{"structuredMetadata": md}}}})
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"resultType": "streams", "result": streams}})
}

// asked is the bearers the route got.
func (l *auditRoute) asked() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.bearers)
}

// auditMinter is ModelMinter, or fails with err.
type auditMinter struct {
	apitest.ModelMinter
	err error
}

func (m auditMinter) Mint(ctx context.Context, offline, audience, scope string) (authprovider.Minted, error) {
	if m.err != nil {
		return authprovider.Minted{}, m.err
	}
	return m.ModelMinter.Mint(ctx, offline, audience, scope)
}

// bearerOf is the token auditMinter mints for person, once keepOffline ran.
func bearerOf(person string) string { return "model-token-off-" + person }

func keepOffline(t *testing.T, f *apitest.Fixture, person string) {
	t.Helper()
	if err := f.AgentTokens.Keep(context.Background(), person, "off-"+person); err != nil {
		t.Fatal(err)
	}
}

func newAuditFixture(t *testing.T, route *auditRoute, change ...func(*apitest.Options)) *apitest.Fixture {
	t.Helper()
	srv := httptest.NewServer(route)
	t.Cleanup(srv.Close)
	o := apitest.Options{
		AuditPage: true, OIDCIssuer: apitest.TestIssuer, AuditService: auditService, AgentTokens: auditMinter{},
		AuditRead:          &lokiread.Client{BaseURL: srv.URL, Window: 30 * 24 * time.Hour, Budget: 10 * time.Second},
		AgentTokenServices: []agenttoken.Service{{Name: auditService, Audience: "audit-route", Scope: "openid", MinScope: token.ScopeReadWrite}},
	}
	for _, c := range change {
		c(&o)
	}
	return apitest.New(t, o)
}

type auditAnswer struct {
	Items         []map[string]any `json:"items"`
	Next          string           `json:"next"`
	SearchedTo    *time.Time       `json:"searchedTo"`
	Source        string           `json:"source"`
	Notice        string           `json:"notice"`
	Pending       *int64           `json:"pending"`
	OldestPending *time.Time       `json:"oldestPending"`
	SetAside      *int64           `json:"setAside"`
}

func readAudit(t *testing.T, f *apitest.Fixture, c *http.Cookie, q url.Values) auditAnswer {
	t.Helper()
	w := f.Do(http.MethodGet, "/api/audit/events?"+q.Encode(), "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("%v: %d %s", q, w.Code, w.Body)
	}
	return apitest.Decode[auditAnswer](t, w)
}

// refusals is tapas.audit.read.refusals by outcome.
func refusals(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "tapas.audit.read.refusals" {
				continue
			}
			for _, p := range m.Data.(metricdata.Sum[int64]).DataPoints {
				v, _ := p.Attributes.Value("tapas.outcome")
				out[v.AsString()] += p.Value
			}
		}
	}
	return out
}

// Through the whole gateway: an auditor who is no admin reads every
// application's events, a Tapas admin who is no auditor still reads
// Tapas's own, and each cause that stops a read is told apart. Not
// parallel: it takes the global meter provider and the default logger.
func TestAuditReadsThePlatformAsTheCaller(t *testing.T) {
	var logs bytes.Buffer
	oldLog, oldMeter := slog.Default(), otel.GetMeterProvider()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(oldLog); otel.SetMeterProvider(oldMeter) })
	auditor, admin := apitest.PersonID("alice"), apitest.PersonID("carol")
	for _, tc := range []struct {
		name            string
		status          int  // the route's, 0 for its own
		hang, auditor   bool // the route hangs; the route admits both people
		noToken, noMint bool // the broker has no token; the provider fails
		service         string
		code            int // what the person who is no admin gets
		title           reasons.MessageCode
		notice, outcome string // what the admin gets beside Tapas's own events
	}{
		{name: "admitted", auditor: true, code: 200},
		{name: "not admitted", code: 403, title: reasons.MsgAuditNotAllowed, notice: "not_auditor", outcome: "forbidden"},
		{name: "no stored sign-in", noToken: true, code: 403, title: reasons.MsgAuditSignInAgain, notice: "sign_in_again", outcome: "sign_in_again"},
		{name: "the provider fails", noMint: true, code: 502, title: reasons.MsgAuditRouteFailed, notice: "route_unavailable", outcome: "unavailable"},
		{name: "a service the broker does not list", service: "other", code: 502, title: reasons.MsgAuditRouteFailed, notice: "route_unavailable", outcome: "unavailable"},
		{name: "the route refuses the token", status: 401, code: 502, title: reasons.MsgAuditRouteFailed, notice: "route_unavailable", outcome: "unavailable"},
		{name: "the route fails", status: 500, code: 502, title: reasons.MsgAuditRouteFailed, notice: "route_unavailable", outcome: "unavailable"},
		{name: "the route times out", status: 504, code: 504, title: reasons.MsgAuditRouteTimeout, notice: "route_timeout", outcome: "timeout"},
		{name: "the route hangs", hang: true, code: 504, title: reasons.MsgAuditRouteTimeout, notice: "route_timeout", outcome: "timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
			route := &auditRoute{status: tc.status, hang: tc.hang, events: []lokiEvent{{at: time.Now().Add(-time.Minute), app: "keycloak", id: "far1"}}}
			if tc.auditor {
				route.admits = []string{bearerOf(auditor), bearerOf(admin)}
			}
			f := newAuditFixture(t, route, func(o *apitest.Options) {
				if tc.hang {
					o.AuditRead.Budget = 50 * time.Millisecond
				}
				if tc.noMint {
					o.AgentTokens = auditMinter{err: errors.New("provider down")}
				}
				o.AuditService = cmp.Or(tc.service, auditService)
			})
			if !tc.noToken {
				keepOffline(t, f, auditor)
				keepOffline(t, f, admin)
			}
			logs.Reset()
			w := f.Do(http.MethodGet, "/api/audit/events", "", f.Session(auditor))
			if w.Code != tc.code {
				t.Fatalf("%d %s, want %d", w.Code, w.Body, tc.code)
			}
			if tc.code == http.StatusOK {
				if p := apitest.Decode[auditAnswer](t, w); p.Source != "platform" || len(p.Items) != 1 || p.Items[0]["id"] != "far1" {
					t.Errorf("%+v, want the platform's event", p)
				}
			} else if got := apitest.Decode[apitest.Problem](t, w).Title; got != reasons.Msg(tc.title) {
				t.Errorf("title %q, want %q", got, reasons.Msg(tc.title))
			}
			p := readAudit(t, f, f.Session(admin, "javo-admins"), url.Values{"limit": {"200"}})
			if want := map[bool]string{true: "platform", false: "tapas"}[tc.auditor]; p.Source != want || p.Notice != tc.notice {
				t.Errorf("the admin got source %q, notice %q, want %q and %q", p.Source, p.Notice, want, tc.notice)
			}
			want := map[string]int64{}
			if tc.outcome != "" {
				want[tc.outcome] = 2 // one for each person
			}
			if got := refusals(t, reader); !reflect.DeepEqual(got, want) {
				t.Errorf("counted %v, want %v", got, want)
			}
			// The route saw each person's own token, and nobody else's.
			for _, b := range route.asked() {
				if b != bearerOf(auditor) && b != bearerOf(admin) {
					t.Errorf("the route got the bearer %q", b)
				}
			}
			if text := logs.String() + w.Body.String(); strings.Contains(text, "model-token") || strings.Contains(text, "MARKER") {
				t.Errorf("a token or the route's answer is passed on: %s", text)
			}
		})
	}
}

// fakeTokens is a broker that answers issued and err, and keeps the request.
type fakeTokens struct {
	issued agenttoken.Issued
	err    error
	got    agenttoken.Request
}

func (b *fakeTokens) Token(_ context.Context, r agenttoken.Request) (agenttoken.Issued, error) {
	b.got = r
	return b.issued, b.err
}

func TestAuditReaderAsksWithTheCallersToken(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		token    string
		err      error
		viaToken bool
		want     error // nil for a page
		asked    bool  // the route
	}{
		{name: "a token", token: "t1", asked: true},
		{name: "a token the route does not admit", token: "t2", want: lokiread.ErrForbidden, asked: true},
		{name: "an empty token", want: agenttoken.ErrUnavailable},
		{name: "sign in again", err: agenttoken.ErrSignInAgain, want: agenttoken.ErrSignInAgain},
		{name: "blocked", err: agenttoken.ErrBlocked, want: agenttoken.ErrBlocked},
		{name: "an API token never gets there", token: "t1", viaToken: true, want: authn.ErrNoSession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			route := &auditRoute{admits: []string{"t1"}, events: []lokiEvent{{at: time.Now().Add(-time.Minute), app: "keycloak", id: "far1"}}}
			srv := httptest.NewServer(route)
			t.Cleanup(srv.Close)
			broker := &fakeTokens{issued: agenttoken.Issued{Token: tc.token}, err: tc.err}
			r := gateway.NewAuditReader(broker, auditService, &lokiread.Client{BaseURL: srv.URL, Window: time.Hour, Budget: time.Second})
			f := apitest.New(t, apitest.Options{People: []apitest.TestPerson{apitest.SignedIn("alice", time.Time{})}})
			who, bearer := f.Session(apitest.AliceID), ""
			if tc.viaToken {
				text, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, token.Token{Name: "laptop", Owner: apitest.AliceID, Scope: token.ScopeReadWrite})
				if err != nil {
					t.Fatal(err)
				}
				who, bearer = nil, text
			}
			f.As(who, bearer, func(ctx context.Context) {
				page, err := r.Events(ctx, lokiread.Query{Limit: 1})
				if tc.want == nil && (err != nil || len(page.Items) != 1) || !errors.Is(err, tc.want) {
					t.Errorf("%d items, %v, want %v", len(page.Items), err, tc.want)
				}
				if err != nil && tc.token != "" && strings.Contains(err.Error(), tc.token) {
					t.Errorf("the error holds the token: %v", err)
				}
			})
			if got := len(route.asked()) > 0; got != tc.asked {
				t.Errorf("the route was asked %v, want %v", got, tc.asked)
			}
			person, kind, service, scope := apitest.AliceID, agenttoken.AgentSession, auditService, token.ScopeReadWrite
			if tc.viaToken { // the broker was not asked
				person, kind, service, scope = "", "", "", ""
			}
			if r := broker.got; r.Person != person || r.Agent.Kind != kind || r.Agent.ID != "" || r.Service != service || r.TokenScope != scope {
				t.Errorf("the broker was asked %+v, want %q, %q, %q and %q", r, person, kind, service, scope)
			}
		})
	}
}

// Names of the platform's events come from the real people and objects.
func TestAuditPlatformNamesFromTheStore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	route := &auditRoute{admits: []string{bearerOf(apitest.AliceID)}}
	f := newAuditFixture(t, route)
	keepOffline(t, f, apitest.AliceID)
	ensure := func(issuer, subject, username string) model.Person {
		p, err := f.People.Ensure(ctx, store.Claims{Issuer: issuer, Subject: subject, Username: username})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	// kim left; somebody new has the username, at the provider and locally.
	gone := ensure(apitest.TestIssuer, "sub-old-kim", "kim")
	goneLocal := ensure(model.LocalIssuer, "dora", "dora")
	f.DeletePerson(gone.Name)
	f.DeletePerson(goneLocal.Name)
	kim, dora := ensure(apitest.TestIssuer, "sub-new-kim", "kim"), ensure(model.LocalIssuer, "dora", "dora")
	gatewaytest.Seed(t, f.Db, []any{gatewaytest.Workspace("lab", kim.Name, "Lab")})
	lab := f.GetWorkspace(kim.Name, "lab").ID

	type m = map[string]any
	for i, tc := range []struct {
		name, app, subject, object string
		wantName, wantObject       any
	}{
		{"a person by subject, in Tapas", "tapas", "sub-new-kim", lab, kim.Name, "lab"},
		{"a person by subject, in another app", "keycloak", "sub-new-kim", lab, kim.Name, nil},
		{"a local account by id, in Tapas", "tapas", dora.ID, "", dora.Name, nil},
		{"that id in another app", "keycloak", dora.ID, "", nil, nil},
		{"an unknown subject", "keycloak", "sub-nobody", "x1", nil, nil},
		{"an old subject whose username someone new has", "tapas", "sub-old-kim", "", nil, nil},
		{"an old local account whose username someone new has", "tapas", goneLocal.ID, "", nil, nil},
		{"a local username is no subject", "tapas", "dora", "", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route.events = []lokiEvent{{at: time.Now().Add(-time.Duration(i+1) * time.Minute), app: tc.app, id: "e1",
				md: map[string]string{"audit_actor_subject": tc.subject, "audit_object_id": tc.object}}}
			if tc.object == "" {
				delete(route.events[0].md, "audit_object_id")
			}
			items := readAudit(t, f, f.Session(apitest.AliceID), nil).Items
			if len(items) != 1 {
				t.Fatalf("%d items, want 1", len(items))
			}
			actor, object := items[0]["actor"].(m), items[0]["object"].(m)
			if actor["subject"] != tc.subject || actor["name"] != tc.wantName || object["name"] != tc.wantObject {
				t.Errorf("actor %v, object %v, want the subject, name %v and object name %v", actor, object, tc.wantName, tc.wantObject)
			}
		})
	}
	// A subject no event can hold is nobody's events, and says nothing of
	// whether the username exists to someone who is not admitted.
	odd := ensure(apitest.TestIssuer, "f:1234:pat@example.com", "pat")
	keepOffline(t, f, apitest.BobID)
	for _, person := range []string{odd.Name, "nobody-00000000"} {
		if got := readAudit(t, f, f.Session(apitest.AliceID), url.Values{"person": {person}}); len(got.Items) != 0 || got.Source != "platform" || got.SearchedTo == nil {
			t.Errorf("person %q: %+v, want an empty page of the platform", person, got)
		}
		w := f.Do(http.MethodGet, "/api/audit/events?person="+person, "", f.Session(apitest.BobID))
		if w.Code != http.StatusForbidden || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgAuditNotAllowed) {
			t.Errorf("person %q, not admitted: %d %s, want the refusal", person, w.Code, w.Body)
		}
	}
	// The person filter asks by the subject they have now.
	route.events = []lokiEvent{
		{at: time.Now().Add(-time.Minute), app: "keycloak", id: "new", md: map[string]string{"audit_actor_subject": "sub-new-kim"}},
		{at: time.Now().Add(-2 * time.Minute), app: "keycloak", id: "old", md: map[string]string{"audit_actor_subject": "sub-old-kim"}},
	}
	for person, want := range map[string]int{kim.Name: 1, "nobody-00000000": 0, "": 2} {
		if got := readAudit(t, f, f.Session(apitest.AliceID), url.Values{"person": {person}}); len(got.Items) != want || got.Source != "platform" {
			t.Errorf("person %q: %d items of %s, want %d of the platform", person, len(got.Items), got.Source, want)
		}
	}
}

// The cursor in the address reaches the oldest event with none skipped or
// repeated, also among many of one nanosecond.
func TestAuditPlatformPagesReachTheOldest(t *testing.T) {
	t.Parallel()
	route := &auditRoute{admits: []string{bearerOf(apitest.AliceID)}}
	now := time.Now()
	want := map[string]int{}
	for i := range 130 {
		at := now.Add(-time.Duration(i) * 24 * time.Hour) // over several windows
		if i >= 20 && i < 90 {
			at = now.Add(-20 * 24 * time.Hour)
		}
		id := fmt.Sprintf("e%03d", i)
		want[id] = 1
		route.events = append(route.events, lokiEvent{at: at, app: []string{"tapas", "keycloak"}[i%2], id: id})
	}
	f := newAuditFixture(t, route)
	keepOffline(t, f, apitest.AliceID)
	c := f.Session(apitest.AliceID)
	for _, limit := range []string{"7", "50", "200"} {
		got, q := map[string]int{}, url.Values{"limit": {limit}}
		for pages := 0; ; pages++ {
			p := readAudit(t, f, c, q)
			for _, it := range p.Items {
				got[it["id"].(string)]++
			}
			if p.SearchedTo == nil || pages > 100 {
				t.Fatalf("limit %s: page %d, searchedTo %v", limit, pages, p.SearchedTo)
			}
			if p.Next == "" {
				break
			}
			q.Set("cursor", p.Next)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("limit %s: listed %d events, want each of %d once: %v", limit, len(got), len(want), got)
		}
	}
}

// The export's figures are the store's, and there with export on only.
func TestAuditPlatformExportFiguresFromTheStore(t *testing.T) {
	t.Parallel()
	for name, on := range map[string]bool{"export on": true, "export off": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newAuditFixture(t, &auditRoute{admits: []string{bearerOf(apitest.AliceID)}}, func(o *apitest.Options) { o.AuditExport = on })
			keepOffline(t, f, apitest.AliceID)
			c := f.Session(apitest.AliceID)
			storetest.Exec(t, f.Db, "DELETE FROM audit_events")
			at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
			for i := range 3 {
				if err := f.Db.Audit().Append(context.Background(), store.AuditEvent{ID: fmt.Sprintf("e%d", i), At: at.Add(time.Duration(i) * time.Second), Actor: "alice", Via: "session", Action: "app.create", ObjectKind: "app", Allowed: true}); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.Db.AuditExport().SetAside(context.Background(), "e0", "400", true); err != nil {
				t.Fatal(err)
			}
			p := readAudit(t, f, c, nil)
			if !on {
				if p.Pending != nil || p.OldestPending != nil || p.SetAside != nil {
					t.Errorf("%+v, want no figures", p)
				}
				return
			}
			if p.Pending == nil || *p.Pending != 2 || p.SetAside == nil || *p.SetAside != 1 || p.OldestPending == nil || !p.OldestPending.Equal(at.Add(time.Second)) {
				t.Errorf("pending %v, oldest %v, set aside %v; want 2, %v and 1", p.Pending, p.OldestPending, p.SetAside, at.Add(time.Second))
			}
		})
	}
}
