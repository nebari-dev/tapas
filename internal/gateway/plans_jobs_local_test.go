//go:build local

package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// A javo built with the tag local leaves the connector broker out, so it
// offers no job-connectors action: a proposal of it is a change that
// cannot be asked for here (422), from a coding agent's token or a
// person's own, and no plan is stored.
func TestALocalBuildOffersNoJobConnectorsAction(t *testing.T) {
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
			alice := f.LoginAlice()
			text, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, tc.tok(piApp))
			if err != nil {
				t.Fatal(err)
			}
			job := `{"job": {"displayName": "Nightly sync", "template": "lab", "engine": "command", "command": "python sync.py"}, "calls": ["fake__echo"]}`
			body, err := json.Marshal(map[string]any{"source": "mcp:pi", "proposal": actions.Proposal{
				Action: actions.JobConnectors, Target: "nightly-sync", Params: map[string]string{"job": job},
			}})
			if err != nil {
				t.Fatal(err)
			}
			w := f.Bearer("POST", "/api/plans", string(body), text, nil)
			if w.Code != http.StatusUnprocessableEntity || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgActionNotAllowed) {
				t.Fatalf("propose: %d %s", w.Code, w.Body)
			}
			if list := apitest.Decode[[]apitest.PlanJSON](t, f.Do("GET", "/api/plans", "", alice)); len(list) != 0 {
				t.Fatalf("plans stored: %+v", list)
			}
		})
	}
}
