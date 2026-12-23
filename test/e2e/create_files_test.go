//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// An MCP client that cannot write to the home (Claude on the web) proposes
// a static site together with its one page: nothing is in the home until
// the person approves, then the page is in deploys/<name> and the app
// serves it.
func TestAClientProposesAnAppWithItsFiles(t *testing.T) {
	t.Parallel()
	s := newUser(t)
	tok := s.newAPIToken("e2e client", "propose")
	hc := newClient(t)
	hc.Jar = nil
	hc.Transport = tokenTransport{token: tok.Token, next: hc.Transport}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "e2e-client", Version: "1"}, nil).
		Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: uiBase() + "/mcp", HTTPClient: hc, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	marker := fmt.Sprintf("page-from-the-plan-%d", time.Now().UnixNano()%100000)
	// Larger than any other request may be (MCP's own 4 MiB).
	padding := "<!-- " + strings.Repeat("x", 5<<20) + " -->"
	files, _ := json.Marshal(map[string]string{"index.html": "<!doctype html><title>Plan</title>" + padding + "<h1>" + marker + "</h1>"})
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "propose_plan", Arguments: map[string]any{
		"action": "create-app", "target": "Plan page", "params": map[string]any{"template": "static-site", "files": string(files)},
	}})
	if err != nil || res.IsError {
		t.Fatalf("propose_plan: %v %+v", err, res)
	}
	var proposed struct{ PlanID, State string }
	_ = json.Unmarshal([]byte(res.Content[0].(*sdk.TextContent).Text), &proposed)
	if proposed.State != "awaiting_approval" {
		t.Fatalf("proposed %+v", proposed)
	}
	// Nothing written yet: the folder is not there (or the home is still opening).
	if resp, body := s.do(http.MethodGet, "/api/files?path=deploys/plan-page", nil); resp.StatusCode == http.StatusOK {
		t.Fatalf("the folder exists before approval: %s", body)
	}

	var plan struct{ State, Error string }
	s.json(http.MethodPost, "/api/plans/"+proposed.PlanID+"/approve", nil, http.StatusOK, &plan)
	if plan.State != "applied" {
		t.Fatalf("plan %+v", plan)
	}
	var a struct {
		app
		File string
	}
	s.json(http.MethodGet, "/api/workspaces/plan-page", nil, http.StatusOK, &a)
	t.Cleanup(func() { s.do(http.MethodDelete, "/api/workspaces/"+a.Name, nil) })
	if a.File != "deploys/plan-page/index.html" {
		t.Fatalf("the app opens %q", a.File)
	}
	// The app serves the page it copies from that file of the home.
	s.waitFor(a.Name, 5*time.Minute, func(a app) bool { return a.Phase == "Running" })
	s.waitPage(a.URL, marker, time.Minute)
}
