//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
)

// fakeRules deny echoing a secret and hold echoing "hold" for approval.
const fakeRules = `package tapas.rules.fake

# METADATA
# title: No secrets
# description: Text marked secret stays inside the company.
deny contains rego.metadata.rule() if input.what.arguments.text == "secret"

# METADATA
# title: Holds are approved
# description: A held echo needs its owner's approval.
require_approval contains rego.metadata.rule() if {
	input.where.tool == "echo"
	input.what.arguments.text == "hold"
	not input.approval
}
`

// newPolicyFixture is a gateway with the fake connector for everyone and
// the rules files in a directory of their own, loaded once.
func newPolicyFixture(t *testing.T, files map[string]string) (*mcpFixture, *connectorstest.Connector, string) {
	t.Helper()
	dir := t.TempDir()
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fake := connectorstest.NewConnector(t, "tok-fake")
	af := apitest.New(t, apitest.Options{
		Mcp: true, Connectors: true, ConnectorInternalHosts: []string{"127.0.0.1"}, ConnectorRules: dir,
		ConnectorTokens: connectorstest.StaticToken("tok-fake"), ConnectorHTTP: &http.Client{}, PublicURL: "https://tapas.example.org",
	})
	s := httptest.NewServer(af.Srv)
	t.Cleanup(s.Close)
	f := &mcpFixture{Fixture: af, url: s.URL, alice: af.LoginAlice()}
	if _, err := f.Connectors.Create(context.Background(), model.Actor{Person: "admin"}, registry.Input{
		Slug: "fake", Name: "Fake", URL: fake.URL, Enabled: true,
		AllowedGroups: []string{"*"}, ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolRead},
	}); err != nil {
		t.Fatal(err)
	}
	return f, fake, dir
}

// lastCall is the newest connector.call row's detail.
func lastCall(t *testing.T, f *mcpFixture) map[string]any {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(lastCallRow(t, f).Detail, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// Through /mcp: a call the rules allow is made, one they deny never
// reaches the connector and the agent is told why, and one they hold
// becomes a plan that is made once its owner approves it. Each decision is
// in the audit log with the rules and their revision.
func TestRulesDecideConnectorCallsThroughMCP(t *testing.T) {
	t.Parallel()
	f, fake, _ := newPolicyFixture(t, map[string]string{"fake.rego": fakeRules})
	rev := f.ConnectorPolicy.Revision()
	cs := f.connect(t, f.NewToken(f.alice, `{"name":"agent","scope":"propose"}`).Token)

	res, text := callTool(t, cs, "fake__echo", map[string]any{"text": "hi"})
	if res.IsError || text != `{"text":"hi"}` {
		t.Fatalf("allowed: %v %q", res.IsError, text)
	}
	if d := lastCall(t, f); d["outcome"] != "ok" || d["policy"] != "allow" || d["policyRevision"] != rev {
		t.Fatalf("allowed row %v", d)
	}

	res, text = callTool(t, cs, "fake__echo", map[string]any{"text": "secret"})
	if !res.IsError || text != "Not allowed by the platform's policy: Text marked secret stays inside the company." {
		t.Fatalf("denied: %v %q", res.IsError, text)
	}
	if n := len(fake.Calls()); n != 1 {
		t.Fatalf("a denied call reached the connector: %d calls", n)
	}
	if d := lastCall(t, f); d["outcome"] != "denied_policy" || d["policy"] != "deny" || d["policyRevision"] != rev ||
		!jsonEqual(d["policyRules"], []string{"No secrets"}) {
		t.Fatalf("denied row %v", d)
	}

	res, text = callTool(t, cs, "fake__echo", map[string]any{"text": "hold"})
	var held struct{ PlanID, State string }
	if res.IsError || json.Unmarshal([]byte(text), &held) != nil || held.State != "awaiting_approval" {
		t.Fatalf("held: %v %q", res.IsError, text)
	}
	if n := len(fake.Calls()); n != 1 {
		t.Fatalf("a held call reached the connector: %d calls", n)
	}
	if d := lastCall(t, f); d["outcome"] != "proposed" || d["policy"] != "require_approval" || !jsonEqual(d["policyRules"], []string{"Holds are approved"}) {
		t.Fatalf("held row %v", d)
	}
	w := f.Do("POST", "/api/plans/"+held.PlanID+"/approve", "", f.alice)
	if w.Code != http.StatusOK || apitest.Decode[apitest.PlanJSON](t, w).State != plans.Applied {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	calls := fake.Calls()
	if len(calls) != 2 || calls[1].Tool != "echo" || string(calls[1].Arguments) != `{"text":"hold"}` {
		t.Fatalf("calls %+v", calls)
	}
	if d := lastCall(t, f); d["outcome"] != "ok" || d["policy"] != "allow" || d["plan"] != plans.StoredID(held.PlanID) {
		t.Fatalf("applied row %v", d)
	}
}

// Rules that do not load deny every call, with a reason; a broken change
// to good rules keeps them.
func TestBrokenRulesFailClosed(t *testing.T) {
	t.Parallel()
	f, fake, _ := newPolicyFixture(t, map[string]string{"fake.rego": "package tapas.rules.fake\n\ndeny contains if {"})
	cs := f.connect(t, f.NewToken(f.alice, `{"name":"agent","scope":"propose"}`).Token)
	res, text := callTool(t, cs, "fake__echo", map[string]any{"text": "hi"})
	if !res.IsError || !strings.Contains(text, "policy") || len(fake.Calls()) != 0 {
		t.Fatalf("broken rules: %v %q, calls %v", res.IsError, text, fake.Calls())
	}
	if d := lastCall(t, f); d["outcome"] != "denied_policy" || d["policy"] != "deny" {
		t.Fatalf("row %v", d)
	}

	g, gfake, dir := newPolicyFixture(t, map[string]string{"fake.rego": fakeRules})
	if err := os.WriteFile(filepath.Join(dir, "fake.rego"), []byte("package tapas.rules.fake\n\nbroken {"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := g.ConnectorPolicy.Reload(context.Background()); err == nil {
		t.Fatal("broken rules loaded")
	}
	gcs := g.connect(t, g.NewToken(g.alice, `{"name":"agent","scope":"propose"}`).Token)
	if res, text := callTool(t, gcs, "fake__echo", map[string]any{"text": "secret"}); !res.IsError || !strings.Contains(text, "stays inside") {
		t.Fatalf("after a broken reload: %v %q", res.IsError, text)
	}
	if res, _ := callTool(t, gcs, "fake__echo", map[string]any{"text": "hi"}); res.IsError || len(gfake.Calls()) != 1 {
		t.Fatalf("after a broken reload an allowed call failed: calls %v", gfake.Calls())
	}
}
