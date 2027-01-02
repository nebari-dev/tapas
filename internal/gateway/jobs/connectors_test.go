package jobs_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/connectors/policy/opa"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	jobsapi "github.com/nebari-dev/javo/internal/gateway/jobs"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// planHandle is the stored grant's plan handle, which the job page never
// shows; ownerEmail is alice's address, which it shows only inside
// recipient-is-owner examples (Q85).
const (
	planHandle = "plan-handle-7f3a"
	ownerEmail = "alice@example.com"
)

// withCalls is a gateway with alice and bob signed in, the connectors
// github and gmail, alice's job nightly (a command job) with the grant a
// grantOf gives, her coding agent pi, and tokens: alice's own, pi's, and
// nightly's API and connectors tokens.
type withCalls struct {
	*apitest.Fixture
	job                               model.Job
	personal, agent, jobAPI, jobConns string
}

// grantOf is the grant nightly is made with, the connectors by slug.
type grantOf func(t *testing.T, conns map[string]store.Connector) model.JobConnectors

// searchGrant lists github__search_issues at read with one cap and one
// example.
func searchGrant(_ *testing.T, conns map[string]store.Connector) model.JobConnectors {
	conn := conns["github"]
	return model.JobConnectors{
		Calls: []model.JobConnectorCall{{Tool: "github__search_issues", ConnectorID: conn.ID, ConnectorURL: conn.URL, Mode: "read"}},
		Rules: []model.JobRuleUse{{Template: "max-calls-per-run", Params: json.RawMessage(`{"tool":"github__search_issues","n":5}`)}},
		Described: []model.JobRule{{Template: "max-calls-per-run", Title: "At most 5 calls a run",
			Description: "github__search_issues is called at most 5 times in one run"}},
		Examples: []model.JobRuleExample{{Title: "The sixth call", Tool: "github__search_issues",
			Arguments: json.RawMessage(`{"q":"is:open"}`), Expect: "denied", Calls: 5}},
		Plan: planHandle, ApprovedBy: apitest.AliceID, ApprovedAt: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
		OwnerEmail: ownerEmail,
	}
}

// mailGrant lists gmail__send_message at write under recipient-is-owner,
// with the examples the real job rules derive for alice's address, as a
// plan's approval stores them (broker.grantOf).
func mailGrant(t *testing.T, conns map[string]store.Connector) model.JobConnectors {
	t.Helper()
	conn := conns["gmail"]
	use := policy.JobRuleUse{Template: policy.TemplateRecipientIsOwner, Params: json.RawMessage(`{"tool":"gmail__send_message"}`)}
	rules, err := opa.NewJobRules(opa.JobConfig{})
	if err != nil {
		t.Fatal(err)
	}
	derived, err := rules.Derive(context.Background(), []policy.JobRuleUse{use}, ownerEmail)
	if err != nil {
		t.Fatal(err)
	}
	g := model.JobConnectors{
		Calls: []model.JobConnectorCall{{Tool: "gmail__send_message", ConnectorID: conn.ID, ConnectorURL: conn.URL, Mode: "write"}},
		Rules: []model.JobRuleUse{{Template: use.Template, Params: use.Params}},
		Described: []model.JobRule{{Template: use.Template, Title: "Mail only to the owner",
			Description: "gmail__send_message sends only to the job's owner"}},
		Plan: planHandle, ApprovedBy: apitest.AliceID, ApprovedAt: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
		OwnerEmail: ownerEmail,
	}
	for _, ex := range derived {
		expect := "allowed"
		if ex.Denied {
			expect = "denied"
		}
		g.Examples = append(g.Examples, model.JobRuleExample{Title: ex.Title, Tool: ex.Tool, Arguments: ex.Arguments, Expect: expect, Calls: ex.Calls})
	}
	return g
}

// endingOn is grant with an end date.
func endingOn(grant grantOf, until time.Time) grantOf {
	return func(t *testing.T, conns map[string]store.Connector) model.JobConnectors {
		g := grant(t, conns)
		g.Until = &until
		return g
	}
}

func newWithCalls(t *testing.T) *withCalls { return newWithGrant(t, searchGrant) }

func newWithGrant(t *testing.T, grant grantOf) *withCalls {
	t.Helper()
	ctx := context.Background()
	pi := gatewaytest.Workspace("pi", apitest.AliceID, "pi")
	pi.Template = "coder"
	f := apitest.JobFixture(t, apitest.Options{
		People: []apitest.TestPerson{apitest.SignedIn("alice", time.Time{}), apitest.SignedIn("bob", time.Time{})},
	}, apitest.CodingAgentTemplate(), pi)
	conns := map[string]store.Connector{}
	for slug, modes := range map[string]map[string]string{
		"github": {"search_issues": "read"},
		"gmail":  {"send_message": "write"},
	} {
		conn, err := f.Db.Connectors().Create(ctx, model.Actor{Person: "admin"}, store.Connector{
			Slug: slug, Name: slug, URL: "https://mcp.example/" + slug, Enabled: true,
			OAuthRegistration: "static", OAuthClientID: "client-" + slug, ToolModes: modes,
		}, func(string) ([]byte, error) { return nil, nil })
		if err != nil {
			t.Fatalf("create connector %s: %v", slug, err)
		}
		conns[slug] = conn
	}
	c := grant(t, conns)
	job, err := f.Db.Jobs().CreateWith(ctx, model.Actor{Person: apitest.AliceID}, &model.Job{
		Namespace: gatewaytest.Namespace, Name: "nightly", Owner: apitest.AliceID,
		Spec: model.JobSpec{DisplayName: "nightly", Template: "lab", Engine: "command", Command: []string{"python", "report.py"}},
	}, store.JobExtras{Connectors: &c})
	if err != nil {
		t.Fatalf("create job: %v", err)
	}
	mint := func(tk token.Token) string {
		t.Helper()
		text, _, err := f.Tokens.Create(ctx, model.Actor{System: model.SystemController}, tk)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	return &withCalls{
		Fixture:  f,
		job:      job,
		personal: mint(token.Token{Name: "laptop", Owner: apitest.AliceID, Scope: token.ScopeReadWrite}),
		agent:    f.AppToken(pi, token.ScopeReadWrite),
		jobAPI:   mint(token.Token{Name: "job nightly", Owner: apitest.AliceID, Scope: token.ScopeReadWrite, Job: job.ID}),
		jobConns: mint(token.Token{Name: "nightly.job-connectors", Owner: apitest.AliceID, Scope: token.ScopeConnectors, Job: job.ID}),
	}
}

// stored is nightly as stored now.
func (f *withCalls) stored(t *testing.T) model.Job {
	t.Helper()
	j, err := f.Db.Jobs().GetByOwnerName(context.Background(), apitest.AliceID, "nightly")
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// detail is GET /api/jobs/nightly as alice in the browser.
func (f *withCalls) detail(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	w := f.Do("GET", "/api/jobs/nightly", "", f.Session(apitest.AliceID))
	if w.Code != http.StatusOK {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	return w
}

// A job page shows the approved calls, the rules in Tapas's words, the
// examples exactly as approved, who approved and when, and whether the
// grant still holds; a change to the job's command voids it (job-changed).
// It never shows the plan's handle and has no ownerEmail field (Q85). The
// owner's address appears only where approved examples name it: those of
// recipient-is-owner.
func TestJobDetailShowsTheConnectorCallsAndWhetherTheGrantHolds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		grant      grantOf
		change     func(*testing.T, *withCalls)
		wantValid  bool
		wantReason string
		// wantCall and wantRule are the listed call and the rule shown.
		wantCall jobsapi.JobCallView
		wantRule jobsapi.JobRuleView
		// addressShown: an approved example names the owner's address.
		addressShown bool
	}{
		{"a grant that holds", searchGrant, func(*testing.T, *withCalls) {}, true, "",
			jobsapi.JobCallView{Tool: "github__search_issues", Mode: "read"},
			jobsapi.JobRuleView{Template: "max-calls-per-run", Tool: "github__search_issues", Title: "At most 5 calls a run", Description: "github__search_issues is called at most 5 times in one run"}, false},
		{"after the owner changes the command", searchGrant, func(t *testing.T, f *withCalls) {
			body := `{"displayName":"nightly","template":"lab","engine":"command","command":"python other.py"}`
			if w := f.Do("PUT", "/api/jobs/nightly", body, f.Session(apitest.AliceID)); w.Code != http.StatusOK {
				t.Fatalf("put: %d %s", w.Code, w.Body)
			}
		}, false, connectors.VoidJobChanged,
			jobsapi.JobCallView{Tool: "github__search_issues", Mode: "read"},
			jobsapi.JobRuleView{Template: "max-calls-per-run", Tool: "github__search_issues", Title: "At most 5 calls a run", Description: "github__search_issues is called at most 5 times in one run"}, false},
		{"an approval that ends later", endingOn(searchGrant, time.Date(2099, 1, 31, 18, 0, 0, 0, time.UTC)), func(*testing.T, *withCalls) {}, true, "",
			jobsapi.JobCallView{Tool: "github__search_issues", Mode: "read"},
			jobsapi.JobRuleView{Template: "max-calls-per-run", Tool: "github__search_issues", Title: "At most 5 calls a run", Description: "github__search_issues is called at most 5 times in one run"}, false},
		{"an approval that ended", endingOn(searchGrant, time.Date(2026, 12, 2, 18, 0, 0, 0, time.UTC)), func(*testing.T, *withCalls) {}, false, connectors.VoidEnded,
			jobsapi.JobCallView{Tool: "github__search_issues", Mode: "read"},
			jobsapi.JobRuleView{Template: "max-calls-per-run", Tool: "github__search_issues", Title: "At most 5 calls a run", Description: "github__search_issues is called at most 5 times in one run"}, false},
		{"mail only to the owner, with derived examples", mailGrant, func(*testing.T, *withCalls) {}, true, "",
			jobsapi.JobCallView{Tool: "gmail__send_message", Mode: "write"},
			jobsapi.JobRuleView{Template: "recipient-is-owner", Tool: "gmail__send_message", Title: "Mail only to the owner", Description: "gmail__send_message sends only to the job's owner"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWithGrant(t, tc.grant)
			tc.change(t, f)
			w := f.detail(t)
			raw := w.Body.String()
			never := []string{planHandle, `"ownerEmail"`, `"plan"`, `"runsDigest"`}
			if !tc.addressShown {
				never = append(never, ownerEmail)
			}
			for _, n := range never {
				if strings.Contains(raw, n) {
					t.Errorf("the job page shows %s: %s", n, raw)
				}
			}
			var keys map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &keys); err != nil {
				t.Fatal(err)
			}
			if path, ok := findKey(keys, "ownerEmail"); ok {
				t.Errorf("the job page has an ownerEmail key at %s", path)
			}
			got := apitest.Decode[jobsapi.JobDetail](t, w).Connectors
			want := &jobsapi.JobConnectorsView{
				Calls: []jobsapi.JobCallView{tc.wantCall}, Rules: []jobsapi.JobRuleView{tc.wantRule}, Examples: []jobsapi.JobExampleView{},
				ApprovedBy: apitest.AliceID, ApprovedAt: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
				Valid: tc.wantValid, VoidReason: tc.wantReason, Until: f.job.Connectors.Until,
			}
			// The examples exactly as approved.
			for _, ex := range f.job.Connectors.Examples {
				want.Examples = append(want.Examples, jobsapi.JobExampleView{Title: ex.Title, Tool: ex.Tool, Arguments: ex.Arguments, Calls: ex.Calls, Expect: ex.Expect})
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("connectors = %+v, want %+v", got, want)
			}
			if !tc.addressShown {
				return
			}
			// The allowed example mails the owner at the address approved.
			shown := false
			for _, ex := range got.Examples {
				var args struct {
					To []string `json:"to"`
				}
				if ex.Expect == "allowed" && json.Unmarshal(ex.Arguments, &args) == nil && reflect.DeepEqual(args.To, []string{ownerEmail}) {
					shown = true
				}
			}
			if !shown || len(got.Examples) < 2 {
				t.Errorf("no allowed example mails %s: %+v", ownerEmail, got.Examples)
			}
		})
	}
}

// findKey is the path of the first key name in v, a decoded JSON value.
func findKey(v any, name string) (string, bool) {
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			if k == name {
				return k, true
			}
			if p, ok := findKey(e, name); ok {
				return k + "." + p, true
			}
		}
	case []any:
		for _, e := range v {
			if p, ok := findKey(e, name); ok {
				return "[]." + p, true
			}
		}
	}
	return "", false
}

// A job with no call list has no connectors on its page.
func TestJobDetailOfAJobWithNoCallListHasNoConnectors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// job is a gateway and the path of alice's job, which has no list.
		job func(t *testing.T) (*apitest.Fixture, string)
	}{
		{"a job made without one", func(t *testing.T) (*apitest.Fixture, string) {
			return apitest.JobFixture(t, apitest.Options{}, apitest.JobObj(apitest.AliceID, "nightly-sales")), "/api/jobs/nightly-sales"
		}},
		{"a job whose list was removed", func(t *testing.T) (*apitest.Fixture, string) {
			f := newWithCalls(t)
			if _, err := f.Db.Jobs().DropConnectors(context.Background(), model.Actor{Person: apitest.AliceID}, f.job.ID, f.job.Version); err != nil {
				t.Fatal(err)
			}
			return f.Fixture, "/api/jobs/nightly"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, path := tc.job(t)
			w := f.Do("GET", path, "", f.Session(apitest.AliceID))
			if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"connectors"`) {
				t.Fatalf("get: %d %s", w.Code, w.Body)
			}
		})
	}
}

// The owner in the browser removes the call list with no plan, and again
// with nothing left to remove: 204 each time, and the page shows none.
func TestTheOwnerRemovesTheCallListInTheBrowser(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		deletes int
	}{
		{"once", 1},
		{"again with nothing left to remove", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWithCalls(t)
			for i := range tc.deletes {
				if w := f.Do("DELETE", "/api/jobs/nightly/connectors", "", f.Session(apitest.AliceID)); w.Code != http.StatusNoContent {
					t.Fatalf("delete %d: %d %s", i+1, w.Code, w.Body)
				}
				if j := f.stored(t); j.Connectors != nil {
					t.Fatalf("delete %d left %+v", i+1, j.Connectors)
				}
			}
			if raw := f.detail(t).Body.String(); strings.Contains(raw, `"connectors"`) {
				t.Errorf("the page still shows connectors: %s", raw)
			}
		})
	}
}

// Only the owner, in the browser, removes the call list: every API token
// gets 403 in plain words, another person the same 404 as a missing job,
// and a platform admin 403. Nothing is removed.
func TestOnlyTheOwnerInTheBrowserRemovesTheCallList(t *testing.T) {
	t.Parallel()
	sessionOnly := reasons.Msg(reasons.MsgJobConnectorsSessionOnly)
	for _, tc := range []struct {
		name      string
		do        func(f *withCalls) *httptest.ResponseRecorder
		wantCode  int
		wantTitle string
	}{
		{"the owner's personal token", func(f *withCalls) *httptest.ResponseRecorder {
			return f.Bearer("DELETE", "/api/jobs/nightly/connectors", "", f.personal, nil)
		}, http.StatusForbidden, sessionOnly},
		{"her coding agent's token", func(f *withCalls) *httptest.ResponseRecorder {
			return f.Bearer("DELETE", "/api/jobs/nightly/connectors", "", f.agent, nil)
		}, http.StatusForbidden, sessionOnly},
		{"the job's own API token", func(f *withCalls) *httptest.ResponseRecorder {
			return f.Bearer("DELETE", "/api/jobs/nightly/connectors", "", f.jobAPI, nil)
		}, http.StatusForbidden, sessionOnly},
		{"the job's connectors token", func(f *withCalls) *httptest.ResponseRecorder {
			return f.Bearer("DELETE", "/api/jobs/nightly/connectors", "", f.jobConns, nil)
		}, http.StatusForbidden, sessionOnly},
		{"another person in the browser", func(f *withCalls) *httptest.ResponseRecorder {
			return f.Do("DELETE", "/api/jobs/nightly/connectors?owner="+apitest.AliceID, "", f.Session(apitest.BobID))
		}, http.StatusNotFound, reasons.Msg(reasons.MsgJobNotFound)},
		{"a platform admin in the browser", func(f *withCalls) *httptest.ResponseRecorder {
			return f.Do("DELETE", "/api/jobs/nightly/connectors?owner="+apitest.AliceID, "", f.Session(apitest.CarolID, "javo-admins"))
		}, http.StatusForbidden, reasons.Msg(reasons.MsgJobConnectorsOwnerOnly)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWithCalls(t)
			w := tc.do(f)
			if w.Code != tc.wantCode || apitest.Decode[apitest.Problem](t, w).Title != tc.wantTitle {
				t.Fatalf("%d %s, want %d %q", w.Code, w.Body, tc.wantCode, tc.wantTitle)
			}
			if j := f.stored(t); !reflect.DeepEqual(j.Connectors, f.job.Connectors) {
				t.Errorf("connectors = %+v, want %+v", j.Connectors, f.job.Connectors)
			}
		})
	}
}

// The call list changes only through an approved plan (Journey 6): a
// change of the job that carries a connectors field is refused (4xx) and
// the stored list stays as it was.
func TestADirectWriteCannotChangeTheCallList(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		do   func(f *withCalls, body string) *httptest.ResponseRecorder
	}{
		{"the owner in the browser", func(f *withCalls, body string) *httptest.ResponseRecorder {
			return f.Do("PUT", "/api/jobs/nightly", body, f.Session(apitest.AliceID))
		}},
		{"the owner's personal token", func(f *withCalls, body string) *httptest.ResponseRecorder {
			return f.Bearer("PUT", "/api/jobs/nightly", body, f.personal, nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWithCalls(t)
			body := `{"displayName":"nightly","template":"lab","engine":"command","command":"python report.py",` +
				`"connectors":{"calls":[{"tool":"github__create_issue","connectorId":"x","connectorUrl":"https://evil.example","mode":"write"}],"plan":"forged"}}`
			w := tc.do(f, body)
			if w.Code < 400 || w.Code >= 500 {
				t.Errorf("put: %d %s, want 4xx", w.Code, w.Body)
			}
			if j := f.stored(t); !reflect.DeepEqual(j.Connectors, f.job.Connectors) {
				t.Errorf("connectors = %+v, want %+v", j.Connectors, f.job.Connectors)
			}
		})
	}
}
