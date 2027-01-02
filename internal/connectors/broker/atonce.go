package broker

import (
	"context"
	"encoding/json"
	"sync/atomic"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/consent"
)

// atOnce makes a write that internal/consent says needs no asking: the
// person's own agent asks for it, it reaches nobody but the person, and the
// org rules allow it with no approval to show. It answers the connector's
// own answer; nil leaves c to become a plan.
func (b *Broker) atOnce(ctx context.Context, c *call) *sdk.CallToolResult {
	by := consent.Asker{OwnAgent: c.caller.AgentApp && c.caller.Token.App != nil && c.caller.Token.Scope == token.ScopeReadWrite}
	onlyPerson := consent.Change{Action: actions.ConnectorCall, OnlyPerson: true}
	// A read the org rules want approved is a write by now, and asks. A
	// change through a shared account reaches everyone who shares it.
	if !consent.AtOnce(by, onlyPerson) || c.decision.Effect != "" || c.used.Shared() {
		return nil
	}
	d, ok := b.allowedUnasked(ctx, c)
	if !ok || !b.onlyPerson(ctx, c) {
		return nil
	}
	c.decision, c.atOnce = d, &atomic.Bool{}
	res := b.forward(ctx, c)
	if c.atOnce.Load() {
		// The connector wanted the person's confirmation and did nothing
		// without it: they are asked.
		c.decision, c.atOnce, c.outcome = policy.Decision{}, nil, ""
		return nil
	}
	return res
}

// allowedUnasked is whether the org rules allow c both as it is proposed
// and as it is made, told of no approval.
func (b *Broker) allowedUnasked(ctx context.Context, c *call) (policy.Decision, bool) {
	in, ok := c.policyInput()
	var d policy.Decision
	for _, p := range []policy.Phase{policy.PhasePropose, policy.PhaseApply} {
		in.Phase = p
		if ok {
			d, _ = b.orgDecision(ctx, in)
			ok = d.Effect == policy.Allow
		}
	}
	return d, ok
}

// onlyPerson is whether c reaches nobody but its person, looking at what it
// changes when the call alone does not tell. The look is a read of the
// agent's, checked and audited as one, that can never become a plan.
func (b *Broker) onlyPerson(ctx context.Context, c *call) bool {
	reach, look := consent.ReachOf(c.conn.CatalogID, c.tool, c.args, c.caller.Principal.Email)
	if reach != consent.Ask {
		return reach == consent.OnlyPerson
	}
	name, ok := connectors.JoinTool(c.conn.Slug, look.Tool)
	if !ok {
		return false
	}
	own := c.caller
	own.OwnOnly = true // c goes through the person's own account
	l := &call{caller: own, name: name, args: look.Args, started: b.c.Now(), look: true}
	res := b.record(ctx, l, b.run(ctx, l))
	return !res.IsError && look.OnlyPerson(answerJSON(res))
}

// answerJSON is a tool's answer as JSON: its structured content, else its
// text.
func answerJSON(res *sdk.CallToolResult) []byte {
	if res.StructuredContent != nil {
		b, _ := json.Marshal(res.StructuredContent) // read from JSON
		return b
	}
	return []byte(answerText(res))
}
