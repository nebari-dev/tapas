package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"unicode"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// argumentsParam is the proposal's parameter that holds the call's
// arguments, a JSON object.
const argumentsParam = "arguments"

// connectorParam and urlParam are the proposal's parameters that pin the
// connector the person approved a call to: its id and its address. A
// connector moved elsewhere, or deleted and made again under the same short
// name, is not that one, and the plan fails.
const (
	connectorParam = "connector"
	urlParam       = "url"
)

// agentParam is the proposal's parameter that records the agent that
// proposed the call (policy.Agent as JSON), so the policy is told of it
// again when the owner's approval applies the call.
const agentParam = "agent"

// Action is the connector-call catalog action (D18): planning a write
// repeats the call's checks and asks the policy, and applying an approved
// one checks again and forwards exactly the stored arguments once.
// callerOf is who the API request in ctx comes from: the agent's token
// when it proposes, the owner's browser session when they approve.
func (b *Broker) Action(callerOf func(context.Context) connectors.Caller) *CallAction {
	return &CallAction{b: b, callerOf: callerOf}
}

// CallAction is the connector-call catalog action.
type CallAction struct {
	b        *Broker
	callerOf func(context.Context) connectors.Caller
}

// PlanAudit names what a plan of p acts on in the audit log: the connector
// by its short name and by the ID Plan found for that name and pinned in
// the plan (connectorParam), and the tool in the detail. A plan with no
// pinned ID names no connector that was found, and records no ID.
func (a *CallAction) PlanAudit(p actions.Proposal) plans.Audit {
	slug, tool, _ := connectors.SplitTool(p.Target)
	return plans.Audit{Kind: "connector", Name: slug, ID: p.Params[connectorParam], Owner: p.Owner, Detail: map[string]string{"tool": tool}}
}

func (a *CallAction) Info() actions.Info {
	return actions.Info{ID: actions.ConnectorCall, Summary: "Call a connector's tool that changes things", Hidden: true}
}

// Plan checks p as a call by the person in ctx and shows each top-level
// argument as it will be sent. The arguments are stored with insignificant
// space removed and are otherwise kept byte for byte, in their order; an
// object naming a field twice is refused, since the review could not show
// which one the connector takes.
func (a *CallAction) Plan(ctx context.Context, p actions.Proposal) (actions.Planned, error) {
	return a.plan(ctx, a.newCall(ctx, phasePlan, p), p)
}

// PlanFor checks p as a write caller, an app's caller (Caller.App), made
// through the app as the person using it, and plans it for that person as
// Plan does: the app calls route's Propose. The plan records the app, so
// the org rules are told of it again when the person approves it.
func (a *CallAction) PlanFor(ctx context.Context, caller connectors.Caller, p actions.Proposal) (actions.Planned, error) {
	if caller.App == nil {
		return actions.Planned{}, &Refusal{Kind: RefusedUnavailable, Message: serverError}
	}
	c := a.newCall(ctx, phasePlan, p)
	c.caller, c.via = caller, nil
	return a.plan(ctx, c, p)
}

func (a *CallAction) plan(ctx context.Context, c *call, p actions.Proposal) (actions.Planned, error) {
	res := a.b.run(ctx, c)
	if res == nil && p.Owner != "" && p.Owner != c.caller.Principal.ID {
		res = noSuchTool(c, outcomeDeniedAuthz)
	}
	var changes []actions.Change
	if res == nil {
		var ok bool
		if changes, ok = changesOf(c.args); !ok {
			res = errorResult(c, outcomeToolError, reasons.Msg(reasons.MsgConnectorArgumentsInvalid))
		}
	}
	if res == nil {
		c.outcome = outcomeProposed
	}
	// Asked through the plans API, not through /mcp (where propose writes
	// the row), the row is the decision's only record: no plan is made
	// without it.
	switch r, ok := ctx.Value(planReportKey{}).(*planReport); {
	case ok:
		r.outcome, r.decision = c.outcome, c.decision
	case res == nil && plans.WhenStored(ctx, a.auditStored(ctx, c)):
		// Audited once the plan is stored, naming it.
	case a.b.appendRow(ctx, c) != nil:
		return actions.Planned{}, &Refusal{Kind: RefusedUnavailable, Message: serverError}
	}
	if res != nil {
		return actions.Planned{}, refusal(c, res)
	}
	var args bytes.Buffer
	_ = json.Compact(&args, c.args)             // checked by resolve
	agent, _ := json.Marshal(agentOf(c.caller)) // strings and a bool: cannot fail
	params := map[string]string{argumentsParam: args.String(), connectorParam: c.conn.ID, urlParam: c.conn.URL, agentParam: string(agent), actions.WordsParam: p.Params[actions.WordsParam]}
	if app := c.appOf(); app != nil {
		via, _ := json.Marshal(app) // strings only: cannot fail
		params[viaParam], params[actions.WordsParam] = string(via), ""
	}
	return actions.Planned{
		Proposal: actions.Proposal{
			Action: actions.ConnectorCall, Target: p.Target, Owner: c.caller.Principal.ID,
			Params: params,
		},
		TargetName: c.conn.Name, Summary: c.conn.Name + ": " + c.tool, Changes: changes,
		Destructive: destructive(c.listed),
	}, nil
}

// auditStored writes c's row once its plan has been stored, naming the
// plan, or as failed when it was not stored.
func (a *CallAction) auditStored(ctx context.Context, c *call) func(id string, err error) error {
	return func(id string, err error) error {
		if err != nil {
			c.outcome = outcomeUpstreamError
		} else {
			c.plan = id
		}
		if a.b.appendRow(ctx, c) != nil {
			return &Refusal{Kind: RefusedUnavailable, Message: serverError}
		}
		return nil
	}
}

// Apply makes the approved call p for its owner: the checks again, the
// policy in the apply phase (anything but allow refuses), the connection's
// token, then the stored arguments forwarded once. Its audit row names the
// plan. A tool error from the connector fails the plan. The answer goes to
// the agent's call when it waits on the plan (hold.go).
func (a *CallAction) Apply(ctx context.Context, p actions.Proposal) error {
	c := a.newCall(ctx, phaseApply, p)
	c.plan = plans.ApplyingID(ctx)
	res := a.b.identify(ctx, c)
	if res == nil && p.Owner != c.caller.Principal.ID {
		res = noSuchTool(c, outcomeDeniedAuthz)
	}
	if res == nil {
		res = a.b.run(ctx, c)
	}
	// The agent's call that waits on this plan, if one does, gets the
	// answer itself: the plan keeps none.
	a.b.holds.deliver(c.plan, res)
	// The connector may have acted: the outcome stands even when its row
	// cannot be written (appendRow logs that).
	_ = a.b.appendRow(ctx, c)
	switch c.outcome {
	case outcomeOK:
		return nil
	case outcomeToolError:
		// The connector's own words go only to the owner approving, never
		// to the plan or the audit log (Refusal.Said).
		return &Refusal{Kind: RefusedRejected, Message: reasons.Msg(reasons.MsgConnectorCallFailed), Said: said(res)}
	}
	return refusal(c, res)
}

func (a *CallAction) newCall(ctx context.Context, ph phase, p actions.Proposal) *call {
	c := &call{
		phase: ph, caller: a.callerOf(ctx), name: p.Target, args: json.RawMessage(p.Params[argumentsParam]), started: a.b.c.Now(),
		approved: approvedConnector{ID: p.Params[connectorParam], URL: p.Params[urlParam]}, proposer: p.Params[agentParam],
	}
	if ph == phaseApply && p.Params[viaParam] != "" {
		// A write made through an app: the org rules are told of the app.
		// A record that does not read is not applied (policyInput).
		c.via = &policy.App{}
		c.viaBad = json.Unmarshal([]byte(p.Params[viaParam]), c.via) != nil
	}
	return c
}

// destructive reads t's hints as the MCP spec defines them: a tool that
// says it only reads changes nothing, so nothing is left to undo, and
// destructiveHint means something only for one that does not. The card
// says so and nothing more: a tool the admin set to write still waits for
// approval (openteams-ai/powershift#12). A missing hint errs towards
// "can't be undone".
func destructive(t *sdk.Tool) bool {
	a := t.Annotations
	if a == nil {
		return true
	}
	if a.ReadOnlyHint {
		return false
	}
	return a.DestructiveHint == nil || *a.DestructiveHint
}

// readOnly is t's readOnlyHint, false when it has none.
func readOnly(t *sdk.Tool) bool {
	return t.Annotations != nil && t.Annotations.ReadOnlyHint
}

// changesOf is one change per top-level field of the object args, its value
// as JSON without insignificant space; false when a field comes twice.
func changesOf(args json.RawMessage) ([]actions.Change, bool) {
	dec := json.NewDecoder(bytes.NewReader(args))
	if _, err := dec.Token(); err != nil { // the opening brace
		return nil, false
	}
	out := []actions.Change{}
	seen := map[string]bool{}
	for dec.More() {
		k, err := dec.Token()
		key, _ := k.(string)
		var v json.RawMessage
		if err != nil || seen[key] || dec.Decode(&v) != nil {
			return nil, false
		}
		seen[key] = true
		var to bytes.Buffer
		_ = json.Compact(&to, v)
		out = append(out, actions.Change{Field: key, To: to.String()})
	}
	if _, err := dec.Token(); err != nil {
		return nil, false
	}
	_, err := dec.Token()
	return out, err == io.EOF
}

// Refusal is a connector call a plan or its apply did not make: Kind says
// why, and the API answers with the status that matches it; Message is the
// catalog text the person sees.
type Refusal struct {
	Kind    Refused
	Message string
	// Said is what the connector answered when it refused an approved call,
	// for the owner approving it only: it is not Error(), which is stored
	// on the plan and audited.
	Said string
}

func (r *Refusal) Error() string { return r.Message }

// Refused is the kind of a Refusal.
type Refused int

const (
	// RefusedUnavailable is the connector, or Tapas, failing.
	RefusedUnavailable Refused = iota
	// RefusedForbidden is a token or the policy that may not make the call.
	RefusedForbidden
	// RefusedNotFound is no such tool for this person.
	RefusedNotFound
	// RefusedChanged is a connector changed since the call was asked.
	RefusedChanged
	// RefusedNotConnected is a person who has not connected the connector.
	RefusedNotConnected
	// RefusedRejected is a call refused as it stands: bad arguments, or the
	// connector's tool answering that it failed.
	RefusedRejected
	// RefusedUnsupported is a change this platform cannot make as it is
	// set up: connectors are off, or a job's calls need jobs to run on
	// Kubernetes.
	RefusedUnsupported
)

// maxSaid caps what the owner is shown of a connector's answer.
const maxSaid = 500

// said is the text of res, a tool error, cut to maxSaid runes with control
// characters dropped: the connector's own words, shown to the owner.
func said(res *sdk.CallToolResult) string {
	if res == nil {
		return ""
	}
	var b strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*sdk.TextContent); ok {
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(t.Text)
		}
	}
	out := []rune(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, b.String()))
	if len(out) > maxSaid {
		out = append(out[:maxSaid], '…')
	}
	return strings.TrimSpace(string(out))
}

// refusal is res, how c ended, as a Refusal.
func refusal(c *call, res *sdk.CallToolResult) error {
	text := serverError
	if res != nil && len(res.Content) == 1 {
		if t, ok := res.Content[0].(*sdk.TextContent); ok {
			text = t.Text
		}
	}
	kind := RefusedUnavailable
	switch c.outcome {
	case outcomeDeniedToken, outcomeDeniedPolicy:
		kind = RefusedForbidden
	case outcomeDeniedAuthz:
		kind = RefusedNotFound
	case outcomeConnectorChanged:
		kind = RefusedChanged
	case outcomeNotConnected:
		kind = RefusedNotConnected
	case outcomeToolError:
		kind = RefusedRejected
	}
	return &Refusal{Kind: kind, Message: text}
}
