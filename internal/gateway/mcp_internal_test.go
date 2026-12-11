//go:build !local

package gateway

import (
	"testing"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/authn"
)

// connectorCaller decides whether a token's app is a coding agent from its
// caps being non-zero (spec T5): every cap, and Agent and Chat set only
// beside Model as apps.AgentTokens sets them, keeps that decision, and
// zero caps are no agent.
func TestConnectorCallerDecidesAgentFromCaps(t *testing.T) {
	t.Parallel()
	tok := token.Token{ID: "t1", App: &token.App{Namespace: "ns", Name: "app-obj", Short: "my-app"}}
	for _, tc := range []struct {
		name      string
		caps      authn.AgentCaps
		wantAgent bool
		wantFrame bool
	}{
		{name: "zero caps"},
		{name: "deploy", caps: authn.AgentCaps{Deploy: true}, wantAgent: true},
		{name: "model", caps: authn.AgentCaps{Model: true}, wantAgent: true},
		{name: "trusted", caps: authn.AgentCaps{Trusted: true}, wantAgent: true},
		{name: "frames", caps: authn.AgentCaps{Frames: true}, wantAgent: true, wantFrame: true},
		{name: "model with agent", caps: authn.AgentCaps{Model: true, Agent: "pi"}, wantAgent: true},
		{name: "model with agent and chat", caps: authn.AgentCaps{Model: true, Agent: "pi", Chat: true}, wantAgent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := connectorCaller(authz.Principal{}, config.Roles{}, tok, tc.caps, nil)
			if c.AgentApp != tc.wantAgent || c.Frames != tc.wantFrame {
				t.Fatalf("AgentApp %v Frames %v, want %v %v", c.AgentApp, c.Frames, tc.wantAgent, tc.wantFrame)
			}
			wantName := ""
			if tc.wantAgent {
				wantName = "my-app"
			}
			if c.Agent != wantName {
				t.Fatalf("Agent %q, want %q", c.Agent, wantName)
			}
		})
	}
}
