package gateway_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/nebari-dev/javo/internal/audit/lokiread"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/audit"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/model"
)

// tokensFunc is a broker.
type tokensFunc func(ctx context.Context, person string) (string, error)

func (b tokensFunc) Token(ctx context.Context, r agenttoken.Request) (agenttoken.Issued, error) {
	text, err := b(ctx, r.Person)
	return agenttoken.Issued{Token: text}, err
}

// sessionContexts is the context of a request from each person's browser
// session, and of one with an API token of the first person.
func sessionContexts(t *testing.T, people ...string) (sessions []context.Context, apiToken context.Context) {
	t.Helper()
	var signedIn []apitest.TestPerson
	for _, p := range people {
		signedIn = append(signedIn, apitest.SignedIn(p, time.Time{}))
	}
	f := apitest.New(t, apitest.Options{People: signedIn})
	for _, p := range people {
		f.As(f.Session(apitest.PersonID(p)), "", func(ctx context.Context) { sessions = append(sessions, ctx) })
	}
	text, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController},
		token.Token{Name: "laptop", Owner: apitest.PersonID(people[0]), Scope: token.ScopeReadWrite})
	if err != nil {
		t.Fatal(err)
	}
	f.As(nil, text, func(ctx context.Context) { apiToken = ctx })
	return sessions, apiToken
}

// The route's two answers are kept for 5 minutes, per person. A check that
// failed is not, whatever failed.
func TestAuditAdmittedKeepsOnlyAnAnswer(t *testing.T) {
	t.Parallel()
	ctxs, apiToken := sessionContexts(t, "alice", "bob")
	alice, bob := ctxs[0], ctxs[1]
	const ttl = 5 * time.Minute
	for _, tc := range []struct {
		name   string
		admits []string
		status int // the route's to the first check, 0 for its own
		broker error
		empty  bool // the broker's first token is empty
		want   bool
		err    error         // of the first check
		routed int           // requests to the route by the first check
		takes  time.Duration // the first check
	}{
		{name: "admitted", admits: []string{"t-" + apitest.AliceID}, want: true, routed: 1},
		{name: "not admitted", routed: 1},
		{name: "admitted by a slow check, kept from when it began", admits: []string{"t-" + apitest.AliceID}, want: true, routed: 1, takes: 30 * time.Second},
		{name: "the route fails", status: 500, err: lokiread.ErrUnavailable, routed: 1},
		{name: "the route times out", status: 504, err: lokiread.ErrTimeout, routed: 1},
		{name: "the route refuses the token", status: 401, err: lokiread.ErrUnauthorized, routed: 1},
		{name: "sign in again", broker: agenttoken.ErrSignInAgain, err: agenttoken.ErrSignInAgain},
		{name: "the broker fails", broker: agenttoken.ErrUnavailable, err: agenttoken.ErrUnavailable},
		{name: "an empty token", empty: true, err: agenttoken.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			route := &auditRoute{admits: tc.admits, status: tc.status}
			srv := httptest.NewServer(route)
			t.Cleanup(srv.Close)
			start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
			now := start
			brokerErr, empty, minted := tc.broker, tc.empty, 0
			r := gateway.NewAuditReaderAt(tokensFunc(func(_ context.Context, person string) (string, error) {
				if minted++; minted == 1 {
					now = now.Add(tc.takes)
				}
				if brokerErr != nil || empty {
					return "", brokerErr
				}
				return "t-" + person, nil
			}), auditService, &lokiread.Client{BaseURL: srv.URL, Window: time.Hour, Budget: 10 * time.Second}, func() time.Time { return now })
			check := func(when string, ctx context.Context, want bool, wantErr error, wantMinted, wantRouted int) {
				t.Helper()
				ok, err := r.Admitted(ctx)
				if ok != want || !errors.Is(err, wantErr) {
					t.Errorf("%s: %v, %v; want %v, %v", when, ok, err, want, wantErr)
				}
				if got := len(route.asked()); minted != wantMinted || got != wantRouted {
					t.Errorf("%s: %d tokens and %d requests, want %d and %d", when, minted, got, wantMinted, wantRouted)
				}
			}
			check("first", alice, tc.want, tc.err, 1, tc.routed)
			if tc.err != nil {
				brokerErr, empty, route.status = nil, false, 0
				route.admits = []string{"t-" + apitest.AliceID}
				check("again at once", alice, true, nil, 2, tc.routed+1)
				return
			}
			// The route changes its mind.
			if tc.want {
				route.admits = nil
			} else {
				route.admits = []string{"t-" + apitest.AliceID}
			}
			now = start.Add(ttl - time.Nanosecond)
			check("just under 5 minutes", alice, tc.want, nil, 1, 1)
			check("somebody else", bob, false, nil, 2, 2)
			check("an API token of the person", apiToken, false, authn.ErrNoSession, 2, 2)
			now = start.Add(ttl)
			check("after 5 minutes", alice, !tc.want, nil, 3, 3)
		})
	}
}

// transportOf serves requests with h in the caller's goroutine, so that a
// synctest bubble holds no connection.
type transportOf struct{ h http.Handler }

func (t transportOf) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	t.h.ServeHTTP(w, r)
	return w.Result(), nil
}

// Calls for one person at one time share a request, and it belongs to none
// of them: whoever leaves stops waiting, and the others get the answer.
func TestAuditAdmittedSharesOneRequest(t *testing.T) {
	t.Parallel()
	ctxs, _ := sessionContexts(t, "alice", "bob")
	const alice, bob = 0, 1
	type answer struct {
		ok  bool
		err error
	}
	yes, left := answer{ok: true}, answer{err: context.Canceled}
	for _, tc := range []struct {
		name    string
		callers []int // whose sessions, in the order they come
		leave   []int // which of the callers leave while the check runs
		hang    bool  // the broker never answers
		want    []answer
		tokens  int64
		kept    bool // alice's next call asks nothing
	}{
		{"two at once", []int{alice, alice}, nil, false, []answer{yes, yes}, 1, true},
		{"the first leaves", []int{alice, alice}, []int{0}, false, []answer{left, yes}, 1, true},
		{"the second leaves", []int{alice, alice}, []int{1}, false, []answer{yes, left}, 1, true},
		{"everyone leaves", []int{alice, alice}, []int{0, 1}, false, []answer{left, left}, 1, true},
		{"two people", []int{alice, bob}, nil, false, []answer{yes, yes}, 2, true},
		{"the check runs out of time", []int{alice, alice}, nil, true, []answer{{err: context.DeadlineExceeded}, {err: context.DeadlineExceeded}}, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				route := &auditRoute{admits: []string{"t-" + apitest.AliceID, "t-" + apitest.BobID}}
				release := make(chan struct{})
				var tokens atomic.Int64
				r := gateway.NewAuditReaderAt(tokensFunc(func(ctx context.Context, person string) (string, error) {
					tokens.Add(1)
					select {
					case <-release:
						return "t-" + person, nil
					case <-ctx.Done():
						return "", ctx.Err()
					}
				}), auditService, &lokiread.Client{BaseURL: "http://route.test", HTTP: &http.Client{Transport: transportOf{route}}, Window: time.Hour, Budget: 10 * time.Second}, time.Now)
				start := time.Now()
				answers, cancels := make([]chan answer, len(tc.callers)), make([]context.CancelFunc, len(tc.callers))
				for i, who := range tc.callers {
					ctx, cancel := context.WithCancel(ctxs[who])
					defer cancel()
					answers[i], cancels[i] = make(chan answer, 1), cancel
					go func() {
						ok, err := r.Admitted(ctx)
						answers[i] <- answer{ok, err}
					}()
					synctest.Wait() // it waits for the check
				}
				same := func(got, want answer) bool { return got.ok == want.ok && errors.Is(got.err, want.err) }
				for _, i := range tc.leave {
					cancels[i]()
					synctest.Wait()
					select {
					case got := <-answers[i]:
						if !same(got, tc.want[i]) {
							t.Errorf("caller %d left and got %+v, want %+v", i, got, tc.want[i])
						}
					default:
						t.Errorf("caller %d left and still waits", i)
					}
				}
				if !tc.hang {
					close(release)
				}
				for i := range tc.callers {
					if slices.Contains(tc.leave, i) {
						continue
					}
					if got := <-answers[i]; !same(got, tc.want[i]) {
						t.Errorf("caller %d got %+v, want %+v", i, got, tc.want[i])
					}
				}
				if tc.hang {
					if took := time.Since(start); took != gateway.AdmissionTimeout {
						t.Errorf("the check took %v, want %v", took, gateway.AdmissionTimeout)
					}
					close(release)
				}
				synctest.Wait()
				if got := tokens.Load(); got != tc.tokens || !tc.hang && len(route.asked()) != int(got) {
					t.Errorf("%d tokens and %d requests, want %d of each", got, len(route.asked()), tc.tokens)
				}
				ok, err := r.Admitted(ctxs[alice])
				if asked := tokens.Load() - tc.tokens; !ok || err != nil || (asked == 0) != tc.kept {
					t.Errorf("the next call: %v, %v and %d tokens; want it admitted, from what is kept: %v", ok, err, asked, tc.kept)
				}
			})
		})
	}
}

// Many calls for several people while answers expire. With -race it fails
// when what is kept is read or written without the lock.
func TestAuditAdmittedAtTheSameTime(t *testing.T) {
	t.Parallel()
	people := []string{"alice", "bob", "carol", "dave"}
	ctxs, _ := sessionContexts(t, people...)
	route := &auditRoute{admits: []string{"t-" + apitest.PersonID("alice"), "t-" + apitest.PersonID("carol")}}
	start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var looks atomic.Int64 // each look at the clock moves it by 20 seconds
	r := gateway.NewAuditReaderAt(tokensFunc(func(_ context.Context, person string) (string, error) { return "t-" + person, nil }), auditService,
		&lokiread.Client{BaseURL: "http://route.test", HTTP: &http.Client{Transport: transportOf{route}}, Window: time.Hour, Budget: 10 * time.Second},
		func() time.Time { return start.Add(time.Duration(looks.Add(1)) * 20 * time.Second) })
	const callers, calls = 16, 200
	var wg sync.WaitGroup
	for c := range callers {
		wg.Go(func() {
			for i := range calls {
				who := (c + i) % len(people)
				if ok, err := r.Admitted(ctxs[who]); ok != (who%2 == 0) || err != nil {
					t.Errorf("%s: %v, %v", people[who], ok, err)
				}
			}
		})
	}
	wg.Wait()
	if n := len(route.asked()); n <= len(people) || n >= callers*calls {
		t.Errorf("%d requests for %d calls; want some answers kept and some expired", n, callers*calls)
	}
}

// Through the whole gateway: what is kept decides the tab and never a read,
// and no answer is counted as a refused read. Not parallel: it takes the
// global meter provider.
func TestAuditAccessThroughTheGateway(t *testing.T) {
	oldMeter := otel.GetMeterProvider()
	t.Cleanup(func() { otel.SetMeterProvider(oldMeter) })
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	auditor, member, admin, noSignIn := apitest.PersonID("alice"), apitest.PersonID("bob"), apitest.PersonID("carol"), apitest.PersonID("dave")
	route := &auditRoute{admits: []string{bearerOf(auditor)}}
	f := newAuditFixture(t, route, func(o *apitest.Options) { o.People = []apitest.TestPerson{apitest.SignedIn("alice", time.Time{})} })
	for _, p := range []string{auditor, member, admin} {
		keepOffline(t, f, p)
	}
	readWrite, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, token.Token{Name: "laptop", Owner: auditor, Scope: token.ScopeReadWrite})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		person string
		groups []string
		bearer string
		change func() // before the call
		want   audit.AuditAccess
		asked  int // new requests to the route
		events int // the status of a read right after, 0 for none
	}{
		{name: "an API token of an auditor", bearer: readWrite, want: audit.AuditAccess{Reason: "not_admitted"}},
		{name: "an admin the route does not admit", person: admin, groups: []string{"javo-admins"}, want: audit.AuditAccess{Show: true, Reason: "admin"}},
		{name: "a member", person: member, want: audit.AuditAccess{Reason: "not_admitted"}, asked: 1},
		{name: "a member with no stored sign-in", person: noSignIn, want: audit.AuditAccess{Reason: "sign_in_again"}},
		{name: "an auditor", person: auditor, want: audit.AuditAccess{Show: true, Reason: "admitted"}, asked: 1},
		{name: "again", person: auditor, want: audit.AuditAccess{Show: true, Reason: "admitted"}},
		{name: "their API token, with an answer kept", bearer: readWrite, want: audit.AuditAccess{Reason: "not_admitted"}},
		{name: "a new auditor is not shown yet, and reads", person: member, change: func() { route.admits = []string{bearerOf(member)} },
			want: audit.AuditAccess{Reason: "not_admitted"}, events: http.StatusOK},
		{name: "a removed one is still shown, and does not read", person: auditor, want: audit.AuditAccess{Show: true, Reason: "admitted"}, events: http.StatusForbidden},
		{name: "a read does not change what is kept", person: member, want: audit.AuditAccess{Reason: "not_admitted"}},
	} {
		if tc.change != nil {
			tc.change()
		}
		before := len(route.asked())
		w := func() *httptest.ResponseRecorder {
			if tc.bearer != "" {
				return f.Bearer(http.MethodGet, "/api/audit/access", "", tc.bearer, nil)
			}
			return f.Do(http.MethodGet, "/api/audit/access", "", f.Session(tc.person, tc.groups...))
		}()
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", tc.name, w.Code, w.Body)
		}
		if got := apitest.Decode[audit.AuditAccess](t, w); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
		if got := len(route.asked()) - before; got != tc.asked {
			t.Errorf("%s: %d requests to the route, want %d", tc.name, got, tc.asked)
		}
		if tc.events != 0 {
			if w := f.Do(http.MethodGet, "/api/audit/events", "", f.Session(tc.person)); w.Code != tc.events {
				t.Errorf("%s: the read answers %d %s, want %d", tc.name, w.Code, w.Body, tc.events)
			}
		}
	}
	// The one read the route refused, and none of the checks.
	if got := refusals(t, reader); len(got) != 1 || got["forbidden"] != 1 {
		t.Errorf("counted %v, want the one refused read", got)
	}
}
