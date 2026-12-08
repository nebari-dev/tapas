package broker

import (
	"context"
	"encoding/json"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/reasons"
)

// checkPolicy asks the policy about a call. An agent's read is asked in
// the read phase, and require_approval makes it a write; an agent's write
// is asked when it is planned. A plan may be made when the policy allows
// it or asks for approval; an approved plan is applied only when the
// policy allows it then, told of the approval. A scheduled job's call is
// told by its job, run and grant, and require_approval denies it: nobody
// is there to approve. A deny ends the call with
// the policy's reason.
func (b *Broker) checkPolicy(ctx context.Context, c *call) *sdk.CallToolResult {
	if c.phase == phaseCall && c.mode != connectors.ToolRead {
		return nil
	}
	in, ok := c.policyInput()
	if !ok {
		c.decision = policy.Decision{Effect: policy.Deny}
		return errorResult(c, outcomeDeniedPolicy, serverError)
	}
	d := policy.Evaluate(ctx, b.c.Policy, in)
	c.decision = d
	switch {
	case d.Effect == policy.Allow:
		return nil
	case d.Effect == policy.RequireApproval && c.job != nil:
		// Nobody is there to approve a job's call: it never becomes a plan.
		d.Reason = reasons.Msg(reasons.MsgConnectorJobNeedsApproval)
	case d.Effect == policy.RequireApproval && c.phase == phaseCall:
		c.mode = connectors.ToolWrite
		return nil
	case d.Effect == policy.RequireApproval && c.phase == phasePlan:
		return nil
	case d.Effect == policy.RequireApproval:
		d.Reason = "it asks for approval again when the change is made"
	}
	return deniedByPolicy(c, reasons.Msg(reasons.MsgConnectorDeniedByPolicy, strings.TrimRight(d.Reason, ".")))
}

// DeniedOutcome is the outcome in the structured content of a call the
// policy denied, so a client can tell it from a call that failed without
// reading its text: {"outcome": "denied_policy", "message": the text}.
const DeniedOutcome = outcomeDeniedPolicy

// deniedByPolicy is the tool error of a call the policy denied, with text
// and its structured mark. A policy that cannot be asked denies too (fail
// closed), so it is marked the same way.
func deniedByPolicy(c *call, text string) *sdk.CallToolResult {
	res := errorResult(c, outcomeDeniedPolicy, text)
	res.StructuredContent = map[string]any{"outcome": DeniedOutcome, "message": text}
	return res
}

// policyInput is c as the policy sees it; false when an approved call's
// record of who proposed it is missing or cannot be read.
func (c *call) policyInput() (policy.Input, bool) {
	in := policy.Input{
		Checkpoint: policy.CheckpointToolCall,
		Phase:      map[phase]policy.Phase{phaseCall: policy.PhaseRead, phasePlan: policy.PhasePropose, phaseApply: policy.PhaseApply}[c.phase],
		Who:        policy.Who{Person: c.caller.Principal.ID, Groups: c.caller.Principal.Groups},
		Agent:      agentOf(c.caller),
		Where:      policy.Where{Connector: c.conn.Slug, Tool: c.tool, Mode: string(c.mode)},
		What:       policy.What{Arguments: c.args},
	}
	if c.phase == phaseApply {
		// The owner approves in the browser: the agent is the one that
		// proposed the call, as recorded when it was planned. A plan with
		// no such record (made before it was kept) is not applied.
		in.Agent = policy.Agent{}
		if json.Unmarshal([]byte(c.proposer), &in.Agent) != nil {
			return policy.Input{}, false
		}
		in.Approval = &policy.Approval{Plan: c.plan, By: c.caller.Principal.ID}
	}
	if c.job != nil {
		jobInput(&in, c.job, c.caller.Token.ID)
	}
	return in, true
}

// agentOf is what made a call for caller.
func agentOf(caller connectors.Caller) policy.Agent {
	a := policy.Agent{Kind: policy.AgentPerson, Name: caller.Agent, Token: caller.Token.ID}
	if caller.AgentApp {
		a.Kind = policy.AgentCoding
	}
	if app := caller.Token.App; app != nil {
		a.App = app.Name
	}
	return a
}
