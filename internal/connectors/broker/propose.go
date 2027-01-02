package broker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// propose turns a write that is not made at once (atOnce) into a plan its
// owner approves in the browser, through the plans route with the caller's own credentials (the
// connector-call action checks it there again). Nothing is forwarded: the
// agent gets the plan's id and the page to approve it at, or, when it asked
// to wait, the call is held until the plan is decided (hold.go). A job's
// call is never proposed: its listed write runs under the job's one
// approved plan (grant.go), and no step list of a job's call has propose,
// so one that reaches it is refused rather than let on to forward.
func (b *Broker) propose(ctx context.Context, c *call) *sdk.CallToolResult {
	if c.caller.Job != nil {
		slog.Error("a job's connector call reached propose", "connector", c.conn.Slug)
		return errorResult(c, outcomeUpstreamError, serverError)
	}
	if c.mode == connectors.ToolRead {
		return nil
	}
	// An app's caller has no token: its write is the person's plan.
	if c.caller.App == nil && !c.caller.Token.Scope.Allows(http.MethodPost, token.PlansRoute) {
		return errorResult(c, outcomeDeniedToken, reasons.Msg(reasons.MsgTokenReadOnly))
	}
	if res := b.atOnce(ctx, c); res != nil {
		return res
	}
	if c.caller.Propose == nil {
		slog.Error("a connector write has no way to be proposed", "connector", c.conn.Slug)
		return errorResult(c, outcomeUpstreamError, serverError)
	}
	// The action reports how its own checks ended, for this call's row.
	planned := &planReport{}
	p, err := c.caller.Propose(context.WithValue(ctx, planReportKey{}, planned), actions.Proposal{
		Action: actions.ConnectorCall, Target: c.name, Params: map[string]string{actions.ArgumentsParam: string(c.args), actions.WordsParam: c.words},
	})
	// The read phase's decision stays when it is what made the call a
	// plan, unless planning denied it.
	if c.decision.Effect == "" || planned.decision.Effect == policy.Deny {
		c.decision = planned.decision
	}
	var refused *connectors.ProposalRefused
	switch {
	case errors.As(err, &refused):
		// Planning's outcome when its checks refused; a call they passed was
		// refused after, when its plan was not stored.
		outcome := planned.outcome
		if outcome == "" || outcome == outcomeProposed {
			outcome = outcomeToolError
		}
		// A write the policy denied while it was planned is marked as a
		// read the policy denied is (checkPolicy).
		if outcome == outcomeDeniedPolicy {
			return deniedByPolicy(c, refused.Text)
		}
		return errorResult(c, outcome, refused.Text)
	case err != nil:
		slog.Error("propose a connector call", "connector", c.conn.Slug, "err", err)
		return errorResult(c, outcomeUpstreamError, serverError)
	}
	c.outcome, c.plan = outcomeProposed, plans.StoredID(p.ID)
	if c.caller.Notify != nil && b.c.Plans != nil {
		c.hold = &hold{id: p.ID, got: b.holds.add(c.plan)}
	}
	out := map[string]any{"planId": p.ID, "state": "awaiting_approval", "approveUrl": p.ApproveURL}
	text, _ := json.Marshal(out) // strings only: cannot fail
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(text)}}, StructuredContent: out}
}

// planReport is how planning a call proposed by propose ended: its outcome
// when the checks refused it, and the policy's decision when it was asked.
type planReport struct {
	outcome  string
	decision policy.Decision
}

type planReportKey struct{}
