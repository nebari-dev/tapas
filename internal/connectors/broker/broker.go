// Package broker puts connectors' tools on Tapas's MCP endpoint. A call
// passes, in order: identify (who calls, from the verified Tapas token),
// authorize (authz), the tool and its arguments, checkPolicy (the policy
// hook), propose (writes become plans, but for one made at once: atonce.go), token (the connection's bearer),
// forward (to the connector) and record (the audit row). A job's call
// passes grantRun (its run and approved list) before authorize, grantPin
// (the approved connector) after it, and count (the run's calls) around
// checkPolicy, and is never proposed. Each step is a method in its own
// file.
package broker

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/telemetry"
)

// Connectors is where the broker reads connectors (the registry).
type Connectors interface {
	ListEnabled(ctx context.Context) ([]connectors.Connector, error)
	BySlug(ctx context.Context, slug string) (connectors.Connector, error)
}

// Auditor appends audit rows: the store's audit log in production.
type Auditor interface {
	Append(ctx context.Context, e store.AuditEvent) error
}

// Jobs is where the broker reads a job's grant and keeps a run's call
// counts and refusals: the store, through the jobs API, in production.
type Jobs interface {
	// Grant is the grant job jobID's run runID makes calls under; an error
	// that is store.ErrNotFound when runID is not a run of the job.
	Grant(ctx context.Context, jobID, runID string) (connectors.JobGrant, error)
	// RunCalls is how many calls of tool the run has had forwarded.
	RunCalls(ctx context.Context, runID, tool string) (int, error)
	// AddRunCall counts one more call of tool only when the count is still
	// was; false when another replica moved it first.
	AddRunCall(ctx context.Context, jobID, runID, tool string, was int) (bool, error)
	// Refuse records a call Tapas refused against its run.
	Refuse(ctx context.Context, r model.RunRefusal) error
	// Log keeps a call of a run, allowed or refused, for the run's
	// activity.
	Log(ctx context.Context, c model.RunCallEntry) error
}

// CallTracer starts the span of a connector call with what is known then;
// the returned func ends it with how the call ended and what was verified
// by then (Q79).
type CallTracer interface {
	Start(ctx context.Context, a telemetry.CallAttrs) (context.Context, func(telemetry.CallEnd))
}

// Config wires a Broker. Connectors, Forwarder and Audit are required.
type Config struct {
	Connectors Connectors
	// Forwarder reaches the connectors: the client over the guarded HTTP
	// client in production.
	Forwarder client.Forwarder
	// Tokens gives each call its bearer; nil means nobody is connected.
	Tokens connectors.TokenSource
	// Audit records one row per tool call (D19); a call whose row cannot be
	// written answers an error. Required: without it every call fails.
	Audit Auditor
	// Policy is asked before a call goes ahead; nil denies every call.
	Policy policy.Checker
	// PublicURL is where people reach Tapas, for the page they connect
	// accounts at.
	PublicURL string
	// Now is the clock; nil is the real one.
	Now func() time.Time
	// Plans follows the plan a held call waits on (hold.go). nil: no call
	// waits, and a write is always answered with its plan.
	Plans Plans
	// HoldPoll is how often a held call reads its plan again and HoldPing
	// how often it tells the caller it still waits; zero is the default.
	HoldPoll, HoldPing time.Duration
	// Jobs gives a job's call its grant and its run's count; nil refuses
	// every job's call.
	Jobs Jobs
	// JobPolicy decides a job's calls by the job's own rules.
	JobPolicy policy.JobChecker
	// Trace starts a span per call; nil traces nothing.
	Trace CallTracer
}

// Broker lists and calls connectors' tools for a caller.
type Broker struct {
	c     Config
	cache *cache
	holds holds
}

// New returns a Broker over c.
func New(c Config) *Broker {
	if c.Now == nil {
		c.Now = time.Now
	}
	return &Broker{c: c, cache: newCache(c.Now)}
}

// MaxArguments is the largest arguments object a call may carry.
const MaxArguments = 64 << 10

// call is one tool call as it passes the steps.
type call struct {
	caller connectors.Caller
	name   string // as the agent gave it: slug__tool
	tool   string // the connector's own name for it
	args   json.RawMessage
	words  string // what it does, in the agent's words (takeWords)
	conn   connectors.Connector
	mode   connectors.ToolMode
	bearer string
	// used is the connection bearer came from: the caller's own, or one of
	// the connector's shared connections.
	used connectors.Connection
	// outcome is how the call ended, and decision the policy's (its effect
	// empty when it was not asked), for the audit row.
	outcome  string
	decision policy.Decision
	// jobDecision is the job's own rules' decision on a job's call; its
	// effect is empty when they were not asked.
	jobDecision policy.Decision
	started     time.Time
	// phase is what the steps run for: an agent's call, planning a write,
	// or applying an approved one.
	phase phase
	// listed is the connector's own entry for the tool, once resolved.
	listed *sdk.Tool
	// plan is the stored id of the plan the call became or applies.
	plan string
	// approved is the connector an approved plan was asked for; applying
	// refuses any other one.
	approved approvedConnector
	// proposer is the agent that proposed an approved plan, as JSON
	// (policy.Agent), for the policy's input when it is applied.
	proposer string
	// sent is set once the connector is about to be given the call.
	sent bool
	// hold is set when the call became a plan its caller waits on.
	hold *hold
	// upstreamCalls is how many calls a narrowed call made to the
	// connector (narrow.go); zero when it was not narrowed.
	upstreamCalls int
	// job is a job's call once grantRun found the caller's run to be the
	// job's: nil for every other call, and for a job's call refused before
	// (it is not recorded against a run).
	job *jobCall
	// app is an app's call once appListed found its tool on the app's
	// list; nil for every other call. viaApp is the app an approved write was
	// made through, as recorded when it was planned (viaParam).
	app       *appCall
	viaApp    *policy.App
	viaAppBad bool
	// policyFailed is true when checkPolicy's deny came from org rules that
	// could not answer (none configured, an error, an answer of no known
	// effect), not from a rule's decision.
	policyFailed bool
	// atOnce is set while a write is made without asking (atonce.go), and
	// true once the connector's own confirmation form was declined.
	atOnce *atomic.Bool
	// look is a read Tapas makes to tell whom a write affects (atonce.go).
	look bool
	// withheld and unasked are the windows a narrowed listing left out
	// (narrow.go), joined where they touch.
	withheld, unasked []Window
}

// approvedConnector pins a plan to a connector by id and address, and to
// the connection it was asked through: the shared connection with the id
// Shared, or the person's own for "".
type approvedConnector struct{ ID, URL, Shared string }

// approvedFor is what pin (connectors.PinOf) and url, as a plan keeps them,
// were approved for.
func approvedFor(pin, url string) approvedConnector {
	id, shared := connectors.SplitPin(pin)
	return approvedConnector{ID: id, URL: url, Shared: shared}
}

// phase is what a call's steps run for.
type phase int

const (
	phaseCall  phase = iota // an agent calls a tool through /mcp
	phasePlan               // a write is checked to become a plan
	phaseApply              // an approved plan is made
	phasePage               // a page of Tapas's own reads for its person (page.go)
)

// Call runs a connector's tool for caller. It answers false, and nothing
// else, when name is not a connector's tool (it holds no separator); any
// other name is answered here, never by Tapas's own tools. A write that
// became a plan is answered with the plan, unless the caller asked to wait
// (Caller.Notify): then the call stays open until the plan is decided
// (await). The call's audit row is written before the wait.
func (b *Broker) Call(ctx context.Context, caller connectors.Caller, name string, args json.RawMessage) (*sdk.CallToolResult, bool) {
	if !strings.Contains(name, connectors.ToolSeparator) {
		return nil, false
	}
	c := &call{caller: caller, name: name, args: args, started: b.c.Now()}
	ctx, end := b.startSpan(ctx, c)
	defer func() { end(c.spanEnd()) }()
	res := b.record(ctx, c, b.run(ctx, c))
	if c.hold != nil {
		defer b.holds.drop(c.plan)
		if !res.IsError {
			res = b.await(ctx, c, res)
		}
	}
	return res, true
}

// run passes c through the steps of its phase; the first that answers ends
// it. Planning ends after the checks, with nil when they all passed. A
// panic of a step ends it too (panicked), so the call is still audited.
func (b *Broker) run(ctx context.Context, c *call) (res *sdk.CallToolResult) {
	defer caught("call a tool", func(error) { res = b.panicked(c) })
	if c.appOf() != nil {
		// An app's call, and its write once the person approves it: their
		// own account or none, whoever built the caller.
		c.caller.OwnOnly = true
	}
	steps := []func(context.Context, *call) *sdk.CallToolResult{b.identify, b.authorize, b.token, b.resolve, b.checkPolicy}
	switch {
	case c.phase == phaseCall && c.caller.App != nil:
		// An app's call runs under its owner's list as the person using it
		// (appcall.go): named first, so a tool not on the list is audited
		// with its connector and tool.
		c.named()
		steps = []func(context.Context, *call) *sdk.CallToolResult{
			b.appListed, b.identify, b.authorize, b.appPin, b.token, b.resolve, b.checkApp, b.appPropose, b.forward,
		}
	case c.phase == phasePlan && c.caller.App != nil:
		// An app's write planned for the person: on the list, as approved.
		c.named()
		steps = []func(context.Context, *call) *sdk.CallToolResult{b.appListed, b.identify, b.authorize, b.appPin, b.token, b.resolve, b.checkPolicy}
	case c.phase == phaseCall && c.caller.Job != nil:
		// A job's call runs under its grant: never proposed, and counted
		// for its run. grantRun confirms the run first, before identify,
		// so a malformed or overlong name is refused against the run too,
		// and grantPin checks the connector after authorize (grant.go,
		// Q81, Q91). The name is split before grantRun (named), so its
		// refusals are audited with the connector and tool. count reads
		// the run's count the first time it runs and adds this call the
		// second (count.go).
		c.named()
		steps = []func(context.Context, *call) *sdk.CallToolResult{
			b.grantRun, b.identify, b.authorize, b.grantPin, b.token, b.resolve, b.count, b.checkPolicy, b.count, b.forward,
		}
	case c.look:
		steps = append(steps, b.readsOnly, b.forward)
	case c.phase == phasePlan:
	case c.phase == phaseApply:
		steps = append(steps, b.forward)
	case c.phase == phasePage:
		steps = []func(context.Context, *call) *sdk.CallToolResult{b.identify, b.authorize, b.token, b.resolve, b.readsOnly, b.checkPolicy, b.forward}
	default:
		steps = append(steps, b.propose, b.forward)
	}
	for _, step := range steps {
		if res := step(ctx, c); res != nil {
			return res
		}
	}
	if c.phase == phasePlan {
		return nil
	}
	return errorResult(c, outcomeUpstreamError, reasons.Msg(reasons.MsgConnectorNoAnswer))
}

// errorResult is a tool error with text, ending c with outcome.
func errorResult(c *call, outcome, text string) *sdk.CallToolResult {
	c.outcome = outcome
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}

// startSpan starts c's span through Config.Trace with what is known
// before the steps run: the connector and tool from the name, when it is
// one Tapas could offer. A nil Trace traces nothing.
func (b *Broker) startSpan(ctx context.Context, c *call) (context.Context, func(telemetry.CallEnd)) {
	if b.c.Trace == nil {
		return ctx, func(telemetry.CallEnd) {}
	}
	var a telemetry.CallAttrs
	if slug, tool, ok := connectors.SplitTool(c.name); ok && len(c.name) <= connectors.MaxToolName {
		a.Connector, a.Tool = slug, tool
	}
	return b.c.Trace.Start(ctx, a)
}

// spanEnd is how c ended, for its span: the outcome, the rules' effect, the
// tool's mode as the admin set it (the approved mode for a job's listed
// call), and for a job's call the job and run once grantRun confirmed the run
// is the job's, never the ids the caller only claimed (Q79).
func (c *call) spanEnd() telemetry.CallEnd {
	e := telemetry.CallEnd{Outcome: c.outcome, Effect: string(c.effect()), Mode: string(c.mode)}
	if j := c.job; j != nil {
		e.JobName, e.JobID, e.RunID = j.grant.Job.Name, j.grant.Job.ID, j.grant.Run.ID
		if j.listed.Tool != "" {
			e.Mode = j.listed.Mode
		}
	}
	return e
}

// effect is the rules' effect on c, for its span: a job rule's deny when
// the org policy allowed the call, else the org policy's.
func (c *call) effect() policy.Effect {
	if c.decision.Effect == policy.Allow && c.jobDecision.Effect == policy.Deny {
		return policy.Deny
	}
	return c.decision.Effect
}
