package gateway_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// A run of an installed workflow whose owner accepted, at install, that it
// uses a model reaches the model endpoint with its run token, as its owner.
// A copy that did not declare it, and a job with only a call list, do not:
// a run token reaches a model only by that acceptance.
func TestARunTokenReachesTheModelOnlyForACopyThatUsesOne(t *testing.T) {
	t.Parallel()
	if token.ModelRoute != agentproxy.Route {
		t.Fatalf("token.ModelRoute %q is not the model endpoint %q", token.ModelRoute, agentproxy.Route)
	}
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	t.Cleanup(up.Close)
	p := &agentproxy.Proxy{Upstream: apitest.FixedUpstream(agentproxy.Upstream{BaseURL: up.URL, APIKey: "sk-admin", Model: "m"}), MaxRequestBytes: 1 << 20}
	f := apitest.New(t, apitest.Options{AgentModel: p}, apitest.JobTemplateObj())
	f.LoginAlice()
	alice := apitest.LocalAlice()
	ctx := context.Background()
	runToken := func(name string, extras store.JobExtras, engine string) string {
		t.Helper()
		spec := model.JobSpec{Template: "lab", Engine: engine, Source: model.JobSource{Path: "Workflows/" + name + "/v1"}, Command: []string{"run"}}
		if engine == "command" {
			spec = model.JobSpec{Template: "lab", Engine: engine, Command: []string{"python", "x.py"}}
		}
		job, err := f.Db.Jobs().CreateWith(ctx, model.Actor{Person: alice}, &model.Job{Namespace: gatewaytest.Namespace, Name: name, Owner: alice, Spec: spec}, extras)
		if err != nil {
			t.Fatal(err)
		}
		text, _, err := f.Tokens.Create(ctx, model.Actor{System: model.SystemController}, token.Token{Name: name + ".job-connectors", Owner: alice, Scope: token.ScopeConnectors, Job: job.ID})
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	uses := runToken("talk", store.JobExtras{Installed: &model.JobInstalled{Workflow: "w-1", Version: 1, Model: true}}, model.EngineWorkflow)
	quiet := runToken("quiet", store.JobExtras{Installed: &model.JobInstalled{Workflow: "w-2", Version: 1}}, model.EngineWorkflow)
	calling := runToken("nightly", store.JobExtras{Connectors: &model.JobConnectors{
		Calls: []model.JobConnectorCall{{Tool: "fake__echo", ConnectorID: "c-1", ConnectorURL: "https://mcp.example/fake", Mode: "read"}},
		Plan:  "p-1", ApprovedBy: alice, ApprovedAt: time.Now(), OwnerEmail: "alice@example.com",
	}}, "command")
	path, body := agentproxy.Route+"/chat/completions", `{"model":"m","messages":[]}`
	if w := f.Bearer("POST", path, body, uses, nil); w.Code != http.StatusOK {
		t.Fatalf("the copy that uses a model: %d %s", w.Code, w.Body)
	}
	for what, tok := range map[string]string{"a copy that did not declare it": quiet, "a job with a call list": calling} {
		if w := f.Bearer("POST", path, body, tok, nil); w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d %s", what, w.Code, w.Body)
		}
	}
	// The run token still reaches nothing else under /api/ai.
	if w := f.Bearer("GET", "/api/ai/agent", "", uses, nil); w.Code != http.StatusForbidden {
		t.Errorf("GET /api/ai/agent with the run token: %d", w.Code)
	}
	if calls != 1 {
		t.Errorf("the provider was called %d times, want once", calls)
	}
}
