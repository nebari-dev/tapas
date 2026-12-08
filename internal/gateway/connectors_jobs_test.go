//go:build !local

package gateway_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/httpx"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// runTransport adds a bearer token and, when set, the run header to every
// request, as the agent helper in a job's run pod does.
type runTransport struct{ token, run string }

func (b runTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	if b.run != "" {
		r.Header.Set(connectors.JobRunHeader, b.run)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func (f *mcpFixture) connectRun(t *testing.T, tok, run string) *sdk.ClientSession {
	t.Helper()
	c := sdk.NewClient(&sdk.Implementation{Name: "helper", Version: "1"}, nil)
	cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{
		Endpoint: f.url + "/mcp", HTTPClient: &http.Client{Transport: runTransport{tok, run}}, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// End to end: alice's job is granted github's echo; its connectors token
// with a going run's header calls it through /mcp with alice's own
// connection, and nothing else. A job token of the template's scope is
// refused (D15). Once alice disconnects, the call answers not connected,
// and the run's calls show it.
func TestAJobsRunCallsItsGrantedToolAsItsOwner(t *testing.T) {
	t.Parallel()
	// The template gives the job's runs a read token too.
	tpl := apitest.JobTemplateObj()
	tpl.Spec.APIToken, tpl.Spec.MaxAPIAccess = true, model.APIAccessRead
	af := apitest.New(t, apitest.Options{
		Mcp: true, Connectors: true, PublicURL: "https://tapas.example.org", ConnectorInternalHosts: []string{"127.0.0.1"},
		ConnectorHTTP: httpx.Guard{}.Client(),
	}, tpl)
	s := httptest.NewServer(af.Srv)
	t.Cleanup(s.Close)
	f := &mcpFixture{Fixture: af, url: s.URL, alice: af.LoginAlice()}
	ctx := context.Background()
	as := connectorstest.NewAuthServer(t)
	gh := connectorstest.NewOAuthConnector(t, as)
	conn, err := f.Connectors.Create(ctx, model.Actor{Person: "admin"}, registry.Input{
		Slug: "github", Name: "GitHub", URL: gh.URL, Enabled: true, AllowedGroups: []string{"*"},
		ClientID: connectorstest.ClientID, ClientSecret: connectorstest.ClientSecret,
		ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolRead, "post": connectors.ToolRead},
	})
	if err != nil {
		t.Fatal(err)
	}
	complete(t, f, signIn(t, f, as, "/api/connectors/"+conn.ID+"/connect", f.alice), f.alice, http.StatusOK)

	in := &model.Job{
		Namespace: gatewaytest.Namespace, Name: "nightly", Owner: apitest.LocalAlice(),
		Spec: model.JobSpec{
			DisplayName: "nightly", Template: "lab", Engine: "papermill", Source: model.JobSource{Path: "reviews.ipynb"},
			Connectors: []model.JobConnectorGrant{{Connector: "github", Tools: []string{"echo"}}},
		},
	}
	in.ApplyDefaults()
	job, err := f.Db.Jobs().Create(ctx, model.Actor{Person: apitest.LocalAlice()}, in)
	if err != nil {
		t.Fatal(err)
	}
	run, err := f.Db.Jobs().RecordRun(ctx, model.Run{JobID: job.ID, Handle: "nightly-7", Trigger: "schedule", Outcome: model.RunOutcomeRunning, StartTime: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	jobToken := func(scope token.Scope) string {
		text, _, err := f.Tokens.Create(ctx, model.Actor{System: model.SystemController}, token.Token{
			Name: "job nightly", Owner: apitest.LocalAlice(), Scope: scope, Job: job.ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	tok := jobToken(token.ScopeConnectors)

	cs := f.connectRun(t, tok, "nightly-7")
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != 1 || list.Tools[0].Name != "github__echo" {
		t.Fatalf("job's tools %+v", list.Tools)
	}
	if res, text := callTool(t, cs, "github__echo", map[string]any{"q": "is:open"}); res.IsError || text != `{"q":"is:open"}` {
		t.Fatalf("granted call: %v %q", res.IsError, text)
	}
	stored, err := f.Vault.Token(ctx, conn, apitest.LocalAlice())
	if err != nil {
		t.Fatal(err)
	}
	if calls := gh.Calls(); len(calls) != 1 || calls[0].Bearer != stored {
		t.Fatalf("calls %+v", calls)
	}

	notFound := reasons.Msg(reasons.MsgConnectorToolNotFound)
	for _, c := range []struct {
		why, run, tool string
	}{
		{"not granted", "nightly-7", "github__post"},
		{"own tool", "nightly-7", "list_jobs"},
		{"no run header", "", "github__echo"},
		{"another run", "nightly-8", "github__echo"},
	} {
		if res, text := callTool(t, f.connectRun(t, tok, c.run), c.tool, map[string]any{}); !res.IsError || text != notFound {
			t.Fatalf("%s: %v %q", c.why, res.IsError, text)
		}
	}
	// The job's template token is refused as before (D15).
	res, text := callTool(t, f.connectRun(t, jobToken(token.ScopeRead), "nightly-7"), "github__echo", map[string]any{})
	if !res.IsError || text != reasons.Msg(reasons.MsgConnectorNotForAppTokens) {
		t.Fatalf("read job token: %v %q", res.IsError, text)
	}
	if n := len(gh.Calls()); n != 1 {
		t.Fatalf("refused calls reached the connector: %d calls", n)
	}

	if w := f.Do("DELETE", "/api/connectors/"+conn.ID+"/connection", "", f.alice); w.Code != http.StatusNoContent {
		t.Fatalf("disconnect: %d %s", w.Code, w.Body)
	}
	if res, text := callTool(t, cs, "github__echo", map[string]any{}); !res.IsError || !strings.Contains(text, "/settings/connections") {
		t.Fatalf("after disconnect: %v %q", res.IsError, text)
	}
	got, err := f.Db.Jobs().RunToolCalls(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	counted := map[string]int64{}
	for _, c := range got {
		counted[c.Connector+"."+c.Tool+":"+c.Outcome] = c.Calls
	}
	if counted["github.echo:ok"] != 1 || counted["github.echo:not_connected"] != 1 || len(counted) != 2 {
		t.Fatalf("run's calls %v", counted)
	}
}
