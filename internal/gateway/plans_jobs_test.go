//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// jobPlans is a gateway serving /mcp with connectors and the job rules
// on, jobs run on Kubernetes (apitest's runs are kube's), and:
//   - alice's coding agent pi (a template with agentDeploy) and mo (a
//     template with agentModel only), each with its read-write app token;
//   - her plain app agent, whose template is no coding agent's, and its
//     token;
//   - the lab job template and tok, whose runs get an API token;
//   - her job reports on tok, with a grant, and its own API token and
//     connectors token;
//   - bob, signed in, with a personal read-write token;
//   - the fake connector, whose echo is a read, which everyone may use
//     and has connected.
type jobPlans struct {
	*mcpFixture
	conn                 connectors.Connector
	pi, mo, app          string // the app tokens
	jobAPI, jobConns     string // reports' tokens
	aliceToken, bobToken string // personal read-write tokens
}

func newJobPlans(t *testing.T) *jobPlans {
	t.Helper()
	ctx := context.Background()
	pi := apitest.AgentTemplate()
	pi.Name, pi.Spec.AgentDeploy, pi.Spec.AgentModel, pi.Spec.Category = "pi", true, true, model.CategoryAgents
	piApp := gatewaytest.Workspace("pi", apitest.LocalAlice(), "pi")
	piApp.Template = "pi"
	mo := apitest.AgentTemplate()
	mo.Name, mo.Spec.AgentModel, mo.Spec.Category = "mo", true, model.CategoryAgents
	moApp := gatewaytest.Workspace("mo", apitest.LocalAlice(), "mo")
	moApp.Template = "mo"
	plain := gatewaytest.Workspace("agent", apitest.LocalAlice(), "Agent")
	plain.Template = "agent"
	tok := apitest.JobTemplateObj()
	tok.Name, tok.Spec.APIToken = "tok", true
	fake := connectorstest.NewConnector(t, "tok-fake")
	f := apitest.New(t, apitest.Options{
		Mcp: true, Connectors: true, JobRules: true, ConnectorInternalHosts: []string{"127.0.0.1"},
		ConnectorTokens: connectorstest.StaticToken("tok-fake"), ConnectorHTTP: &http.Client{},
		People: []apitest.TestPerson{apitest.SignedIn("bob", time.Time{})},
	}, pi, piApp, mo, moApp, apitest.AgentTemplate(), plain, tok, apitest.JobTemplateObj())
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	cookie := f.LoginAlice() // her person row, before her tokens
	conn, err := f.Connectors.Create(ctx, model.Actor{Person: "admin"}, registry.Input{
		Slug: "fake", Name: "Fake", URL: fake.URL, Enabled: true, AllowedGroups: []string{"*"},
		ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolRead, "post": connectors.ToolWrite},
	})
	if err != nil {
		t.Fatal(err)
	}
	alice := apitest.LocalAlice()
	reports, err := f.Db.Jobs().CreateWith(ctx, model.Actor{Person: alice}, &model.Job{
		Namespace: gatewaytest.Namespace, Name: "reports", Owner: alice,
		Spec: model.JobSpec{DisplayName: "reports", Template: "tok", Engine: "command", Command: []string{"python", "report.py"}},
	}, store.JobExtras{Connectors: &model.JobConnectors{
		Calls: []model.JobConnectorCall{{Tool: "fake__echo", ConnectorID: conn.ID, ConnectorURL: conn.URL, Mode: "read"}},
		Plan:  "plan-reports", ApprovedBy: alice, ApprovedAt: time.Now(), OwnerEmail: "alice@example.com",
	}})
	if err != nil {
		t.Fatal(err)
	}
	mint := func(tk token.Token) string {
		t.Helper()
		text, _, err := f.Tokens.Create(ctx, model.Actor{System: model.SystemController}, tk)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	appToken := func(app *model.App, short string) string {
		return mint(token.Token{Name: short, Owner: alice, Scope: token.ScopeReadWrite,
			App: &token.App{Namespace: app.Namespace, Name: app.ObjectName(), Short: short}})
	}
	bob := apitest.PersonID("bob")
	return &jobPlans{
		mcpFixture: &mcpFixture{Fixture: f, url: s.URL, alice: cookie},
		conn:       conn,
		pi:         appToken(piApp, "pi"), mo: appToken(moApp, "mo"), app: appToken(plain, "agent"),
		jobAPI:     mint(token.Token{Name: "job reports", Owner: alice, Scope: token.ScopeReadWrite, Job: reports.ID}),
		jobConns:   mint(token.Token{Name: "reports.job-connectors", Owner: alice, Scope: token.ScopeConnectors, Job: reports.ID}),
		aliceToken: mint(token.Token{Name: "laptop", Owner: alice, Scope: token.ScopeReadWrite}),
		bobToken:   mint(token.Token{Name: "laptop", Owner: bob, Scope: token.ScopeReadWrite}),
	}
}

// jobForm is the jobs form of a new scheduled command job named name on
// template tpl that binds nothing.
func jobForm(name, tpl string) string {
	return `{"displayName": "` + name + `", "template": "` + tpl + `", "engine": "command", "command": "python sync.py", ` +
		`"schedule": {"cron": "0 6 * * *", "timeZone": "UTC"}, "env": []}`
}

// jobPlanBody is the POST /api/plans body of a job-connectors proposal from
// source that makes job target with the jobs form job, calling fake__echo.
func jobPlanBody(t *testing.T, source, target, job string) string {
	t.Helper()
	param, err := json.Marshal(map[string]any{"job": json.RawMessage(job), "calls": []string{"fake__echo"}})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"source": source, "proposal": actions.Proposal{
		Action: actions.JobConnectors, Target: target, Params: map[string]string{"job": string(param)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// proposeJob posts a job-connectors proposal of target with tok.
func (f *jobPlans) proposeJob(t *testing.T, tok, target, job string) *httptest.ResponseRecorder {
	t.Helper()
	return f.Bearer("POST", "/api/plans", jobPlanBody(t, "mcp:agent", target, job), tok, nil)
}

// storedJob is owner's job name; the zero job when there is none.
func (f *jobPlans) storedJob(t *testing.T, owner, name string) model.Job {
	t.Helper()
	j, err := f.Db.Jobs().GetByOwnerName(context.Background(), owner, name)
	if errors.Is(err, store.ErrNotFound) {
		return model.Job{}
	}
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// A coding agent's app token proposes a job that calls a connector at
// POST /api/plans (201) and nothing is written; only its owner in the
// browser approves it, which writes the job and its grant together, with
// the agent's mark on both. A token, the owner's own or the agent's, is
// refused the approval, and nothing is written.
func TestAnAgentsJobPlanIsWrittenOnlyWhenItsOwnerApprovesInTheBrowser(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		approve func(f *jobPlans, id string) *httptest.ResponseRecorder
		want    int
		written bool
	}{
		{"the owner in the browser", func(f *jobPlans, id string) *httptest.ResponseRecorder {
			return f.Do("POST", "/api/plans/"+id+"/approve", "", f.alice)
		}, http.StatusOK, true},
		{"the owner's own token", func(f *jobPlans, id string) *httptest.ResponseRecorder {
			return f.Bearer("POST", "/api/plans/"+id+"/approve", "", f.aliceToken, nil)
		}, http.StatusForbidden, false},
		{"the agent's token", func(f *jobPlans, id string) *httptest.ResponseRecorder {
			return f.Bearer("POST", "/api/plans/"+id+"/approve", "", f.pi, nil)
		}, http.StatusForbidden, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newJobPlans(t)
			w := f.proposeJob(t, f.pi, "nightly-sync", jobForm("Nightly sync", "lab"))
			if w.Code != http.StatusCreated {
				t.Fatalf("propose: %d %s", w.Code, w.Body)
			}
			p := apitest.Decode[apitest.PlanJSON](t, w)
			if p.State != plans.Pending || p.Planned.Action != actions.JobConnectors || p.RequestedBy.App != "pi" {
				t.Fatalf("plan %+v", p)
			}
			if j := f.storedJob(t, apitest.LocalAlice(), "nightly-sync"); j.ID != "" {
				t.Fatalf("proposing wrote the job %+v", j)
			}
			w = tc.approve(f, p.ID)
			if w.Code != tc.want {
				t.Fatalf("approve: %d %s, want %d", w.Code, w.Body, tc.want)
			}
			j := f.storedJob(t, apitest.LocalAlice(), "nightly-sync")
			if !tc.written {
				if j.ID != "" {
					t.Fatalf("the job was written: %+v", j)
				}
				return
			}
			if got := apitest.Decode[apitest.PlanJSON](t, w); got.State != plans.Applied {
				t.Fatalf("approved plan %+v", got)
			}
			g := j.Connectors
			if j.ID == "" || g == nil {
				t.Fatalf("job %+v", j)
			}
			want := []model.JobConnectorCall{{Tool: "fake__echo", ConnectorID: f.conn.ID, ConnectorURL: f.conn.URL, Mode: "read"}}
			if j.MadeBy != "pi" || g.ProposedBy != "pi" || g.Plan != plans.StoredID(p.ID) || g.ApprovedBy != apitest.LocalAlice() ||
				len(g.Calls) != 1 || g.Calls[0] != want[0] {
				t.Fatalf("job made by %q, grant %+v", j.MadeBy, g)
			}
		})
	}
}

// The job-connectors action takes the agent's trust from the token it
// came with, as the gateway reads it: an agent its owner does not trust
// cannot propose a job whose runs get an API token (403); one she trusts
// can.
func TestOnlyATrustedAgentProposesAJobWhoseRunsGetAnAPIToken(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		trusted bool
		want    int
		title   string
	}{
		{"an agent its owner does not trust", false, http.StatusForbidden, reasons.Msg(reasons.MsgJobPlanAgentAPIToken, "tok")},
		{"an agent its owner trusts", true, http.StatusCreated, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newJobPlans(t)
			if tc.trusted {
				if w := f.Do("PUT", "/api/workspaces/mo/trust", `{"trusted":true,"hours":1}`, f.alice); w.Code != http.StatusOK {
					t.Fatalf("trust mo: %d %s", w.Code, w.Body)
				}
			}
			w := f.proposeJob(t, f.mo, "nightly-sync", jobForm("Nightly sync", "tok"))
			if w.Code != tc.want {
				t.Fatalf("propose: %d %s, want %d", w.Code, w.Body, tc.want)
			}
			if tc.title != "" {
				if got := apitest.Decode[apitest.Problem](t, w).Title; got != tc.title {
					t.Fatalf("title %q, want %q", got, tc.title)
				}
			}
		})
	}
}

// A job's own tokens, an app's token that is no coding agent's, and a
// browser session cannot propose a job that calls connectors (Q20, Journey
// 6): each is 403 and no plan is stored.
func TestOnlyAPersonsTokenOrTheirCodingAgentProposesAJobPlan(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		do    func(f *jobPlans, body string) *httptest.ResponseRecorder
		title string // "" when only the status is the action's
	}{
		{"the job's own API token", func(f *jobPlans, body string) *httptest.ResponseRecorder {
			return f.Bearer("POST", "/api/plans", body, f.jobAPI, nil)
		}, reasons.Msg(reasons.MsgJobPlanTokenRefused)},
		{"the job's connectors token", func(f *jobPlans, body string) *httptest.ResponseRecorder {
			return f.Bearer("POST", "/api/plans", body, f.jobConns, nil)
		}, reasons.Msg(reasons.MsgTokenConnectorsOnly)},
		{"an app's token that is no coding agent's", func(f *jobPlans, body string) *httptest.ResponseRecorder {
			return f.Bearer("POST", "/api/plans", body, f.app, nil)
		}, reasons.Msg(reasons.MsgJobPlanTokenRefused)},
		{"a browser session", func(f *jobPlans, body string) *httptest.ResponseRecorder {
			return f.Do("POST", "/api/plans", body, f.alice)
		}, reasons.Msg(reasons.MsgConnectorForAgents)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newJobPlans(t)
			w := tc.do(f, jobPlanBody(t, "palette", "reports", jobForm("reports", "tok")))
			if w.Code != http.StatusForbidden {
				t.Fatalf("propose: %d %s", w.Code, w.Body)
			}
			if got := apitest.Decode[apitest.Problem](t, w).Title; tc.title != "" && got != tc.title {
				t.Fatalf("title %q, want %q", got, tc.title)
			}
			if list := apitest.Decode[[]apitest.PlanJSON](t, f.Do("GET", "/api/plans", "", f.alice)); len(list) != 0 {
				t.Fatalf("plans stored: %+v", list)
			}
		})
	}
}

// One person proposes at most five job plans at once, then one more every
// 10 s: the sixth is 429 with Retry-After and is not stored, whichever of
// her tokens sends it. Another person's proposals are not held by it.
func TestJobPlansAreLimitedPerPerson(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		sixth   func(f *jobPlans) string // the token of the sixth proposal
		target  string
		form    string
		limited bool
	}{
		{"the same token", func(f *jobPlans) string { return f.pi }, "nightly-sync", jobForm("Nightly sync", "lab"), true},
		{"another token of hers", func(f *jobPlans) string { return f.aliceToken }, "nightly-sync", jobForm("Nightly sync", "lab"), true},
		{"another person's token", func(f *jobPlans) string { return f.bobToken }, "bob-sync", jobForm("Bob sync", "lab"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newJobPlans(t)
			for i := range 5 {
				if w := f.proposeJob(t, f.pi, "nightly-sync", jobForm("Nightly sync", "lab")); w.Code != http.StatusCreated {
					t.Fatalf("proposal %d: %d %s", i+1, w.Code, w.Body)
				}
			}
			w := f.proposeJob(t, tc.sixth(f), tc.target, tc.form)
			if !tc.limited {
				if w.Code != http.StatusCreated {
					t.Fatalf("sixth proposal: %d %s", w.Code, w.Body)
				}
			} else {
				if w.Code != http.StatusTooManyRequests || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgJobPlanTooOften) {
					t.Fatalf("sixth proposal: %d %s", w.Code, w.Body)
				}
				if s, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || s < 1 || s > 11 {
					t.Fatalf("Retry-After %q", w.Header().Get("Retry-After"))
				}
			}
			if list := apitest.Decode[[]apitest.PlanJSON](t, f.Do("GET", "/api/plans", "", f.alice)); len(list) != 5 {
				t.Fatalf("alice has %d plans, want 5", len(list))
			}
		})
	}
}

// The job-connectors action is hidden: no generic propose tool is offered
// for it on /mcp, while the other actions' are, to a coding agent's token
// or a person's own.
func TestTheJobActionIsNoProposeToolOfItsOwn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		tok  func(f *jobPlans) string
	}{
		{"a coding agent's token", func(f *jobPlans) string { return f.pi }},
		{"a person's own token", func(f *jobPlans) string { return f.aliceToken }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newJobPlans(t)
			names := toolNames(t, f.mcpFixture, tc.tok(f))
			if names[actions.JobConnectors+"_workspace"] {
				t.Fatalf("tools offer %s_workspace", actions.JobConnectors)
			}
			proposes := 0
			for n := range names {
				if strings.HasSuffix(n, "_workspace") {
					proposes++
				}
			}
			if proposes == 0 {
				t.Fatalf("no propose tool at all: %v", names)
			}
		})
	}
}

// With connectors off the job action is still found, and answers 409 that
// connectors are off rather than that no such change exists, to a coding
// agent's token and a person's own.
func TestAJobPlanWhileConnectorsAreOffSaysSo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		tok  func(app *model.App) token.Token
	}{
		{"a coding agent's token", func(app *model.App) token.Token {
			return token.Token{Name: "pi", Owner: apitest.LocalAlice(), Scope: token.ScopeReadWrite,
				App: &token.App{Namespace: app.Namespace, Name: app.ObjectName(), Short: "pi"}}
		}},
		{"a person's own token", func(*model.App) token.Token {
			return token.Token{Name: "laptop", Owner: apitest.LocalAlice(), Scope: token.ScopeReadWrite}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pi := apitest.AgentTemplate()
			pi.Name, pi.Spec.AgentDeploy, pi.Spec.AgentModel, pi.Spec.Category = "pi", true, true, model.CategoryAgents
			piApp := gatewaytest.Workspace("pi", apitest.LocalAlice(), "pi")
			piApp.Template = "pi"
			f := apitest.New(t, apitest.Options{}, pi, piApp, apitest.JobTemplateObj())
			_ = f.LoginAlice()
			text, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, tc.tok(piApp))
			if err != nil {
				t.Fatal(err)
			}
			w := f.Bearer("POST", "/api/plans", jobPlanBody(t, "mcp:pi", "nightly-sync", jobForm("Nightly sync", "lab")), text, nil)
			if w.Code != http.StatusConflict || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgConnectorsOff) {
				t.Fatalf("propose: %d %s", w.Code, w.Body)
			}
		})
	}
}
