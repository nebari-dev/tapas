package audit_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	format "github.com/nebari-dev/javo/internal/audit"
	"github.com/nebari-dev/javo/internal/audit/lokiread"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/audit"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// fakePlatform answers every read with page and err, and keeps the queries.
// Its pages say the route was asked, unless unasked. checkErr is the answer
// to a second read in place of err; read, when set, runs in every read.
type fakePlatform struct {
	page     lokiread.Page
	err      error
	unasked  bool
	checkErr error
	read     func()
	asks     []lokiread.Query
	admitted bool // what Admitted answers, with err
	checks   int  // how often it was asked
}

func (p *fakePlatform) Admitted(context.Context) (bool, error) {
	p.checks++
	return p.admitted, p.err
}

func (p *fakePlatform) Events(_ context.Context, q lokiread.Query) (lokiread.Page, error) {
	p.asks = append(p.asks, q)
	if p.read != nil {
		p.read()
	}
	if len(p.asks) > 1 && p.checkErr != nil {
		return lokiread.Page{}, p.checkErr
	}
	page := p.page
	page.Asked = !p.unasked
	return page, p.err
}

// fakeNames knows the person ada, whose subject is sub-ada, the local
// account dora, whose id is id-dora, odd, whose subject no event can hold,
// blank, who has an empty one, and the app a1. broken fails every
// lookup that can answer a failure.
type fakeNames struct {
	broken bool
	asked  *[]string
}

func (n fakeNames) note(what string) {
	if n.asked != nil {
		*n.asked = append(*n.asked, what)
	}
}

func (n fakeNames) Person(_ context.Context, app, subject string) (string, bool, error) {
	n.note("person " + app + " " + subject)
	switch {
	case n.broken:
		return "", false, errors.New("database is down")
	case subject == "sub-ada", subject == "sub-ada-2":
		return "ada", true, nil
	case subject == "id-dora" && app == audit.App:
		return "dora", true, nil
	}
	return "", false, nil
}

func (n fakeNames) FindSubject(_ context.Context, person string) (string, bool, error) {
	if n.broken {
		return "", false, errors.New("database is down")
	}
	s, ok := map[string]string{"ada": "sub-ada", "dora": "id-dora", "odd": "f:1234:odd@example.com", "blank": ""}[person]
	return s, ok, nil
}

func (n fakeNames) Subject(ctx context.Context, person string) (string, bool) {
	s, ok, _ := n.FindSubject(ctx, person)
	return s, ok
}

func (n fakeNames) Object(_ context.Context, kind, id string) (string, bool) {
	n.note("object " + kind + " " + id)
	return "lab", kind == "app" && id == "a1"
}

// platformFixture is the audit routes over a fake platform, with real
// sessions, API tokens and local events. refused holds what was counted.
type platformFixture struct {
	fixture
	api      *audit.API
	platform *fakePlatform
	refused  []string
}

func newPlatformFixture(t *testing.T) *platformFixture {
	t.Helper()
	f := &platformFixture{fixture: newFixture(t, true), platform: &fakePlatform{}}
	var roles config.Roles
	roles.PlatformAdmin.Groups = []string{"javo-admins"}
	f.api = &audit.API{
		Enabled: true, Roles: roles, Rows: f.Db.Audit(), Platform: f.platform, Names: fakeNames{},
		Refused: func(_ context.Context, outcome string) { f.refused = append(f.refused, outcome) },
	}
	return f
}

// ask sends query as the browser session c or, when it is not "", with the
// API token bearer.
func (f *platformFixture) ask(c *http.Cookie, bearer, query string) *httptest.ResponseRecorder {
	f.T.Helper()
	mux := http.NewServeMux()
	f.api.Register(humago.New(mux, huma.DefaultConfig("test", "v1")))
	w := httptest.NewRecorder()
	f.As(c, bearer, func(ctx context.Context) {
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, eventsRoute+"?"+query, nil).WithContext(ctx))
	})
	return w
}

// platformPage is the answer with what only a read of the platform gives.
type platformPage struct {
	page
	SearchedTo    *time.Time `json:"searchedTo"`
	Notice        string     `json:"notice"`
	Pending       *int64     `json:"pending"`
	OldestPending *time.Time `json:"oldestPending"`
	SetAside      *int64     `json:"setAside"`
}

func answered(t *testing.T, w *httptest.ResponseRecorder) platformPage {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s, want a page", w.Code, w.Body)
	}
	return apitest.Decode[platformPage](t, w)
}

// stored is an event of app as the audit store holds it.
func stored(app, id string, at time.Time, change ...func(*lokiread.Item)) lokiread.Item {
	it := lokiread.Item{Event: format.Event{Version: 1, ID: id, Time: at, App: app, Action: "app.create", Result: "allowed",
		ActorKind: "person", ViaKind: "session", ObjectKind: "app"}, Body: id}
	for _, c := range change {
		c(&it)
	}
	return it
}

// captureLogs makes the default logger write to the answer for the test,
// which must not be parallel.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &logs
}

// Who gets what, by what the route or the broker answers. Not parallel: it
// captures the default logger.
func TestAuditPlatformReadByCallerAndAnswer(t *testing.T) {
	logs := captureLogs(t)
	const secret = "MARKER"
	type want struct {
		status int
		code   reasons.MessageCode
		source string
		asked  bool
	}
	ok := want{status: 200, source: "platform", asked: true}
	local := want{status: 200, source: "tapas"}
	refused := func(status int, code reasons.MessageCode) want { return want{status: status, code: code} }
	notAllowed := refused(403, reasons.MsgAuditNotAllowed)
	sessionOnly := refused(403, reasons.MsgAuditPlatformSessionOnly)

	callers := []string{"admin session", "member session", "admin token", "read-write token"}
	// The answer when the route answers, or is not asked at all.
	for scope, wants := range map[string][]want{
		"":         {ok, ok, local, notAllowed},
		"platform": {ok, ok, sessionOnly, sessionOnly},
		"tapas":    {local, notAllowed, local, notAllowed},
	} {
		for i, w := range wants {
			t.Run(fmt.Sprintf("%s, scope %q, the route answers", callers[i], scope), func(t *testing.T) {
				checkPlatformRead(t, logs, callers[i], scope, nil, w.status, w.code, w.source, "", w.asked, "", "")
			})
		}
	}
	for _, tc := range []struct {
		name                    string
		err                     error
		status                  int
		code                    reasons.MessageCode
		notice, outcome, logged string
	}{
		{"the route refuses the person", lokiread.ErrForbidden, 403, reasons.MsgAuditNotAllowed, "not_auditor", "forbidden", ""},
		{"the broker has no token", agenttoken.ErrSignInAgain, 403, reasons.MsgAuditSignInAgain, "sign_in_again", "sign_in_again", ""},
		{"the route does not answer in time", lokiread.ErrTimeout, 504, reasons.MsgAuditRouteTimeout, "route_timeout", "timeout", lokiread.ErrTimeout.Error()},
		{"the route fails", lokiread.ErrUnavailable, 502, reasons.MsgAuditRouteFailed, "route_unavailable", "unavailable", lokiread.ErrUnavailable.Error()},
		{"the route refuses the token", lokiread.ErrUnauthorized, 502, reasons.MsgAuditRouteFailed, "route_unavailable", "unavailable", lokiread.ErrUnauthorized.Error()},
		{"the broker is off", agenttoken.ErrOff, 502, reasons.MsgAuditRouteFailed, "route_unavailable", "unavailable", agenttoken.ErrOff.Error()},
		{"the broker does not list the service", agenttoken.ErrServiceNotListed, 502, reasons.MsgAuditRouteFailed, "route_unavailable", "unavailable", agenttoken.ErrServiceNotListed.Error()},
		{"the person is blocked", agenttoken.ErrBlocked, 502, reasons.MsgAuditRouteFailed, "route_unavailable", "unavailable", agenttoken.ErrBlocked.Error()},
		{"the scope is too low", agenttoken.ErrScopeTooLow, 502, reasons.MsgAuditRouteFailed, "route_unavailable", "unavailable", agenttoken.ErrScopeTooLow.Error()},
		{"the broker cannot mint", agenttoken.ErrUnavailable, 502, reasons.MsgAuditRouteFailed, "route_unavailable", "unavailable", agenttoken.ErrUnavailable.Error()},
		{"an error nobody named", errors.New("x"), 502, reasons.MsgAuditRouteFailed, "route_unavailable", "unavailable", "the read failed"},
	} {
		err := fmt.Errorf("%s: %w", secret, tc.err)
		t.Run("admin session, scope absent, "+tc.name, func(t *testing.T) {
			checkPlatformRead(t, logs, "admin session", "", err, 200, "", "tapas", tc.notice, true, tc.outcome, tc.logged)
		})
		for _, as := range [][2]string{{"admin session", "platform"}, {"member session", ""}, {"member session", "platform"}} {
			t.Run(fmt.Sprintf("%s, scope %q, %s", as[0], as[1], tc.name), func(t *testing.T) {
				checkPlatformRead(t, logs, as[0], as[1], err, tc.status, tc.code, "", "", true, tc.outcome, tc.logged)
			})
		}
	}
}

// checkPlatformRead asks as caller for scope while the platform answers err,
// and checks the answer, what was counted and what was logged.
func checkPlatformRead(t *testing.T, logs *bytes.Buffer, caller, scope string, err error,
	status int, code reasons.MessageCode, source, notice string, asked bool, refused, logged string) {
	t.Helper()
	f := newPlatformFixture(t)
	f.append(store.AuditEvent{ID: "local1", At: t0, Actor: "ada", Via: "session", Action: "app.create", ObjectKind: "app", Allowed: true})
	f.platform.page = lokiread.Page{Items: []lokiread.Item{stored("keycloak", "far1", t0)}, SearchedTo: t0}
	f.platform.err = err
	var cookie *http.Cookie
	var bearer string
	carol := f.person(apitest.TestIssuer, "sub-carol", "carol", "javo-admins")
	switch caller {
	case "admin session":
		cookie = f.admin
	case "member session":
		cookie = f.Session(apitest.AliceID)
	default:
		scope := token.ScopeAdmin
		if caller == "read-write token" {
			scope = token.ScopeReadWrite
		}
		text, _, err := f.Tokens.Create(ctx, model.Actor{System: model.SystemController}, token.Token{Name: "laptop", Owner: carol.Name, Scope: scope})
		if err != nil {
			t.Fatal(err)
		}
		bearer = text
	}
	logs.Reset()
	w := f.ask(cookie, bearer, "scope="+scope)
	if status != http.StatusOK {
		wantProblem(t, w, status, code)
	} else {
		p := answered(t, w)
		id := map[string]string{"platform": "far1", "tapas": "local1"}[source]
		if p.Source != source || p.Notice != notice || !slices.Contains(p.ids(), id) {
			t.Errorf("source %q, notice %q, ids %v; want %q, %q and %s", p.Source, p.Notice, p.ids(), source, notice, id)
		}
	}
	if got := len(f.platform.asks) > 0; got != asked {
		t.Errorf("the platform was asked %v, want %v", got, asked)
	}
	var counted []string
	if refused != "" {
		counted = []string{refused}
	}
	if !slices.Equal(f.refused, counted) {
		t.Errorf("counted %v, want %v", f.refused, counted)
	}
	if n := strings.Count(logs.String(), "audit.read_failed"); (n == 1) != (logged != "") || n > 1 {
		t.Errorf("audit.read_failed logged %d times, want it: %v", n, logged != "")
	}
	if logged != "" && (!strings.Contains(logs.String(), "outcome="+refused) || !strings.Contains(logs.String(), logged)) {
		t.Errorf("the log lacks the outcome %q or the cause %q: %s", refused, logged, logs)
	}
	if strings.Contains(logs.String()+w.Body.String(), "MARKER") {
		t.Errorf("the error's own text is passed on\nanswer: %s\nlogs: %s", w.Body, logs)
	}
}

func TestAuditPlatformGate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, query string
		off, member bool
		status      int
		code        reasons.MessageCode
	}{
		{"page off", "", true, false, 404, reasons.MsgAuditPageOff},
		{"page off, scope platform", "scope=platform", true, false, 404, reasons.MsgAuditPageOff},
		{"page off, a bad query", "limit=x&cursor=!", true, true, 404, reasons.MsgAuditPageOff},
		{"a query that cannot be read whole", "person=%zz", false, true, 422, reasons.MsgAuditQueryInvalid},
		{"a member asks for Tapas's own with a bad query", "scope=tapas&person=%zz", false, true, 403, reasons.MsgAuditNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newPlatformFixture(t)
			f.api.Enabled = !tc.off
			c := f.admin
			if tc.member {
				c = f.Session(apitest.AliceID)
			}
			wantProblem(t, f.ask(c, "", tc.query), tc.status, tc.code)
			if len(f.platform.asks) != 0 || len(f.refused) != 0 {
				t.Errorf("asked %v, counted %v, want neither", f.platform.asks, f.refused)
			}
		})
	}
}

// What the route is asked for, by the query.
func TestAuditPlatformQuery(t *testing.T) {
	t.Parallel()
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		name, query string
		want        lokiread.Query
	}{
		{"nothing", "", lokiread.Query{Limit: 50}},
		{"every filter", "app=keycloak&action=plan.applied&subject=sub-x&objectKind=app&objectId=a1&result=refused&limit=7",
			lokiread.Query{App: "keycloak", Action: "plan.applied", ActorSubject: "sub-x", ObjectKind: "app", ObjectID: "a1", Result: "refused", Limit: 7}},
		{"a person is asked for by subject", "person=ada", lokiread.Query{ActorSubject: "sub-ada", Limit: 50}},
		{"a local account by its id", "person=dora", lokiread.Query{ActorSubject: "id-dora", Limit: 50}},
		{"a person and their subject", "person=ada&subject=sub-ada", lokiread.Query{ActorSubject: "sub-ada", Limit: 50}},
		{"a person and another subject of theirs", "person=ada&subject=sub-ada-2", lokiread.Query{ActorSubject: "sub-ada-2", Limit: 50}},
		{"a range", "from=2026-12-01T08:00:00Z&to=2026-12-02T08:00:00%2B02:00",
			lokiread.Query{From: at("2026-12-01T08:00:00Z"), To: at("2026-12-02T08:00:00+02:00"), Limit: 50}},
		{"a to before 1970 is not left out", "to=0001-01-01T00:00:00Z", lokiread.Query{To: time.Unix(0, 0), Limit: 50}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newPlatformFixture(t)
			f.platform.page.Items = []lokiread.Item{stored("tapas", "e1", t0)}
			answered(t, f.ask(f.admin, "", tc.query))
			if len(f.platform.asks) != 1 {
				t.Fatalf("asked %d times, want once", len(f.platform.asks))
			}
			got := f.platform.asks[0]
			if !got.From.Equal(tc.want.From) || !got.To.Equal(tc.want.To) {
				t.Errorf("from %v to %v, want %v and %v", got.From, got.To, tc.want.From, tc.want.To)
			}
			got.From, got.To, tc.want.From, tc.want.To = time.Time{}, time.Time{}, time.Time{}, time.Time{}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("asked %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A name nobody has, and a person and a subject that are two people, find
// nothing; the route is still asked whether it admits the caller, and never
// for everyone's events as if there were no filter.
func TestAuditPlatformPersonNobodyHas(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"person=nobody", "person=odd", "person=blank", "person=nobody&from=2026-12-01T10:00:00%2B02:00", "person=ada&subject=id-dora", "person=nobody&subject=sub-ada", "person=dora&subject=id-dora&app=keycloak"} {
		for _, tc := range []struct {
			name   string
			err    error
			status int
		}{
			{"admitted", nil, 200},
			{"not admitted", lokiread.ErrForbidden, 403},
			{"the route fails", lokiread.ErrUnavailable, 502},
		} {
			t.Run(query+", "+tc.name, func(t *testing.T) {
				t.Parallel()
				f := newPlatformFixture(t)
				f.platform.page.Items = []lokiread.Item{stored("tapas", "not-theirs", t0)}
				f.platform.err = tc.err
				w := f.ask(f.Session(apitest.AliceID), "", query)
				if w.Code != tc.status {
					t.Fatalf("%d %s, want %d", w.Code, w.Body, tc.status)
				}
				if tc.err == nil {
					// As for a person who has no events: how far back the read goes.
					oldest := time.Now().Add(-8784 * time.Hour)
					if strings.Contains(query, "from=") {
						oldest = t0
					}
					p := answered(t, w)
					if p.Source != "platform" || len(p.Items) != 0 || p.Next != "" || p.SearchedTo == nil || p.SearchedTo.Sub(oldest).Abs() > time.Minute {
						t.Errorf("%+v, want an empty page of the platform, searched to %v", p, oldest)
					}
				}
				if len(f.platform.asks) != 1 || f.platform.asks[0].Limit != 1 || f.platform.asks[0].To.Sub(f.platform.asks[0].From) != time.Second {
					t.Errorf("asked %+v, want one check over a second", f.platform.asks)
				}
			})
		}
	}
}

// Client.Events answers a range with nothing in it without asking the
// route, so an empty page alone does not say the caller is admitted.
func TestAuditPlatformEmptyPageAsksWhetherTheCallerIsAdmitted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		page     lokiread.Page
		unasked  bool
		checkErr error // what a second read would answer
		status   int
		asks     int
	}{
		{"nothing, the route not asked", lokiread.Page{SearchedTo: t0}, true, nil, 200, 2},
		{"nothing, the route not asked, and not admitted", lokiread.Page{SearchedTo: t0}, true, lokiread.ErrForbidden, 403, 2},
		{"a finished search that found nothing stays an answer", lokiread.Page{SearchedTo: t0}, false, lokiread.ErrTimeout, 200, 1},
		{"nothing yet", lokiread.Page{SearchedTo: t0, Next: &lokiread.Cursor{At: t0}}, false, lokiread.ErrTimeout, 200, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newPlatformFixture(t)
			f.platform.page, f.platform.unasked, f.platform.checkErr = tc.page, tc.unasked, tc.checkErr
			w := f.ask(f.admin, "", "scope=platform")
			if w.Code != tc.status {
				t.Fatalf("%d %s, want %d", w.Code, w.Body, tc.status)
			}
			if tc.status == http.StatusOK {
				p := answered(t, w)
				if len(p.Items) != 0 || p.Items == nil || p.SearchedTo == nil || !p.SearchedTo.Equal(t0) || (p.Next != "") != (tc.page.Next != nil) {
					t.Errorf("%+v, want no items, searchedTo %v, and next only when there is more", p, t0)
				}
			}
			if len(f.platform.asks) != tc.asks {
				t.Errorf("asked %d times, want %d", len(f.platform.asks), tc.asks)
			}
		})
	}
}

func TestAuditPlatformFailedPersonLookupIsNotNobody(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"person=ada", "person=ada&subject=sub-ada"} {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			f := newPlatformFixture(t)
			f.api.Names = fakeNames{broken: true}
			wantProblem(t, f.ask(f.admin, "", query), http.StatusInternalServerError, reasons.MsgServerError)
			if len(f.platform.asks) != 0 {
				t.Errorf("asked %+v, want nothing", f.platform.asks)
			}
		})
	}
}

// Not parallel: it captures the default logger.
func TestAuditPlatformRefusesABadFilterBeforeAsking(t *testing.T) {
	logs := captureLogs(t)
	f := newPlatformFixture(t)
	const marker = "MARKER"
	for _, tc := range []struct {
		name, filter, value string
		code                reasons.MessageCode
	}{
		{"app is no DNS label: a capital", "app", marker, reasons.MsgAuditFilterInvalid},
		{"app is no DNS label: a dot", "app", "a.b", reasons.MsgAuditFilterInvalid},
		{"app is no DNS label: a hyphen at the end", "app", "a-", reasons.MsgAuditFilterInvalid},
		{"app is no DNS label: too long", "app", strings.Repeat("a", 64), reasons.MsgAuditFilterInvalid},
		{"action", "action", marker, reasons.MsgAuditFilterInvalid},
		{"subject", "subject", marker + `"} | x`, reasons.MsgAuditFilterInvalid},
		{"objectKind", "objectKind", marker, reasons.MsgAuditFilterInvalid},
		{"objectId", "objectId", marker + "`", reasons.MsgAuditFilterInvalid},
		{"person", "person", marker + "{", reasons.MsgAuditFilterInvalid},
		{"cursor", "cursor", marker + "!", reasons.MsgAuditCursorInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs.Reset()
			want := reasons.Msg(tc.code)
			if tc.code == reasons.MsgAuditFilterInvalid {
				want = reasons.Msg(tc.code, tc.filter)
			}
			w := f.ask(f.admin, "", url.Values{tc.filter: {tc.value}}.Encode())
			wantProblemTitle(t, w, http.StatusUnprocessableEntity, want)
			if strings.Contains(w.Body.String()+logs.String(), marker) {
				t.Errorf("the value is repeated\nanswer: %s\nlogs: %s", w.Body, logs)
			}
		})
	}
	if len(f.platform.asks) != 0 || len(f.refused) != 0 {
		t.Errorf("asked %v, counted %v, want neither", f.platform.asks, f.refused)
	}
}

// A cursor continues where it was made, and nowhere else.
func TestAuditPlatformCursor(t *testing.T) {
	t.Parallel()
	f := newPlatformFixture(t)
	for i := range 3 {
		f.append(store.AuditEvent{ID: fmt.Sprintf("local%d", i), At: t0.Add(time.Duration(i) * time.Second), Actor: "ada", Via: "session", Action: "app.create", ObjectKind: "app", Allowed: true})
	}
	place := &lokiread.Cursor{At: t0.Add(time.Nanosecond), Seen: []string{"AAAAAAAAAAAAAAAA", "b-_0123456789abc"}}
	f.platform.page = lokiread.Page{Items: []lokiread.Item{stored("keycloak", "far1", t0)}, Next: place, SearchedTo: t0}
	far := answered(t, f.ask(f.admin, "", "limit=1")).Next
	near := answered(t, f.ask(f.admin, "", "limit=1&scope=tapas")).Next
	if far == "" || near == "" {
		t.Fatalf("cursors %q and %q, want both", far, near)
	}
	text, _, err := f.Tokens.Create(ctx, model.Actor{System: model.SystemController},
		token.Token{Name: "laptop", Owner: f.person(apitest.TestIssuer, "sub-carol", "carol", "javo-admins").Name, Scope: token.ScopeAdmin})
	if err != nil {
		t.Fatal(err)
	}
	member := f.Session(apitest.AliceID)
	for _, tc := range []struct {
		name           string
		cookie         *http.Cookie // nil: the admin's API token
		scope, cursor  string
		err            error
		off            bool // no route is configured
		status         int
		code           reasons.MessageCode
		source, notice string
		asks           int
	}{
		{name: "platform goes on at the route", cookie: f.admin, cursor: far, status: 200, source: "platform", asks: 1},
		{name: "platform, for a member", cookie: member, cursor: far, status: 200, source: "platform", asks: 1},
		{name: "platform, with its scope", cookie: f.admin, scope: "platform", cursor: far, status: 200, source: "platform", asks: 1},
		{name: "platform never falls back: refused", cookie: f.admin, cursor: far, err: lokiread.ErrForbidden, status: 403, code: reasons.MsgAuditNotAllowed, asks: 1},
		{name: "platform never falls back: no token", cookie: f.admin, cursor: far, err: agenttoken.ErrSignInAgain, status: 403, code: reasons.MsgAuditSignInAgain, asks: 1},
		{name: "platform never falls back: timeout", cookie: f.admin, cursor: far, err: lokiread.ErrTimeout, status: 504, code: reasons.MsgAuditRouteTimeout, asks: 1},
		{name: "platform never falls back: failed", cookie: f.admin, cursor: far, err: lokiread.ErrUnavailable, status: 502, code: reasons.MsgAuditRouteFailed, asks: 1},
		{name: "platform with an API token", cursor: far, status: 403, code: reasons.MsgAuditPlatformSessionOnly},
		{name: "platform with no route any more", cookie: f.admin, cursor: far, off: true, status: 422, code: reasons.MsgAuditCursorInvalid},
		{name: "platform against scope tapas", cookie: f.admin, scope: "tapas", cursor: far, status: 422, code: reasons.MsgAuditCursorInvalid},
		{name: "tapas goes on locally, asking nothing", cookie: f.admin, cursor: near, status: 200, source: "tapas"},
		{name: "tapas with an API token", cursor: near, status: 200, source: "tapas"},
		{name: "tapas, for a member", cookie: member, cursor: near, status: 403, code: reasons.MsgAuditNotAllowed},
		{name: "tapas against scope platform", cookie: f.admin, scope: "platform", cursor: near, status: 422, code: reasons.MsgAuditCursorInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.platform.asks, f.platform.err = nil, tc.err
			f.api.Platform = f.platform
			if tc.off {
				f.api.Platform = nil
			}
			bearer := ""
			if tc.cookie == nil {
				bearer = text
			}
			w := f.ask(tc.cookie, bearer, url.Values{"scope": {tc.scope}, "cursor": {tc.cursor}}.Encode())
			if tc.status != http.StatusOK {
				wantProblem(t, w, tc.status, tc.code)
			} else if p := answered(t, w); p.Source != tc.source || p.Notice != tc.notice {
				t.Errorf("source %q, notice %q, want %q and %q", p.Source, p.Notice, tc.source, tc.notice)
			}
			if len(f.platform.asks) != tc.asks {
				t.Fatalf("asked %d times, want %d", len(f.platform.asks), tc.asks)
			}
			if tc.asks > 0 {
				if got := f.platform.asks[0].Before; got == nil || !got.At.Equal(place.At) || !slices.Equal(got.Seen, place.Seen) {
					t.Errorf("continued from %+v, want %+v", got, place)
				}
			}
		})
	}
}

// Tapas's own export figures come with the platform's events only.
func TestAuditPlatformExportFigures(t *testing.T) {
	logs := captureLogs(t)
	num := func(n int64) *int64 { return &n }
	for _, tc := range []struct {
		name           string
		waiting        func(context.Context) (format.Stats, error)
		scope          string
		pending, aside *int64
		oldest         *time.Time
		failed         bool
	}{
		{"waiting rows", func(context.Context) (format.Stats, error) {
			return format.Stats{Rows: 3, Oldest: t0, SetAside: 2}, nil
		}, "platform", num(3), num(2), &t0, false},
		{"none waits", func(context.Context) (format.Stats, error) { return format.Stats{}, nil }, "platform", num(0), num(0), nil, false},
		{"export is off", nil, "platform", nil, nil, nil, false},
		{"the figures cannot be read", func(context.Context) (format.Stats, error) {
			return format.Stats{}, errors.New("database is down")
		}, "platform", nil, nil, nil, true},
		{"Tapas's own events", func(context.Context) (format.Stats, error) {
			return format.Stats{Rows: 3, Oldest: t0, SetAside: 2}, nil
		}, "tapas", nil, nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlatformFixture(t)
			f.api.Waiting = tc.waiting
			f.platform.page.Items = []lokiread.Item{stored("tapas", "e1", t0)}
			logs.Reset()
			p := answered(t, f.ask(f.admin, "", "scope="+tc.scope))
			if !reflect.DeepEqual(p.Pending, tc.pending) || !reflect.DeepEqual(p.SetAside, tc.aside) ||
				(p.OldestPending == nil) != (tc.oldest == nil) || tc.oldest != nil && !p.OldestPending.Equal(*tc.oldest) {
				t.Errorf("pending %v, oldest %v, set aside %v", p.Pending, p.OldestPending, p.SetAside)
			}
			if got := strings.Contains(logs.String(), "audit.export_figures_failed"); got != tc.failed {
				t.Errorf("logged %v, want %v: %s", got, tc.failed, logs)
			}
		})
	}
}

func TestAuditPlatformItems(t *testing.T) {
	t.Parallel()
	n := int64(0)
	type m = map[string]any
	for _, tc := range []struct {
		name string
		item lokiread.Item
		want m // without id, at, app, action, result and via, which every item has
	}{
		{"a person of another app", stored("keycloak", "e1", t0, func(i *lokiread.Item) {
			i.ActorSubject, i.ObjectKind, i.ObjectID, i.ObjectOwner, i.SourceIP = "sub-ada", "client", "a1", "sub-ada-2", "192.0.2.1"
		}), m{"actor": m{"kind": "person", "subject": "sub-ada", "name": "ada"}, "sourceIp": "192.0.2.1",
			"object": m{"kind": "client", "id": "a1", "ownerSubject": "sub-ada-2", "ownerName": "ada"}}},
		{"another app's object is not looked up among Tapas's", stored("other", "e1", t0, func(i *lokiread.Item) { i.ObjectID = "a1" }),
			m{"actor": m{"kind": "person"}, "object": m{"kind": "app", "id": "a1"}}},
		{"Tapas's own object", stored("tapas", "e1", t0, func(i *lokiread.Item) { i.ObjectID = "a1" }),
			m{"actor": m{"kind": "person"}, "object": m{"kind": "app", "id": "a1", "name": "lab"}}},
		{"a local account in Tapas", stored("tapas", "e1", t0, func(i *lokiread.Item) { i.ActorSubject = "id-dora" }),
			m{"actor": m{"kind": "person", "subject": "id-dora", "name": "dora"}, "object": m{"kind": "app"}}},
		{"the same id in another app", stored("keycloak", "e1", t0, func(i *lokiread.Item) { i.ActorSubject = "id-dora" }),
			m{"actor": m{"kind": "person", "subject": "id-dora"}, "object": m{"kind": "app"}}},
		{"a subject nobody has", stored("tapas", "e1", t0, func(i *lokiread.Item) { i.ActorSubject = "sub-gone" }),
			m{"actor": m{"kind": "person", "subject": "sub-gone"}, "object": m{"kind": "app"}}},
		{"a trusted agent", stored("tapas", "e1", t0, func(i *lokiread.Item) { i.ActorKind, i.ActorSubject, i.ViaKind = "app", "a1", "trusted" }),
			m{"actor": m{"kind": "app", "subject": "a1", "name": "lab"}, "object": m{"kind": "app"}}},
		{"a system component", stored("tapas", "e1", t0, func(i *lokiread.Item) { i.ActorKind, i.ActorComponent, i.ViaKind = "system", "gateway", "system" }),
			m{"actor": m{"kind": "system", "component": "gateway"}, "object": m{"kind": "app"}}},
		{"the rest of the fields, and a conflict", stored("tapas", "e1", t0, func(i *lokiread.Item) {
			i.Conflict, i.Outcome, i.Operation, i.Count, i.Bytes, i.ViaKind, i.ViaTokenID = true, "ok", "notion-search", &n, &n, "token", "tok1"
		}), m{"conflict": true, "outcome": "ok", "operation": "notion-search", "count": 0.0, "bytes": 0.0,
			"actor": m{"kind": "person"}, "object": m{"kind": "app"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newPlatformFixture(t)
			f.platform.page.Items = []lokiread.Item{tc.item}
			via := m{"kind": tc.item.ViaKind}
			if tc.item.ViaTokenID != "" {
				via["tokenId"] = tc.item.ViaTokenID
			}
			tc.want["id"], tc.want["at"], tc.want["app"], tc.want["action"], tc.want["result"], tc.want["via"] =
				"e1", t0.Format(time.RFC3339), tc.item.App, "app.create", "allowed", via
			if got := answered(t, f.ask(f.admin, "", "")).Items; len(got) != 1 || !reflect.DeepEqual(got[0], tc.want) {
				t.Errorf("items %v\nwant [%v]", got, tc.want)
			}
		})
	}
}

// Each person and object is looked up once a page, also when a lookup fails.
func TestAuditPlatformItemsAskOnce(t *testing.T) {
	logs := captureLogs(t)
	for name, broken := range map[string]bool{"found": false, "lookups fail": true} {
		t.Run(name, func(t *testing.T) {
			f := newPlatformFixture(t)
			var asked []string
			f.api.Names = fakeNames{broken: broken, asked: &asked}
			for i := range 200 {
				f.platform.page.Items = append(f.platform.page.Items, stored("tapas", fmt.Sprintf("e%d", i), t0, func(it *lokiread.Item) {
					it.ActorSubject, it.ObjectOwner, it.ObjectID = "sub-ada", "sub-ada", "a1"
				}))
			}
			logs.Reset()
			p := answered(t, f.ask(f.admin, "", ""))
			slices.Sort(asked)
			if want := []string{"object app a1", "person tapas sub-ada"}; !slices.Equal(asked, want) || len(p.Items) != 200 {
				t.Errorf("asked %v for %d items, want %v", asked, len(p.Items), want)
			}
			if n := strings.Count(logs.String(), "audit.name_lookup_failed"); n != map[bool]int{true: 1}[broken] || strings.Contains(logs.String(), "sub-ada") {
				t.Errorf("a failed lookup is logged %d times, or with the subject: %s", n, logs)
			}
		})
	}
}

// Someone who left while the route was asked is no failure of the route.
func TestAuditPlatformCallerWhoWentAway(t *testing.T) {
	logs := captureLogs(t)
	f := newPlatformFixture(t)
	mux := http.NewServeMux()
	f.api.Register(humago.New(mux, huma.DefaultConfig("test", "v1")))
	for name, err := range map[string]error{"the client says so": context.Canceled, "the broker says it is unavailable": agenttoken.ErrUnavailable} {
		t.Run(name, func(t *testing.T) {
			logs.Reset()
			f.platform.err = fmt.Errorf("lokiread: %w", err)
			w := httptest.NewRecorder()
			f.As(f.admin, "", func(ctx context.Context) {
				gone, cancel := context.WithCancel(ctx)
				cancel()
				mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, eventsRoute, nil).WithContext(gone))
			})
			if len(f.refused) != 0 || strings.Contains(logs.String(), "audit.") {
				t.Errorf("counted %v, logged %s; want neither", f.refused, logs)
			}
			if w.Code == http.StatusOK {
				t.Errorf("answered a page: %s", w.Body)
			}
		})
	}
}

// goneNames and goneRows fail as a database does once the caller has gone.
type goneNames struct{ fakeNames }

func (goneNames) FindSubject(ctx context.Context, _ string) (string, bool, error) {
	return "", false, ctx.Err()
}

func (goneNames) Person(ctx context.Context, _, _ string) (string, bool, error) {
	return "", false, ctx.Err()
}

type goneRows struct{}

func (goneRows) Page(ctx context.Context, _ store.AuditFilter, _ store.AuditCursor, _ int) ([]store.AuditEvent, error) {
	return nil, ctx.Err()
}

// Wherever in the request the caller goes away, nothing is a failure.
func TestAuditCallerWhoWentAwayIsNoFailureAnywhere(t *testing.T) {
	logs := captureLogs(t)
	for _, tc := range []struct {
		name, query string
		later       bool // the caller goes once the route has answered
	}{
		{"the person lookup", "person=ada", false},
		{"the person and subject lookup", "person=ada&subject=sub-ada", false},
		{"the names and the export figures", "", true},
		{"Tapas's own events", "scope=tapas", false},
		{"the subject lookup of Tapas's own events", "scope=tapas&subject=sub-ada", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlatformFixture(t)
			f.api.Names, f.api.Rows = goneNames{}, goneRows{}
			f.api.Waiting = func(ctx context.Context) (format.Stats, error) { return format.Stats{}, ctx.Err() }
			f.platform.page.Items = []lokiread.Item{stored("keycloak", "e1", t0, func(i *lokiread.Item) { i.ActorSubject = "sub-ada" })}
			mux := http.NewServeMux()
			f.api.Register(humago.New(mux, huma.DefaultConfig("test", "v1")))
			logs.Reset()
			f.As(f.admin, "", func(ctx context.Context) {
				gone, cancel := context.WithCancel(ctx)
				defer cancel()
				if f.platform.read = cancel; !tc.later {
					cancel()
				}
				mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, eventsRoute+"?"+tc.query, nil).WithContext(gone))
			})
			if len(f.refused) != 0 || logs.Len() != 0 {
				t.Errorf("counted %v, logged %s; want neither", f.refused, logs)
			}
		})
	}
}

// With no route the answer has no field it did not have.
func TestAuditEventsWithNoRouteAnswerAsBefore(t *testing.T) {
	t.Parallel()
	f := newPlatformFixture(t)
	f.api.Platform = nil
	f.append(store.AuditEvent{ID: "local1", At: t0, Actor: "ada", Via: "session", Action: "app.create", ObjectKind: "app", Allowed: true})
	w := f.ask(f.admin, "", "to=2026-12-01T09:00:00Z")
	answered(t, w)
	want := `"items":[{"id":"local1","at":"2026-12-01T08:00:00Z","app":"tapas","action":"app.create","result":"allowed","actor":{"kind":"person","subject":"sub-ada","name":"ada"},"via":{"kind":"session"},"object":{"kind":"app"}}],"source":"tapas"}`
	if !strings.HasSuffix(strings.TrimSpace(w.Body.String()), want) {
		t.Errorf("answer %s\nwant it to end %s", w.Body, want)
	}
	wantProblem(t, f.ask(f.admin, "", "scope=platform"), http.StatusForbidden, reasons.MsgAuditNotAllowed)
}
