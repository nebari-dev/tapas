package broker

import (
	"context"
	"encoding/json"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// checkPolicy asks the policy about a call. An agent's read is asked in
// the read phase, and require_approval makes it a write; an agent's write
// is asked when it is planned. A plan may be made when the policy allows
// it or asks for approval; an approved plan is applied only when the
// policy allows it then, told of the approval. A deny ends the call with
// the policy's reason. A job's call is asked by checkJob.
func (b *Broker) checkPolicy(ctx context.Context, c *call) *sdk.CallToolResult {
	if c.job != nil {
		return b.checkJob(ctx, c)
	}
	if c.app != nil && c.phase == phaseCall {
		return b.checkApp(ctx, c)
	}
	if c.phase == phaseCall && c.mode != connectors.ToolRead {
		return nil
	}
	in, ok := c.policyInput()
	if !ok {
		c.decision = policy.Decision{Effect: policy.Deny}
		return errorResult(c, outcomeDeniedPolicy, serverError)
	}
	d, failed := b.orgDecision(ctx, in)
	c.decision, c.policyFailed = d, failed
	switch {
	case d.Effect == policy.Allow:
		return nil
	case d.Effect == policy.RequireApproval && c.phase == phaseCall:
		c.mode = connectors.ToolWrite
		return nil
	case d.Effect == policy.RequireApproval && c.phase == phasePlan:
		return nil
	case d.Effect == policy.RequireApproval && c.phase == phasePage:
		d.Reason = "it needs approval, and a page reading for you cannot ask for it"
	case d.Effect == policy.RequireApproval:
		d.Reason = "it asks for approval again when the change is made"
	}
	return deniedByPolicy(c, reasons.Msg(reasons.MsgConnectorDeniedByPolicy, strings.TrimRight(d.Reason, ".")))
}

// checkJob asks both rule sets about a job's call, read or write, in the
// phase its tool was approved for: the job's own rules (the grant's
// template uses) and the org policy. Both are always asked and both
// decisions are kept for the audit row (Q16). Only when both allow does the
// call go ahead. The org policy's answer is given first: a deny, or a
// require_approval, which refuses since nobody is there to approve a job's
// call. Then a deny by the job's rules, which also covers rules that could
// not be checked.
func (b *Broker) checkJob(ctx context.Context, c *call) *sdk.CallToolResult {
	in, _ := c.policyInput() // a job's input always builds
	c.jobDecision = policy.EvaluateJob(ctx, b.c.JobPolicy, jobUses(c.job.grant.Connectors.Rules), in)
	c.decision = policy.Evaluate(ctx, b.c.Policy, in)
	switch {
	case c.decision.Effect == policy.RequireApproval:
		return deniedByPolicy(c, ruleText(reasons.MsgJobCallNeedsApproval, reasons.MsgJobCallNeedsApprovalNoReason, c.name, c.decision.Reason))
	case c.decision.Effect != policy.Allow:
		return deniedByPolicy(c, ruleText(reasons.MsgJobCallDeniedByOrgRule, reasons.MsgJobCallDeniedByOrgRuleNoReason, c.name, c.decision.Reason))
	case c.jobDecision.Effect != policy.Allow:
		return deniedByPolicy(c, ruleText(reasons.MsgJobCallDeniedByJobRule, reasons.MsgJobCallDeniedByJobRuleNoReason, c.name, c.jobDecision.Reason))
	}
	return nil
}

// orgDecision is policy.Evaluate of the org rules on in, and whether its
// deny is a failure of the rules to answer rather than a decision: no
// policy configured, an error, or an answer of no known effect.
func (b *Broker) orgDecision(ctx context.Context, in policy.Input) (policy.Decision, bool) {
	if b.c.Policy == nil {
		return policy.Evaluate(ctx, nil, in), true
	}
	w := &orgWatch{c: b.c.Policy}
	return policy.Evaluate(ctx, w, in), w.failed
}

// orgWatch is an org policy that notes when it did not answer validly.
type orgWatch struct {
	c      policy.Checker
	failed bool
}

func (w *orgWatch) Check(ctx context.Context, in policy.Input) (policy.Decision, error) {
	d, err := w.c.Check(ctx, in)
	w.failed = err != nil || d.Effect != policy.Allow && d.Effect != policy.Deny && d.Effect != policy.RequireApproval
	return d, err
}

// ruleText is why a job's call of tool was refused by a rule: withReason
// with the rule's reason, or without when the rule gave none, so an empty
// reason never shows as an empty pair of brackets.
func ruleText(withReason, without reasons.MessageCode, tool, reason string) string {
	reason = strings.TrimRight(strings.TrimSpace(reason), ".")
	if reason == "" {
		return reasons.Msg(without, tool)
	}
	return reasons.Msg(withReason, tool, reason)
}

// jobUses is a grant's template uses as the job rules take them.
func jobUses(rules []model.JobRuleUse) []policy.JobRuleUse {
	out := make([]policy.JobRuleUse, len(rules))
	for i, r := range rules {
		out[i] = policy.JobRuleUse{Template: r.Template, Params: r.Params}
	}
	return out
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
		Phase:      map[phase]policy.Phase{phaseCall: policy.PhaseRead, phasePlan: policy.PhasePropose, phaseApply: policy.PhaseApply, phasePage: policy.PhaseRead}[c.phase],
		Who:        policy.Who{Person: c.caller.Principal.ID, Groups: c.caller.Principal.Groups},
		Agent:      agentOf(c.caller),
		Where:      policy.Where{Connector: c.conn.Slug, Tool: c.tool, Mode: string(c.mode)},
		Connection: connectionOf(c.used),
		What:       policy.What{Arguments: c.args},
	}
	if j := c.job; j != nil {
		// A job's call runs under its grant, never an approval: in phase
		// read for a tool approved as read and apply for one approved as
		// write, with the run's count of the tool's forwarded calls.
		in.Phase = policy.PhaseRead
		if j.listed.Mode != string(connectors.ToolRead) {
			in.Phase = policy.PhaseApply
		}
		// The owner's email is the grant's copy (Q47), and the agent is the
		// one that proposed the plan, as recorded then, with the job's own
		// token (Q61).
		g := j.grant.Connectors
		in.Who.Email = g.OwnerEmail
		in.Agent = policy.Agent{Name: g.ProposedBy, App: g.ProposedByName, Token: c.caller.Token.ID}
		in.Grant = &policy.Grant{Plan: g.Plan, By: g.ApprovedBy}
		job, run := j.grant.Job, j.grant.Run
		run.Calls = j.calls
		in.Job, in.Run = &job, &run
		return in, true
	}
	if c.viaAppBad {
		return policy.Input{}, false
	}
	if app := c.appOf(); app != nil {
		// An app's call is the person's, through the app: no agent, and a
		// listed write a rule lets through is asked as made (apply).
		in.App = app
		if c.phase == phaseCall && c.app != nil && c.app.listed.Mode != string(connectors.ToolRead) {
			in.Phase = policy.PhaseApply
		}
		if c.phase != phaseApply {
			return in, true
		}
	}
	if c.phase == phasePlan && c.proposer != "" {
		// A job plan's calls asked again as its owner approves it: as at
		// proposal, about the agent that proposed them, as recorded then.
		in.Agent = policy.Agent{}
		if json.Unmarshal([]byte(c.proposer), &in.Agent) != nil {
			return policy.Input{}, false
		}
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
	return in, true
}

// connectionOf is used as the policy sees it: nil for the person's own.
func connectionOf(used connectors.Connection) *policy.Connection {
	if !used.Shared() {
		return nil
	}
	return &policy.Connection{ID: used.ID, Name: used.Name, Account: used.Account}
}

// agentOf is what made a call for caller.
func agentOf(caller connectors.Caller) policy.Agent {
	a := policy.Agent{Name: caller.Agent, Token: caller.Token.ID}
	if app := caller.Token.App; app != nil {
		a.App = app.Name
	}
	return a
}
