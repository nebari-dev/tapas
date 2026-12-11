package admin_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nebari-dev/javo/internal/ai/provider/openai"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// limitsCall is one request the fake key manager's limits API got.
type limitsCall struct{ method, path, rawQuery, body, auth string }

// limitsPack is the pack's key manager: every request is answered status
// and body, and recorded.
func limitsPack(t *testing.T, status int, body string) (*httptest.Server, func() []limitsCall) {
	t.Helper()
	var (
		mu    sync.Mutex
		calls []limitsCall
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, limitsCall{r.Method, r.URL.Path, r.URL.RawQuery, string(b), r.Header.Get("Authorization")})
		mu.Unlock()
		if body != "" && body[0] == '{' {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []limitsCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]limitsCall(nil), calls...)
	}
}

// noModels is the key manager's model list: nothing.
type noModels struct{}

func (noModels) Models(context.Context, string) ([]string, error) { return nil, nil }

const (
	limitsService = "models"
	// adminOffline and memberOffline are the stored sign-ins; the minted
	// token names whose it is.
	adminOffline  = "off-admin"
	memberOffline = "off-member"
	adminBearer   = "Bearer model-token-" + adminOffline
)

// limitsFixture is a gateway in person mode (or shared mode) over pack,
// with the admin's and PlanOwner's sign-ins stored.
func limitsFixture(t *testing.T, packURL string, person bool) *apitest.Fixture {
	t.Helper()
	cfg := &config.AICfg{Enabled: true, Provider: "openai", Model: "pack/default", BaseURL: "http://llm.invalid/v1"}
	o := apitest.Options{AIConfigKey: helmKey, AIBuild: openai.New}
	if person {
		cfg.Identity = "person"
		cfg.Person = config.AIPersonCfg{Service: limitsService, KeyManagerURL: packURL}
		o.AgentTokens = apitest.ModelMinter{}
		o.AgentTokenServices = []agenttoken.Service{{Name: limitsService, Audience: "llm-api", Scope: "openid", MinScope: token.ScopeRead}}
		o.PersonPack = noModels{}
	}
	o.AIConfig = cfg
	f := apitest.New(t, o)
	if person {
		for who, offline := range map[string]string{apitest.AdminID: adminOffline, apitest.PlanOwner: memberOffline} {
			if err := f.AgentTokens.Keep(context.Background(), who, offline); err != nil {
				t.Fatal(err)
			}
		}
	}
	return f
}

// The admin limits routes (spec T15, journey 8) pass through to the pack's
// limits API with the signed-in admin's own token, never that of the person
// a body or query names; the group or subject reaches the pack as one
// escaped query value or in the body, never in the path (Q65); the pack's
// answer, a refusal included, comes back with its status.
func TestAdminLimitsPassThroughToThePack(t *testing.T) {
	const list = `{"default":{"limit":"20"},"groups":[{"group":"/org/team-a","limit":"10"}],"people":[{"subject":"a&b=c#d","username":"ann","limit":null}]}`
	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		packStatus int
		packBody   string
		// adminAccess is "signed-out" (the admin turned their AI access
		// off) or "blocked" (another admin blocked it); "" leaves it on.
		adminAccess string

		wantCode  int
		wantBody  string     // JSON the answer must equal, when 200
		wantTitle string     // the problem title, when not 2xx
		wantCall  limitsCall // the one call the pack gets; zero: none
	}{
		{
			name: "list", method: http.MethodGet, path: "/api/admin/ai/limits",
			packStatus: http.StatusOK, packBody: list, wantCode: http.StatusOK, wantBody: list,
			wantCall: limitsCall{method: http.MethodGet, path: "/api/limits"},
		},
		{
			name: "set the default", method: http.MethodPut, path: "/api/admin/ai/limits/default", body: `{"limit":"5"}`,
			packStatus: http.StatusOK, packBody: `{"limit":"5"}`, wantCode: http.StatusOK, wantBody: `{"limit":"5"}`,
			wantCall: limitsCall{method: http.MethodPut, path: "/api/limits/default", body: `{"limit":"5"}`},
		},
		{
			name: "a default of no limit", method: http.MethodPut, path: "/api/admin/ai/limits/default", body: `{"limit":null}`,
			packStatus: http.StatusOK, packBody: `{"limit":null}`, wantCode: http.StatusOK, wantBody: `{"limit":null}`,
			wantCall: limitsCall{method: http.MethodPut, path: "/api/limits/default", body: `{"limit":null}`},
		},
		{
			name: "remove the default", method: http.MethodDelete, path: "/api/admin/ai/limits/default",
			packStatus: http.StatusNoContent, wantCode: http.StatusNoContent,
			wantCall: limitsCall{method: http.MethodDelete, path: "/api/limits/default"},
		},
		{
			name: "set a group path", method: http.MethodPut, path: "/api/admin/ai/limits/groups", body: `{"group":"/org/team-a","limit":"10.50"}`,
			packStatus: http.StatusOK, packBody: `{"group":"/org/team-a","limit":"10.50"}`, wantCode: http.StatusOK, wantBody: `{"group":"/org/team-a","limit":"10.50"}`,
			wantCall: limitsCall{method: http.MethodPut, path: "/api/limits/groups", body: `{"group":"/org/team-a","limit":"10.50"}`},
		},
		{
			name: "remove a group path: one escaped query value", method: http.MethodDelete, path: "/api/admin/ai/limits/groups?group=%2Forg%2Fteam-a",
			packStatus: http.StatusNoContent, wantCode: http.StatusNoContent,
			wantCall: limitsCall{method: http.MethodDelete, path: "/api/limits/groups", rawQuery: "group=%2Forg%2Fteam-a"},
		},
		{
			name: "set a person, by the admin's token, not theirs", method: http.MethodPut, path: "/api/admin/ai/limits/people",
			body:       `{"subject":"` + apitest.PlanOwner + `","limit":"0","name":"alice"}`,
			packStatus: http.StatusOK, packBody: `{"subject":"` + apitest.PlanOwner + `","name":"alice","limit":"0"}`,
			wantCode: http.StatusOK, wantBody: `{"subject":"` + apitest.PlanOwner + `","name":"alice","limit":"0"}`,
			wantCall: limitsCall{method: http.MethodPut, path: "/api/limits/people", body: `{"subject":"` + apitest.PlanOwner + `","name":"alice","limit":"0"}`},
		},
		{
			name: "remove a subject with reserved characters: one escaped query value", method: http.MethodDelete, path: "/api/admin/ai/limits/people?subject=a%26b%3Dc%23d",
			packStatus: http.StatusNoContent, wantCode: http.StatusNoContent,
			wantCall: limitsCall{method: http.MethodDelete, path: "/api/limits/people", rawQuery: "subject=a%26b%3Dc%23d"},
		},
		{
			name: "the pack's 403 is relayed", method: http.MethodPut, path: "/api/admin/ai/limits/default", body: `{"limit":"5"}`,
			packStatus: http.StatusForbidden, packBody: "forbidden: not a limits admin\n",
			wantCode: http.StatusForbidden, wantTitle: reasons.Msg(reasons.MsgAILimitsForbidden),
			wantCall: limitsCall{method: http.MethodPut, path: "/api/limits/default", body: `{"limit":"5"}`},
		},
		{
			name: "the pack's 400 is relayed", method: http.MethodPut, path: "/api/admin/ai/limits/default", body: `{"limit":"1e3"}`,
			packStatus: http.StatusBadRequest, packBody: "bad request: limit must be a non-negative decimal string\n",
			wantCode: http.StatusBadRequest, wantTitle: reasons.Msg(reasons.MsgAILimitsInvalid),
			wantCall: limitsCall{method: http.MethodPut, path: "/api/limits/default", body: `{"limit":"1e3"}`},
		},
		{
			name: "limits off in the pack is 404", method: http.MethodGet, path: "/api/admin/ai/limits",
			packStatus: http.StatusNotFound, packBody: "404 page not found\n",
			wantCode: http.StatusNotFound, wantTitle: reasons.Msg(reasons.MsgAILimitsOff),
			wantCall: limitsCall{method: http.MethodGet, path: "/api/limits"},
		},
		{
			name: "the pack's 500 is relayed", method: http.MethodDelete, path: "/api/admin/ai/limits/default",
			packStatus: http.StatusInternalServerError, packBody: "removing limit failed\n",
			wantCode: http.StatusInternalServerError, wantTitle: reasons.Msg(reasons.MsgAILimitsUnavailable),
			wantCall: limitsCall{method: http.MethodDelete, path: "/api/limits/default"},
		},
		{
			// A 401 would sign the admin out of Tapas: the pack refused
			// Tapas's token, not the admin's session.
			name: "the pack's 401 is unavailable, not a sign-out", method: http.MethodGet, path: "/api/admin/ai/limits",
			packStatus: http.StatusUnauthorized, packBody: "unauthorized\n",
			wantCode: http.StatusServiceUnavailable, wantTitle: reasons.Msg(reasons.MsgAILimitsUnavailable),
			wantCall: limitsCall{method: http.MethodGet, path: "/api/limits"},
		},
		{
			name: "a redirect is unavailable", method: http.MethodGet, path: "/api/admin/ai/limits",
			packStatus: http.StatusFound, packBody: "",
			wantCode: http.StatusServiceUnavailable, wantTitle: reasons.Msg(reasons.MsgAILimitsUnavailable),
			wantCall: limitsCall{method: http.MethodGet, path: "/api/limits"},
		},
		{
			name: "a 200 that is not a limit list is unavailable", method: http.MethodGet, path: "/api/admin/ai/limits",
			packStatus: http.StatusOK, packBody: "<html>not json</html>",
			wantCode: http.StatusServiceUnavailable, wantTitle: reasons.Msg(reasons.MsgAILimitsUnavailable),
			wantCall: limitsCall{method: http.MethodGet, path: "/api/limits"},
		},
		// Tapas's own schema refuses these before the pack is called.
		{
			name: "no limit field is 422", method: http.MethodPut, path: "/api/admin/ai/limits/default", body: `{}`,
			packStatus: http.StatusOK, wantCode: http.StatusUnprocessableEntity,
		},
		{
			name: "a limit over 64 characters is 422", method: http.MethodPut, path: "/api/admin/ai/limits/default", body: `{"limit":"` + strings.Repeat("1", 65) + `"}`,
			packStatus: http.StatusOK, wantCode: http.StatusUnprocessableEntity,
		},
		{
			name: "an empty group is 422", method: http.MethodPut, path: "/api/admin/ai/limits/groups", body: `{"group":"","limit":"1"}`,
			packStatus: http.StatusOK, wantCode: http.StatusUnprocessableEntity,
		},
		{
			name: "a subject over 512 characters is 422", method: http.MethodDelete, path: "/api/admin/ai/limits/people?subject=" + strings.Repeat("s", 513),
			packStatus: http.StatusOK, wantCode: http.StatusUnprocessableEntity,
		},
		{
			name: "an unknown field is 422", method: http.MethodPut, path: "/api/admin/ai/limits/default", body: `{"limit":"1","extra":true}`,
			packStatus: http.StatusOK, wantCode: http.StatusUnprocessableEntity,
		},
		{
			name: "a body over 4 KiB is 413", method: http.MethodPut, path: "/api/admin/ai/limits/people", body: `{"subject":"s","limit":"1","name":"` + strings.Repeat("n", 5000) + `"}`,
			packStatus: http.StatusOK, wantCode: http.StatusRequestEntityTooLarge,
		},
		{
			name: "the admin's own AI access is off: nothing reaches the pack", method: http.MethodPut, path: "/api/admin/ai/limits/default", body: `{"limit":"5"}`,
			adminAccess: "signed-out", packStatus: http.StatusOK, packBody: `{"limit":"5"}`,
			wantCode: http.StatusForbidden, wantTitle: reasons.Msg(reasons.MsgAIAccessOff),
		},
		{
			name: "the admin's own AI access is blocked: nothing reaches the pack", method: http.MethodGet, path: "/api/admin/ai/limits",
			adminAccess: "blocked", packStatus: http.StatusOK, packBody: list,
			wantCode: http.StatusForbidden, wantTitle: reasons.Msg(reasons.MsgAIAccessBlocked),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pack, calls := limitsPack(t, tc.packStatus, tc.packBody)
			f := limitsFixture(t, pack.URL, true)
			actor := model.Actor{Person: apitest.AdminID}
			switch tc.adminAccess {
			case "signed-out":
				if err := f.AgentTokens.Revoke(context.Background(), actor, apitest.AdminID); err != nil {
					t.Fatal(err)
				}
			case "blocked":
				if err := f.AgentTokens.Block(context.Background(), model.Actor{Person: "another-admin"}, apitest.AdminID); err != nil {
					t.Fatal(err)
				}
			}

			w := f.Do(tc.method, tc.path, tc.body, f.Session(apitest.AdminID, "javo-admins"))
			if w.Code != tc.wantCode {
				t.Fatalf("%s %s = %d %s, want %d", tc.method, tc.path, w.Code, w.Body, tc.wantCode)
			}
			if tc.wantBody != "" {
				var got, want any
				if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				if m, ok := got.(map[string]any); ok {
					delete(m, "$schema")
				}
				_ = json.Unmarshal([]byte(tc.wantBody), &want)
				gj, _ := json.Marshal(got)
				wj, _ := json.Marshal(want)
				if string(gj) != string(wj) {
					t.Errorf("answer %s, want %s", gj, wj)
				}
			}
			if tc.wantTitle != "" {
				if got := apitest.Decode[apitest.Problem](t, w).Title; got != tc.wantTitle {
					t.Errorf("title %q, want %q", got, tc.wantTitle)
				}
			}
			got := calls()
			if tc.wantCall == (limitsCall{}) {
				if len(got) != 0 {
					t.Fatalf("the pack got %d calls %+v, want none", len(got), got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("the pack got %d calls %+v, want 1", len(got), got)
			}
			want := tc.wantCall
			want.auth = adminBearer
			if got[0].body != want.body && (got[0].body == "" || want.body == "" || !sameJSON(got[0].body, want.body)) {
				t.Errorf("the pack got body %s, want %s", got[0].body, want.body)
			}
			got[0].body, want.body = "", ""
			if got[0] != want {
				t.Errorf("the pack got %+v, want %+v (bearer is the admin's own: %t)", got[0], want, got[0].auth == adminBearer)
			}
		})
	}
}

// sameJSON reports whether a and b are the same JSON value.
func sameJSON(a, b string) bool {
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return false
	}
	xj, _ := json.Marshal(x)
	yj, _ := json.Marshal(y)
	return string(xj) == string(yj)
}

// Who may use the admin limits routes, and in which mode: only a platform
// admin, only signed in in the browser (no API token, not even an
// admin's), and only in person mode; nobody else reaches the pack.
func TestAdminLimitsAreForAnAdminsSessionInPersonMode(t *testing.T) {
	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/api/admin/ai/limits", ""},
		{http.MethodPut, "/api/admin/ai/limits/default", `{"limit":"5"}`},
		{http.MethodDelete, "/api/admin/ai/limits/default", ""},
		{http.MethodPut, "/api/admin/ai/limits/groups", `{"group":"g","limit":"5"}`},
		{http.MethodDelete, "/api/admin/ai/limits/groups?group=g", ""},
		{http.MethodPut, "/api/admin/ai/limits/people", `{"subject":"s","limit":"5"}`},
		{http.MethodDelete, "/api/admin/ai/limits/people?subject=s", ""},
	}
	callers := []struct {
		name      string
		person    bool
		call      func(f *apitest.Fixture, method, path, body string) *httptest.ResponseRecorder
		wantCode  int
		wantTitle string
	}{
		{
			name: "a member's session", person: true,
			call: func(f *apitest.Fixture, method, path, body string) *httptest.ResponseRecorder {
				return f.Do(method, path, body, f.Session(apitest.PlanOwner))
			},
			wantCode: http.StatusForbidden,
		},
		{
			name: "an admin's API token", person: true,
			call: func(f *apitest.Fixture, method, path, body string) *httptest.ResponseRecorder {
				// alice is a platform admin in the fixture's roles.
				tok := f.NewToken(f.LoginAlice(), `{"name":"limits","scope":"admin","expiresInDays":7}`).Token
				return f.Bearer(method, path, body, tok, nil)
			},
			wantCode: http.StatusForbidden, wantTitle: reasons.Msg(reasons.MsgAILimitsSessionOnly),
		},
		{
			name: "an admin's session in shared mode",
			call: func(f *apitest.Fixture, method, path, body string) *httptest.ResponseRecorder {
				return f.Do(method, path, body, f.Session(apitest.AdminID, "javo-admins"))
			},
			wantCode: http.StatusNotFound, wantTitle: reasons.Msg(reasons.MsgAILimitsPersonModeOnly),
		},
	}
	for _, c := range callers {
		for _, r := range routes {
			t.Run(c.name+": "+r.method+" "+r.path, func(t *testing.T) {
				pack, calls := limitsPack(t, http.StatusOK, `{"limit":"5"}`)
				f := limitsFixture(t, pack.URL, c.person)
				w := c.call(f, r.method, r.path, r.body)
				if w.Code != c.wantCode {
					t.Fatalf("%d %s, want %d", w.Code, w.Body, c.wantCode)
				}
				if c.wantTitle != "" {
					if got := apitest.Decode[apitest.Problem](t, w).Title; got != c.wantTitle {
						t.Errorf("title %q, want %q", got, c.wantTitle)
					}
				}
				if n := len(calls()); n != 0 {
					t.Errorf("the pack got %d calls, want none", n)
				}
			})
		}
	}
}
