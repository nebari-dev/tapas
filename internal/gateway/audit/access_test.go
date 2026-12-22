package audit_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/nebari-dev/javo/internal/audit/lokiread"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/audit"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

const accessRoute = "/api/audit/access"

// askAccess asks as caller: "admin" or "member" for a browser session, or a
// scope for an API token of a platform admin. gone asks once the caller has
// left.
func (f *platformFixture) askAccess(caller string, gone bool) *httptest.ResponseRecorder {
	f.T.Helper()
	var cookie *http.Cookie
	var bearer string
	switch caller {
	case "admin":
		cookie = f.admin
	case "member":
		cookie = f.Session(apitest.AliceID)
	default:
		carol := f.person(apitest.TestIssuer, "sub-carol", "carol", "javo-admins")
		text, _, err := f.Tokens.Create(ctx, model.Actor{System: model.SystemController}, token.Token{Name: "laptop", Owner: carol.Name, Scope: token.Scope(caller)})
		if err != nil {
			f.T.Fatal(err)
		}
		bearer = text
	}
	mux := http.NewServeMux()
	f.api.Register(humago.New(mux, huma.DefaultConfig("test", "v1")))
	w := httptest.NewRecorder()
	f.As(cookie, bearer, func(ctx context.Context) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		if gone {
			cancel()
		}
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, accessRoute, nil).WithContext(ctx))
	})
	return w
}

// Who is shown the Audit tab and why, and who is checked at the route at
// all. Not parallel: it captures the default logger.
func TestAuditAccess(t *testing.T) {
	logs := captureLogs(t)
	admin, readWrite := string(token.ScopeAdmin), string(token.ScopeReadWrite)
	for _, tc := range []struct {
		name          string
		caller        string
		off, noRoute  bool
		admitted      bool
		err           error
		show          bool
		reason        string // "" for 404 AuditPageOff
		asked         bool
		logged, cause string // the outcome and cause of audit.read_failed
	}{
		{name: "page off", caller: "admin", off: true},
		{name: "page off, someone the route admits", caller: "member", off: true, admitted: true},
		{name: "page off, an API token", caller: readWrite, off: true},
		{name: "page off, no route", caller: "member", off: true, noRoute: true},

		{name: "an admin", caller: "admin", show: true, reason: "admin"},
		{name: "an admin while the route fails", caller: "admin", err: lokiread.ErrUnavailable, show: true, reason: "admin"},
		{name: "an admin with no route", caller: "admin", noRoute: true, show: true, reason: "admin"},
		{name: "an admin token", caller: admin, show: true, reason: "admin"},
		{name: "an admin's token without admin rights", caller: readWrite, admitted: true, reason: "not_admitted"},
		{name: "that token with no route", caller: readWrite, noRoute: true, reason: "not_admitted"},
		{name: "a member with no route", caller: "member", noRoute: true, reason: "not_admitted"},

		{name: "an auditor", caller: "member", admitted: true, show: true, reason: "admitted", asked: true},
		{name: "a member", caller: "member", reason: "not_admitted", asked: true},
		{name: "a refusal as an error", caller: "member", err: lokiread.ErrForbidden, reason: "not_admitted", asked: true},
		{name: "no session after all", caller: "member", err: authn.ErrNoSession, reason: "not_admitted", asked: true},
		{name: "the broker has no token", caller: "member", err: agenttoken.ErrSignInAgain, reason: "sign_in_again", asked: true},
		{name: "the route does not answer in time", caller: "member", err: lokiread.ErrTimeout, reason: "route_unavailable", asked: true,
			logged: "timeout", cause: lokiread.ErrTimeout.Error()},
		{name: "the route fails", caller: "member", err: lokiread.ErrUnavailable, reason: "route_unavailable", asked: true,
			logged: "unavailable", cause: lokiread.ErrUnavailable.Error()},
		{name: "the person is blocked", caller: "member", err: agenttoken.ErrBlocked, reason: "route_unavailable", asked: true,
			logged: "unavailable", cause: agenttoken.ErrBlocked.Error()},
		{name: "an error nobody named", caller: "member", err: errors.New("x"), reason: "route_unavailable", asked: true,
			logged: "unavailable", cause: "the read failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlatformFixture(t)
			f.api.Enabled = !tc.off
			if tc.noRoute {
				f.api.Platform = nil
			}
			f.platform.admitted = tc.admitted
			if tc.err != nil {
				f.platform.err = fmt.Errorf("MARKER: %w", tc.err)
			}
			logs.Reset()
			w := f.askAccess(tc.caller, false)
			if tc.reason == "" {
				wantProblem(t, w, http.StatusNotFound, reasons.MsgAuditPageOff)
			} else if w.Code != http.StatusOK {
				t.Errorf("%d %s, want an answer", w.Code, w.Body)
			} else if got, want := apitest.Decode[audit.AuditAccess](t, w), (audit.AuditAccess{Show: tc.show, Reason: tc.reason}); got != want {
				t.Errorf("%+v, want %+v", got, want)
			}
			if want := map[bool]int{true: 1}[tc.asked]; f.platform.checks != want || len(f.platform.asks) != 0 {
				t.Errorf("%d checks and %d reads, want %d and none", f.platform.checks, len(f.platform.asks), want)
			}
			if len(f.refused) != 0 {
				t.Errorf("counted %v as refused reads", f.refused)
			}
			text := logs.String()
			if n := strings.Count(text, "audit.read_failed"); n != map[bool]int{true: 1}[tc.logged != ""] ||
				!strings.Contains(text, tc.logged) || !strings.Contains(text, tc.cause) {
				t.Errorf("logged %q, want outcome %q and cause %q", text, tc.logged, tc.cause)
			}
			for _, private := range []string{"MARKER", apitest.AliceID, "alice"} {
				if strings.Contains(text+w.Body.String(), private) {
					t.Errorf("%q is passed on\nanswer: %s\nlogs: %s", private, w.Body, text)
				}
			}
		})
	}
}

// Someone who left while they were checked is no failure of the route.
func TestAuditAccessCallerWhoWentAway(t *testing.T) {
	logs := captureLogs(t)
	f := newPlatformFixture(t)
	f.platform.err = fmt.Errorf("audit access: %w", context.Canceled)
	logs.Reset()
	w := f.askAccess("member", true)
	if f.platform.checks != 1 || strings.Contains(logs.String(), "audit.") {
		t.Errorf("%d checks, logged %s; want one and nothing", f.platform.checks, logs)
	}
	if strings.Contains(w.Body.String(), `"show":true`) {
		t.Errorf("shown on no answer: %s", w.Body)
	}
}
