package jobs_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// overrideCallers is a gateway with alice's command job nightly, with a
// parameter region (default emea) and, when granted, an approved
// connector call; her coding agent pi and plain app helper; and the ways
// to run nightly: as alice in the browser, as a platform admin naming
// her (?owner=), and with her own token, helper's token or pi's.
type overrideCallers struct {
	*apitest.Fixture
	personal, app, agent string
}

func newOverrideCallers(t *testing.T, granted bool) *overrideCallers {
	t.Helper()
	ctx := context.Background()
	pi := gatewaytest.Workspace("pi", apitest.AliceID, "pi")
	pi.Template = "coder"
	helper := gatewaytest.Workspace("helper", apitest.AliceID, "helper")
	helper.Template = "agent"
	f := apitest.JobFixture(t, apitest.Options{
		People: []apitest.TestPerson{apitest.SignedIn("alice", time.Time{})},
	}, apitest.CodingAgentTemplate(), apitest.AgentTemplate(), pi, helper)
	var extras store.JobExtras
	if granted {
		conn, err := f.Db.Connectors().Create(ctx, model.Actor{Person: "admin"}, store.Connector{
			Slug: "github", Name: "github", URL: "https://mcp.example/github", Enabled: true,
			OAuthRegistration: "static", OAuthClientID: "client-github", ToolModes: map[string]string{"search_issues": "read"},
		}, func(string) ([]byte, error) { return nil, nil })
		if err != nil {
			t.Fatalf("create connector: %v", err)
		}
		extras.Connectors = &model.JobConnectors{
			Calls: []model.JobConnectorCall{{Tool: "github__search_issues", ConnectorID: conn.ID, ConnectorURL: conn.URL, Mode: "read"}},
			Plan:  "plan-1", ApprovedBy: apitest.AliceID, ApprovedAt: time.Now(), OwnerEmail: "alice@example.com",
		}
	}
	_, err := f.Db.Jobs().CreateWith(ctx, model.Actor{Person: apitest.AliceID}, &model.Job{
		Namespace: gatewaytest.Namespace, Name: "nightly", Owner: apitest.AliceID,
		Spec: model.JobSpec{DisplayName: "nightly", Template: "lab", Engine: "command", Command: []string{"python", "report.py"},
			Parameters: []model.JobParameter{{Name: "region", Type: "string", Default: "emea"}}},
	}, extras)
	if err != nil {
		t.Fatalf("create job: %v", err)
	}
	personal, _, err := f.Tokens.Create(ctx, model.Actor{System: model.SystemController},
		token.Token{Name: "laptop", Owner: apitest.AliceID, Scope: token.ScopeReadWrite})
	if err != nil {
		t.Fatal(err)
	}
	return &overrideCallers{
		Fixture: f, personal: personal,
		app: f.AppToken(helper, token.ScopeReadWrite), agent: f.AppToken(pi, token.ScopeReadWrite),
	}
}

// run starts nightly with body as who.
func (f *overrideCallers) run(who, body string) *httptest.ResponseRecorder {
	switch who {
	case "owner in the browser":
		return f.Do("POST", "/api/jobs/nightly/run", body, f.Session(apitest.AliceID))
	case "platform admin":
		return f.Do("POST", "/api/jobs/nightly/run?owner="+apitest.AliceID, body, f.Session("root-cccccccc", "javo-admins"))
	case "owner's own token":
		return f.Bearer("POST", "/api/jobs/nightly/run", body, f.personal, nil)
	case "an app's token":
		return f.Bearer("POST", "/api/jobs/nightly/run", body, f.app, nil)
	case "her coding agent's token":
		return f.Bearer("POST", "/api/jobs/nightly/run", body, f.agent, nil)
	}
	panic("no caller " + who)
}

// A job with a connector grant calls connectors with whatever values a run
// is given, so only its owner in the browser runs it with other parameter
// values (Q89); a platform admin, any token of hers and her coding agent
// are refused, and nothing is run. Run as saved, it runs for everyone
// who could before but her coding agent: the grant is a credential the job
// holds, so the agent leaves the job to her (envvars.AgentTarget). A job
// without a grant is unchanged.
func TestOnlyTheOwnerInTheBrowserRunsAGrantedJobWithOtherValues(t *testing.T) {
	t.Parallel()
	const other, saved, none = `{"parameters":{"region":"apac"}}`, `{"parameters":{"region":"emea"}}`, ""
	ownerSession := reasons.Msg(reasons.MsgJobRunValuesOwnerSession)
	agentNeedsPerson := reasons.Msg(reasons.MsgAgentNeedsPerson)
	for _, tc := range []struct {
		name    string
		granted bool
		who     string
		body    string
		want    int
		title   string // "" when only the status is checked
	}{
		{"the owner in the browser runs a granted job with other values", true, "owner in the browser", other, http.StatusCreated, ""},
		{"a platform admin cannot run a granted job with other values", true, "platform admin", other, http.StatusForbidden, ownerSession},
		{"the owner's own token cannot run a granted job with other values", true, "owner's own token", other, http.StatusForbidden, ownerSession},
		{"an app's token cannot run a granted job with other values", true, "an app's token", other, http.StatusForbidden, ownerSession},
		{"her coding agent cannot run a granted job with other values", true, "her coding agent's token", other, http.StatusForbidden, agentNeedsPerson},

		{"the owner in the browser runs a granted job as saved", true, "owner in the browser", none, http.StatusCreated, ""},
		{"a platform admin runs a granted job as saved", true, "platform admin", none, http.StatusCreated, ""},
		{"a platform admin runs a granted job with its saved values", true, "platform admin", saved, http.StatusCreated, ""},
		{"the owner's own token runs a granted job as saved", true, "owner's own token", none, http.StatusCreated, ""},
		{"an app's token runs a granted job as saved", true, "an app's token", none, http.StatusCreated, ""},
		{"her coding agent cannot run a granted job even as saved", true, "her coding agent's token", none, http.StatusForbidden, agentNeedsPerson},

		{"the owner in the browser runs a job without a grant with other values", false, "owner in the browser", other, http.StatusCreated, ""},
		{"a platform admin runs a job without a grant with other values", false, "platform admin", other, http.StatusCreated, ""},
		{"the owner's own token runs a job without a grant with other values", false, "owner's own token", other, http.StatusCreated, ""},
		{"an app's token runs a job without a grant with other values", false, "an app's token", other, http.StatusCreated, ""},
		{"her coding agent runs a job without a grant with other values", false, "her coding agent's token", other, http.StatusCreated, ""},
		{"her coding agent runs a job without a grant as saved", false, "her coding agent's token", none, http.StatusCreated, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newOverrideCallers(t, tc.granted)
			w := f.run(tc.who, tc.body)
			if w.Code != tc.want {
				t.Fatalf("run: %d %s, want %d", w.Code, w.Body, tc.want)
			}
			if tc.title != "" {
				if got := apitest.Decode[apitest.Problem](t, w).Title; got != tc.title {
					t.Fatalf("title %q, want %q", got, tc.title)
				}
			}
			job, err := f.Db.Jobs().GetByOwnerName(context.Background(), apitest.AliceID, "nightly")
			if err != nil {
				t.Fatal(err)
			}
			runs, err := f.Db.Jobs().Runs(context.Background(), job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if ran := len(runs) > 0; ran != (tc.want == http.StatusCreated) {
				t.Fatalf("runs %+v after %d", runs, w.Code)
			}
		})
	}
}
