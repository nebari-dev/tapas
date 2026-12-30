package broker

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// An app's call (#551) is made as the person using the app, with their own
// connection, under the list its owner approved (Caller.App). The app calls
// route has already checked the call's identity, the person's access to the
// app, the grant and the person's consent; the broker checks the call
// against the list: appListed before identify, appPin after authorize, and
// checkApp in place of checkPolicy. A read, or a write a rule of the list
// covers and allows, is forwarded; any other write becomes the person's own
// plan (appPropose), which they approve as any connector write. The org
// rules are asked about every call and win.

// viaParam is the connector-call plan's parameter that records the app an
// app's write was made through (policy.App as JSON), so the org rules are
// told of it again when the person approves the write.
const viaParam = "via"

// appCall is what an app's call runs under once appListed found its tool
// on the app's list.
type appCall struct {
	listed model.JobConnectorCall
	// direct is set by checkApp for a call that is forwarded without a
	// plan.
	direct bool
}

// appListed refuses a tool that is not on the app's list, naming it.
func (b *Broker) appListed(_ context.Context, c *call) *sdk.CallToolResult {
	calls := c.caller.App.Grant.Calls
	i := slices.IndexFunc(calls, func(l model.JobConnectorCall) bool { return l.Tool == c.name })
	if i < 0 {
		return errorResult(c, outcomeDeniedGrant, reasons.Msg(reasons.MsgAppCallNotListed, c.name))
	}
	c.app = &appCall{listed: calls[i]}
	return nil
}

// appPin refuses a listed call whose connector, as authorize read it, is
// not the one approved, by id and address, or whose tool's admin mode is
// not the approved one.
func (b *Broker) appPin(_ context.Context, c *call) *sdk.CallToolResult {
	l := c.app.listed
	if !pinned(l, c.conn) || string(connectors.ModeOf(c.conn.ToolModes, c.tool)) != l.Mode {
		return errorResult(c, outcomeDeniedGrant, reasons.Msg(reasons.MsgAppCallChanged, c.name))
	}
	return nil
}

// checkApp asks the org rules about an app's call and, for a call a rule
// of the app's list names, the app's rules too. A write no rule names is
// not asked here: it becomes a plan, asked as any write is when it is
// planned and again when the person approves it. The org rules win: their
// deny refuses. Then a deny by the app's rules refuses, so asking the
// person never stretches the app's limits. Then the org rules'
// require_approval makes the call a plan.
func (b *Broker) checkApp(ctx context.Context, c *call) *sdk.CallToolResult {
	rules := c.caller.App.Grant.Rules
	ruled := slices.ContainsFunc(rules, func(u model.JobRuleUse) bool { return RuleTool(u) == c.name })
	write := c.app.listed.Mode != string(connectors.ToolRead)
	if write && !ruled {
		c.mode = connectors.ToolWrite
		return nil
	}
	in, _ := c.policyInput() // an app's input always builds
	d, failed := b.orgDecision(ctx, in)
	c.decision, c.policyFailed = d, failed
	if ruled {
		c.jobDecision = policy.EvaluateJob(ctx, b.c.JobPolicy, jobUses(rules), in)
	}
	switch {
	case d.Effect != policy.Allow && d.Effect != policy.RequireApproval:
		return deniedByPolicy(c, reasons.Msg(reasons.MsgConnectorDeniedByPolicy, strings.TrimRight(d.Reason, ".")))
	case ruled && c.jobDecision.Effect != policy.Allow:
		return deniedByPolicy(c, ruleText(reasons.MsgAppCallDeniedByAppRule, reasons.MsgAppCallDeniedByAppRuleNoReason, c.name, c.jobDecision.Reason))
	case d.Effect == policy.RequireApproval:
		c.mode = connectors.ToolWrite
		return nil
	}
	c.app.direct = true
	return nil
}

// appPropose makes a write checkApp did not let through the person's plan.
func (b *Broker) appPropose(ctx context.Context, c *call) *sdk.CallToolResult {
	if c.app.direct {
		return nil
	}
	return b.propose(ctx, c)
}

// RuleTool is the call a rule use guards: every template names it as its
// tool parameter.
func RuleTool(u model.JobRuleUse) string {
	var p struct {
		Tool string `json:"tool"`
	}
	_ = json.Unmarshal(u.Params, &p) // a use that does not read names no tool
	return p.Tool
}

// appOf is the app a call is made through, for the org rules and the
// audit row: the caller's, or for an approved write the one recorded when
// it was planned. nil for every other call.
func (c *call) appOf() *policy.App {
	if a := c.caller.App; a != nil {
		return &policy.App{ID: a.ID, Name: a.Name, Owner: a.Owner, Plan: a.Grant.Plan}
	}
	return c.via
}

// AppAnswer is how an app's call ended, for the app calls route's answer.
type AppAnswer int

const (
	// AppDone is a call the connector answered, its own tool error too.
	AppDone AppAnswer = iota
	// AppProposed is a write that became the person's plan.
	AppProposed
	// AppNotConnected is a person with no usable connection.
	AppNotConnected
	// AppRefused is a call Tapas refused: not on the list, changed since
	// the owner approved it, or denied by a rule.
	AppRefused
	// AppFailed is the connector or Tapas failing.
	AppFailed
)

// AppCall makes caller's call, an app's (Caller.App), as Call does, and
// says how it ended. A name that is no connector's tool is refused as not
// on the app's list.
func (b *Broker) AppCall(ctx context.Context, caller connectors.Caller, name string, args json.RawMessage) (*sdk.CallToolResult, AppAnswer) {
	if caller.App == nil || !strings.Contains(name, connectors.ToolSeparator) {
		return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: reasons.Msg(reasons.MsgAppCallNotListed, name)}}}, AppRefused
	}
	c := &call{caller: caller, name: name, args: args, started: b.c.Now()}
	ctx, end := b.startSpan(ctx, c)
	defer func() { end(c.spanEnd()) }()
	res := b.record(ctx, c, b.run(ctx, c))
	switch {
	case c.outcome == outcomeOK || c.outcome == outcomeToolError:
		return res, AppDone
	case c.outcome == outcomeProposed:
		return res, AppProposed
	case c.outcome == outcomeNotConnected:
		return res, AppNotConnected
	case strings.HasPrefix(c.outcome, deniedPrefix):
		return res, AppRefused
	}
	return res, AppFailed
}
