package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/catalog"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// maxJobWords is the most characters actions.WordsParam may have.
const maxJobWords = 500

// The parameters of a job-connectors proposal and of its plan. A proposal
// has jobParam and actions.WordsParam only; its plan keeps them and adds what applying it checks
// again: the job as it was planned, each listed call's connector by id and
// address with the tool's mode, and the agent that proposed it
// (agentParam, as for a connector call) and whether it was trusted.
const (
	// jobParam is the proposal itself, a JSON object:
	// {"job": <the jobs form>, "calls": ["<slug>__<tool>", ...],
	//  "rules": [{"template": "<id>", "params": {...}}, ...]}.
	jobParam = "job"
	// jobPinParam is the job as planned: connectors.JobPin as JSON, its
	// id and version (none and 0 for a new job), what it runs, the
	// secrets it binds and whether its runs get an API token.
	jobPinParam = "jobPin"
	// trustedParam is "true" when the proposing agent was trusted
	// (connectors.Caller.Trusted), else "false".
	trustedParam = "agentTrusted"
	// pinsParam is the call list as approved: []model.JobConnectorCall as
	// JSON, each with its connector's id and address and the tool's mode.
	pinsParam = "pins"
)

// JobWriter checks and writes a job for the job-connectors action, with
// the checks of the jobs routes, as the person in ctx: the jobs API in
// production.
type JobWriter interface {
	// PlanJob checks body, the jobs form, for creating the caller's job
	// target, or changing it when they have one, and writes nothing. Its
	// error is the jobs routes' own answer.
	PlanJob(ctx context.Context, target string, body json.RawMessage) (connectors.JobPlanned, error)
	// ApplyJob creates or changes the job from body and writes c as its
	// grant, together; it refuses when the job it would write is no longer
	// the one pinned as planned (connectors.JobPin).
	ApplyJob(ctx context.Context, target string, body json.RawMessage, pin connectors.JobPin, c model.JobConnectors) error
}

// JobActionOptions are the platform's settings for the job-connectors
// action.
type JobActionOptions struct {
	// Supported is false when jobs do not run on Kubernetes, which the
	// job's connector helper needs (Q23).
	Supported bool
	// Enabled is connectors.jobs.enabled (Q88): false refuses every
	// proposal and every approval with MsgJobPlansOff. Jobs whose calls
	// were approved already keep their grant either way.
	Enabled bool
	// Throttle spends the proposer's limit once the checks of who proposes
	// have passed, so a caller refused for who they are never spends it;
	// its error is Plan's answer as it is. nil limits nothing.
	Throttle func(context.Context) error
}

// JobAction is the job-connectors catalog action: a coding agent proposes
// one plan that creates or changes a job together with the connector calls
// it may make and the job rules that guard them, and one approval writes
// both. Planning refuses, with a reason, anything that would only fail
// when the job runs. callerOf is who the API request in ctx comes from;
// jobs checks and writes the job; o is the platform's settings. A nil
// Broker (connectors are off) gives an action that refuses every proposal.
func (b *Broker) JobAction(callerOf func(context.Context) connectors.Caller, jobs JobWriter, o JobActionOptions) *JobAction {
	return &JobAction{b: b, callerOf: callerOf, jobs: jobs, o: o}
}

// JobAction is the job-connectors catalog action.
type JobAction struct {
	b        *Broker
	callerOf func(context.Context) connectors.Caller
	jobs     JobWriter
	o        JobActionOptions
}

// errPlansOff refuses a proposal or an approval while job plans are off
// (JobActionOptions.Enabled, Q88).
func errPlansOff() *Refusal {
	return &Refusal{Kind: RefusedUnsupported, Message: reasons.Msg(reasons.MsgJobPlansOff)}
}

func (a *JobAction) Info() actions.Info {
	return actions.Info{
		ID:      actions.JobConnectors,
		Summary: "Create or change a job together with the connector calls it may make and the job rules that guard them",
		Params: []actions.Param{{Name: jobParam, Doc: `A JSON object: {"job": the jobs form, "calls": ["<connector>__<tool>", ...], ` +
			`"rules": [{"template": "<id>", "params": {...}}, ...]}. Tapas makes the examples; send none.`},
			{Name: actions.WordsParam, Doc: "What the job does, in one to three sentences for someone who does not code: the person decides from it"}},
		Hidden: true,
	}
}

// PlanAudit names the job a plan of p acts on in the audit log, with the
// job's ID when the plan changes a job that existed when it was planned
// (jobPinParam); a plan that makes a job, or whose pin cannot be read,
// records none.
func (a *JobAction) PlanAudit(p actions.Proposal) plans.Audit {
	var pin connectors.JobPin
	if json.Unmarshal([]byte(p.Params[jobPinParam]), &pin) != nil {
		pin.ID = ""
	}
	return plans.Audit{Kind: "job", Name: p.Target, ID: pin.ID, Owner: p.Owner}
}

// Apply makes the approved plan p for its owner, who approves it in the
// browser or on their Slack card: every check of Plan again, as the owner, with the agent that
// proposed it as recorded then (agentParam, trustedParam); the job (its
// id, version, digest, secrets and whether its runs get an API token) and
// each call's connector, by id, address and the admin's mode, compared
// with the plan's (409: the agent proposes again, Q50); then the jobs API
// writes the job and its grant together. The grant's calls are the stored
// connectors' as they are now, which the comparison found equal to the
// plan's; the plan's parameters are only ever compared. Nothing is
// written when any check refuses, and nothing is approved while job plans
// are off (Q88), a plan proposed before they were turned off included.
func (a *JobAction) Apply(ctx context.Context, p actions.Proposal) error {
	if a.b == nil {
		return &Refusal{Kind: RefusedUnsupported, Message: reasons.Msg(reasons.MsgConnectorsOff)}
	}
	if !a.o.Enabled {
		return errPlansOff()
	}
	caller := a.callerOf(ctx)
	if r := mayApprove(caller, p, a.o.Supported); r != nil {
		return r
	}
	prop, r := readJobProposal(p.Params[jobParam])
	if r != nil {
		return r
	}
	if r := a.untilAhead(prop); r != nil {
		return r
	}
	ap, r := readApproval(p.Params)
	if r != nil {
		return r
	}
	ap.plan = plans.ApplyingID(ctx)
	planned, err := a.jobs.PlanJob(ctx, p.Target, prop.Job)
	if err != nil {
		return err
	}
	if !planned.Pin().Equal(ap.pin) {
		return &Refusal{Kind: RefusedChanged, Message: reasons.Msg(reasons.MsgJobChanged)}
	}
	if r := agentMayPlan(ap.agent.Name != "" && !ap.trusted, planned); r != nil {
		return r
	}
	// The rules are asked, and the grant copies, the owner's email as their
	// row has it now, which is what GrantVoid compares (Q47), not as this
	// browser session began.
	caller.Principal.Email = planned.OwnerEmail
	listed, r := a.b.listJobCalls(ctx, caller, prop.Calls, ap)
	if r != nil {
		return r
	}
	rules, examples, r := a.b.checkJobRules(ctx, caller, ap.agent, ap.plan, planned, jobRuleUses(prop.Rules), listed)
	if r != nil {
		return r
	}
	grant := jobGrant(caller, prop, planned, listed, rules, examples, ap, a.b.c.Now())
	return a.jobs.ApplyJob(ctx, p.Target, prop.Job, ap.pin, grant)
}

// untilAhead refuses a proposal whose approval would end now or earlier.
func (a *JobAction) untilAhead(prop jobProposal) *Refusal {
	if prop.Until != nil && !prop.Until.After(a.b.c.Now()) {
		return &Refusal{Kind: RefusedRejected, Message: reasons.Msg(reasons.MsgJobPlanUntilPassed)}
	}
	return nil
}

// utc is t in UTC, nil for none.
func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// jobApproval is what applying a plan reads of it: the job and the calls
// as planned, to compare with, and the proposing agent and whether it was
// trusted, to ask the rules as; plan is the stored id of the plan being
// applied.
type jobApproval struct {
	pin      connectors.JobPin
	trusted  bool
	pins     []model.JobConnectorCall
	agent    policy.Agent
	proposer string // agent as stored, JSON
	plan     string
}

// readApproval reads what Plan stored beside the proposal. Tapas wrote
// them, so one it cannot read is its own failure, not the proposal's.
func readApproval(params map[string]string) (*jobApproval, *Refusal) {
	ap := &jobApproval{proposer: params[agentParam]}
	err := json.Unmarshal([]byte(params[jobPinParam]), &ap.pin)
	if err == nil {
		ap.trusted, err = strconv.ParseBool(params[trustedParam])
	}
	if err == nil {
		err = json.Unmarshal([]byte(params[pinsParam]), &ap.pins)
	}
	if err == nil {
		err = json.Unmarshal([]byte(ap.proposer), &ap.agent)
	}
	if err != nil {
		slog.Error("an approved job-connectors plan cannot be read", "err", err)
		return nil, &Refusal{Kind: RefusedUnavailable, Message: serverError}
	}
	return ap, nil
}

// mayApprove refuses the approval of p by anyone but its owner in person
// (their browser session or Slack press, never a token), and on a platform whose
// jobs do not run on Kubernetes (Q23). Who proposed it was checked when it
// was proposed (mayPropose).
func mayApprove(c connectors.Caller, p actions.Proposal, supported bool) *Refusal {
	switch {
	case c.Token.ID != "":
		return &Refusal{Kind: RefusedForbidden, Message: reasons.Msg(reasons.MsgPlanSessionOnly)}
	case p.Owner != c.Principal.ID:
		return &Refusal{Kind: RefusedForbidden, Message: reasons.Msg(reasons.MsgJobPlanOwnerOnly)}
	case !supported:
		return &Refusal{Kind: RefusedUnsupported, Message: reasons.Msg(reasons.MsgJobPlanUnsupported)}
	}
	return nil
}

// agentMayPlan refuses the plan of a job whose template gives its runs an
// API token when a coding agent its owner does not trust (untrusted)
// proposed it, whether or not the agent may deploy (Q48): the jobs routes
// refuse such a job only to an agent that may (envvars.AgentCreate), and
// any coding agent may propose a plan.
func agentMayPlan(untrusted bool, planned connectors.JobPlanned) *Refusal {
	if untrusted && planned.APIToken {
		return &Refusal{Kind: RefusedForbidden, Message: reasons.Msg(reasons.MsgJobPlanAgentAPIToken, planned.Template)}
	}
	return nil
}

// jobGrant is the grant the owner approves: the listed calls with their
// stored connectors' ids, addresses and modes, the template uses and
// Tapas's words for them, the derived examples, the plan, who approved
// and when, the proposing agent (the MadeBy mark and the rules' agent,
// Q46, Q61) and the owner's email now, from their row (Q47). The store
// sets RunsDigest again from the job as it writes it.
func jobGrant(caller connectors.Caller, prop jobProposal, planned connectors.JobPlanned, listed []listedTool,
	rules []policy.Rule, examples []policy.Example, ap *jobApproval, now time.Time) model.JobConnectors {
	g := model.JobConnectors{
		Plan: ap.plan, ApprovedBy: caller.Principal.ID, ApprovedAt: now,
		ProposedBy: ap.agent.Name, ProposedByName: ap.agent.App, OwnerEmail: planned.OwnerEmail, RunsDigest: planned.RunsDigest,
		Until: utc(prop.Until),
	}
	for _, l := range listed {
		g.Calls = append(g.Calls, l.call())
	}
	for i, u := range prop.Rules {
		g.Rules = append(g.Rules, model.JobRuleUse{Template: u.Template, Params: u.Params})
		g.Described = append(g.Described, model.JobRule{Title: rules[i].Title, Description: rules[i].Description, Template: u.Template})
	}
	for _, ex := range examples {
		g.Examples = append(g.Examples, model.JobRuleExample{Title: ex.Title, Tool: ex.Tool, Arguments: ex.Arguments, Expect: expectOf(ex), Calls: ex.Calls})
	}
	return g
}

// expectOf is how ex is labelled: "allowed" or "denied".
func expectOf(ex policy.Example) string {
	if ex.Denied {
		return "denied"
	}
	return "allowed"
}

// jobRuleUses is the proposal's rules as the job rules take them.
func jobRuleUses(rules []jobRuleProposal) []policy.JobRuleUse {
	uses := make([]policy.JobRuleUse, len(rules))
	for i, u := range rules {
		uses[i] = policy.JobRuleUse{Template: u.Template, Params: u.Params}
	}
	return uses
}

// jobProposal is the jobParam object. It is read strictly: any other field,
// examples included (Q69), refuses the proposal.
type jobProposal struct {
	Job   json.RawMessage   `json:"job"`
	Calls []string          `json:"calls"`
	Rules []jobRuleProposal `json:"rules"`
	// Until is when the approval ends, an RFC 3339 time; nil for none.
	Until *time.Time `json:"until"`
}

type jobRuleProposal struct {
	Template string          `json:"template"`
	Params   json.RawMessage `json:"params"`
}

// listedTool is a tool on a proposed call list as the broker resolved it.
type listedTool struct {
	name   string // <slug>__<tool>
	tool   string // the connector's own name for it
	conn   connectors.Connector
	mode   connectors.ToolMode
	schema json.RawMessage
	// used is the connection the job's calls to it go through: the owner's
	// own, or a shared one.
	used connectors.Connection
}

// call is l as a grant and a plan's pins keep it.
func (l listedTool) call() model.JobConnectorCall {
	return model.JobConnectorCall{Tool: l.name, ConnectorID: connectors.PinOf(l.conn.ID, l.used.ID), ConnectorURL: l.conn.URL, Mode: string(l.mode), Account: l.used.Label()}
}

// Plan checks p as a proposal by the person in ctx, in the order of the
// spec's call stack: whether job plans are on (Q88); who proposes; then
// the proposer's limit (Throttle); the proposal's shape and limits; the
// job, by the jobs routes' checks; each call as the broker plans one for
// its owner (identify, authorize, token, resolve, and the org rules in
// phase propose), refusing the built-in Frames connector's tools (Q82);
// the job rules against the listed tools; then every example Tapas derives
// for them, by the job's rules and, for an allowed one, by the org rules,
// with the input a run would have under each trigger it may have (Q41,
// Q61). Rules that cannot answer are Tapas's failure (502), never the
// proposal's. Every refusal is a *Refusal but the job's own, which is the
// jobs routes' answer as it is.
func (a *JobAction) Plan(ctx context.Context, p actions.Proposal) (actions.Planned, error) {
	if a.b == nil {
		return actions.Planned{}, &Refusal{Kind: RefusedUnsupported, Message: reasons.Msg(reasons.MsgConnectorsOff)}
	}
	if !a.o.Enabled {
		return actions.Planned{}, errPlansOff()
	}
	caller := a.callerOf(ctx)
	if r := mayPropose(caller, p, a.o.Supported); r != nil {
		return actions.Planned{}, r
	}
	if a.o.Throttle != nil {
		if err := a.o.Throttle(ctx); err != nil {
			return actions.Planned{}, err
		}
	}
	prop, r := readJobProposal(p.Params[jobParam])
	if r != nil {
		return actions.Planned{}, r
	}
	if r := a.untilAhead(prop); r != nil {
		return actions.Planned{}, r
	}
	if n := utf8.RuneCountInString(strings.TrimSpace(p.Params[actions.WordsParam])); n == 0 || n > maxJobWords {
		return actions.Planned{}, &Refusal{Kind: RefusedRejected, Message: reasons.Msg(reasons.MsgJobPlanWords, maxJobWords)}
	}
	planned, err := a.jobs.PlanJob(ctx, p.Target, prop.Job)
	if err != nil {
		return actions.Planned{}, err
	}
	if r := agentMayPlan(caller.AgentApp && !caller.Trusted, planned); r != nil {
		return actions.Planned{}, r
	}
	listed, r := a.b.listJobCalls(ctx, caller, prop.Calls, nil)
	if r != nil {
		return actions.Planned{}, r
	}
	rules, examples, r := a.b.checkJobRules(ctx, caller, agentOf(caller), "", planned, jobRuleUses(prop.Rules), listed)
	if r != nil {
		return actions.Planned{}, r
	}
	return jobPlanned(caller, p, prop, planned, listed, rules, examples), nil
}

// mayPropose refuses a proposal its caller may not make: from a browser
// session (connector calls are an agent's), from any token but a person's
// own or their coding agent's (a job's tokens included, Q20), for another
// person (owner only), or on a platform whose jobs do not run on
// Kubernetes (Q23).
func mayPropose(c connectors.Caller, p actions.Proposal, supported bool) *Refusal {
	switch {
	case c.Token.ID == "":
		return &Refusal{Kind: RefusedForbidden, Message: reasons.Msg(reasons.MsgConnectorForAgents)}
	case c.Job != nil || c.Token.Job != "" || !c.MayUseConnectors():
		return &Refusal{Kind: RefusedForbidden, Message: reasons.Msg(reasons.MsgJobPlanTokenRefused)}
	case p.Owner != "" && p.Owner != c.Principal.ID:
		return &Refusal{Kind: RefusedForbidden, Message: reasons.Msg(reasons.MsgJobPlanOwnerOnly)}
	case !supported:
		return &Refusal{Kind: RefusedUnsupported, Message: reasons.Msg(reasons.MsgJobPlanUnsupported)}
	}
	return nil
}

// readJobProposal is raw read strictly, within the limits of a grant
// (model.MaxJobCalls, MaxJobRuleUses), each tool listed once. One that
// cannot be read is refused with what is wrong with it said first, then
// what to send (MsgJobPlanBodyInvalid): an agent that is told only the
// second sends the same again.
func readJobProposal(raw string) (jobProposal, *Refusal) {
	rejected := func(code reasons.MessageCode, args ...any) (jobProposal, *Refusal) {
		return jobProposal{}, &Refusal{Kind: RefusedRejected, Message: reasons.Msg(code, args...)}
	}
	unread := func(code reasons.MessageCode, args ...any) (jobProposal, *Refusal) {
		return jobProposal{}, &Refusal{Kind: RefusedRejected, Message: reasons.Msg(code, args...) + " " + reasons.Msg(reasons.MsgJobPlanBodyInvalid)}
	}
	data := bytes.TrimSpace([]byte(raw))
	switch {
	case len(data) == 0:
		return unread(reasons.MsgJobPlanBodyMissing)
	case data[0] != '{' || !json.Valid(data):
		return unread(reasons.MsgJobPlanBodyNotJSON)
	case !namesOnce(data):
		return unread(reasons.MsgJobPlanBodyTwice)
	}
	switch field, inRule, ok := undeclared(data, "job", "calls", "rules", "until"); {
	case !ok:
		return rejected(reasons.MsgJobPlanBodyInvalid)
	case field != "" && inRule:
		return unread(reasons.MsgJobPlanRuleField, field)
	case field != "":
		return unread(reasons.MsgJobPlanBodyField, field)
	}
	var prop jobProposal
	if json.Unmarshal(data, &prop) != nil {
		return rejected(reasons.MsgJobPlanBodyInvalid)
	}
	if body := bytes.TrimSpace(prop.Job); len(body) == 0 || body[0] != '{' {
		return unread(reasons.MsgJobPlanBodyJobNotObject)
	}
	switch {
	case len(prop.Calls) == 0:
		return rejected(reasons.MsgJobPlanNoCalls)
	case len(prop.Calls) > model.MaxJobCalls:
		return rejected(reasons.MsgJobPlanTooManyCalls, model.MaxJobCalls)
	case len(prop.Rules) > model.MaxJobRuleUses:
		return rejected(reasons.MsgJobPlanTooManyRules, model.MaxJobRuleUses)
	}
	seen := map[string]bool{}
	for _, name := range prop.Calls {
		if seen[name] {
			return rejected(reasons.MsgJobPlanCallTwice, name)
		}
		seen[name] = true
	}
	return prop, nil
}

// undeclared is the first key, in order, of the proposal raw (one JSON
// object) that is not one of fields spelled exactly as declared, or of
// one of its rules (inRule); "" when there is none. encoding/json matches
// keys without case, and the stored proposal must keep the one spelling
// every reader takes. ok is false when the rules are no list of objects, or
// until is no string.
func undeclared(raw []byte, fields ...string) (field string, inRule, ok bool) {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return "", false, false
	}
	if k := keyNotAmong(top, fields...); k != "" {
		return k, false, true
	}
	if until, ok := top["until"]; ok && !bytes.HasPrefix(bytes.TrimSpace(until), []byte(`"`)) {
		return "", false, false // null would read as no end date
	}
	var rules []json.RawMessage
	if top["rules"] != nil && json.Unmarshal(top["rules"], &rules) != nil {
		return "", false, false
	}
	for _, r := range rules {
		var rule map[string]json.RawMessage
		if json.Unmarshal(r, &rule) != nil {
			return "", false, false
		}
		if k := keyNotAmong(rule, "template", "params"); k != "" {
			return k, true, true
		}
	}
	return "", false, true
}

// keyNotAmong is the first key of m, in order, that is not one of keys; ""
// when each is.
func keyNotAmong(m map[string]json.RawMessage, keys ...string) string {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !slices.Contains(keys, k) {
			return k
		}
	}
	return ""
}

// listJobCalls resolves each of names as a call caller could make: the
// steps of a planned call (identify, authorize, token, resolve, then
// checkPolicy: the org rules in phase propose, as for a connector call's
// plan), with a tool of the built-in Frames connector, known by its id once
// authorize found it, refused after authorize (Q82). The first refusal ends
// the list, naming its tool. A call the org rules hold for approval passes
// (Q84): asked in phase propose with no grant, rules that hold every send
// unapproved would hold any job's; whether a job may make the call
// unattended is decided by its derived examples, asked with grant set. Org
// rules that could not answer are Tapas's failure, not the proposal's.
//
// Applying a plan (ap set), its owner approves in the browser: the steps
// run as for an approved call, so the call list must be the plan's and
// each connector the one it pinned, by id and address (authorize), with
// the admin's mode it had then; anything else is a connector changed since
// planning (409). The org rules are then asked as at proposal, about the
// agent that proposed it.
func (b *Broker) listJobCalls(ctx context.Context, caller connectors.Caller, names []string, ap *jobApproval) ([]listedTool, *Refusal) {
	return b.listCalls(ctx, caller, names, ap, jobListWords)
}

// listWords are the catalog's words for a list's refusals: a tool refused
// (the tool, why) and a Frames tool (the tool).
type listWords struct{ refused, frames reasons.MessageCode }

var jobListWords = listWords{refused: reasons.MsgJobPlanCallRefused, frames: reasons.MsgJobPlanFramesTool}

// listCalls is listJobCalls with the words of the list it checks.
func (b *Broker) listCalls(ctx context.Context, caller connectors.Caller, names []string, ap *jobApproval, words listWords) ([]listedTool, *Refusal) {
	out := make([]listedTool, 0, len(names))
	for i, name := range names {
		c := &call{phase: phasePlan, caller: caller, name: name, started: b.c.Now()}
		var pin model.JobConnectorCall
		if ap != nil {
			if len(ap.pins) != len(names) || ap.pins[i].Tool != name {
				return nil, &Refusal{Kind: RefusedChanged, Message: reasons.Msg(words.refused, name, reasons.Msg(reasons.MsgConnectorCallChanged))}
			}
			pin = ap.pins[i]
			c.phase, c.proposer = phaseApply, ap.proposer
			c.approved = approvedFor(pin.ConnectorID, pin.ConnectorURL)
		}
		res := b.identify(ctx, c)
		if res == nil {
			res = b.authorize(ctx, c)
		}
		if res == nil && c.conn.ID == connectors.FramesConnectorID {
			return nil, &Refusal{Kind: RefusedRejected, Message: reasons.Msg(words.frames, name)}
		}
		if res == nil {
			res = b.token(ctx, c)
		}
		if res == nil {
			res = b.resolve(ctx, c)
		}
		if res == nil && ap != nil && string(c.mode) != pin.Mode {
			res = errorResult(c, outcomeConnectorChanged, reasons.Msg(reasons.MsgConnectorCallChanged))
		}
		if res == nil {
			c.phase = phasePlan // the org rules are asked as at proposal
			res = b.checkPolicy(ctx, c)
		}
		if res != nil && c.policyFailed {
			slog.Error("a job-connectors proposal cannot be checked: the org rules did not answer", "tool", name)
			return nil, &Refusal{Kind: RefusedUnavailable, Message: serverError}
		}
		if res != nil {
			r := refusal(c, res).(*Refusal)
			r.Message = reasons.Msg(words.refused, name, r.Message)
			return nil, r
		}
		out = append(out, listedTool{name: name, tool: c.tool, conn: c.conn, mode: c.mode, schema: schemaOf(c.listed), used: c.used})
	}
	return out, nil
}

// schemaOf is t's listed input schema as JSON; empty when it has none.
func schemaOf(t *sdk.Tool) json.RawMessage {
	if t == nil || t.InputSchema == nil {
		return nil
	}
	b, err := json.Marshal(t.InputSchema)
	if err != nil {
		return nil
	}
	return b
}

// checkJobRules has the job rules checked against the listed tools and
// worded (templates, parameters, coverage, listed arguments, the rule each
// write tool needs: Q64, Q70), derives their examples for the owner's
// email from their row, and checks each example: the job's rules must
// decide it as it is labelled, and an allowed one must be allowed by the
// org rules too, with the input a run would have, agent having proposed
// it under plan (empty until the plan exists). A refusal by the rules'
// own checks, which word it plainly, is given inside a catalog message.
func (b *Broker) checkJobRules(ctx context.Context, caller connectors.Caller, agent policy.Agent, plan string,
	planned connectors.JobPlanned, uses []policy.JobRuleUse, listed []listedTool) ([]policy.Rule, []policy.Example, *Refusal) {
	jp := b.c.JobPolicy
	if jp == nil {
		slog.Error("a job-connectors proposal cannot be checked: no job rules are configured")
		return nil, nil, &Refusal{Kind: RefusedUnavailable, Message: serverError}
	}
	tools := make([]policy.UsedTool, len(listed))
	byName := make(map[string]listedTool, len(listed))
	for i, l := range listed {
		// The catalogue id is the stored connector's, never the caller's
		// word: coverage is decided by it.
		tools[i] = policy.UsedTool{Catalog: l.conn.CatalogID, Tool: l.name, Mode: string(l.mode), Schema: l.schema,
			Destinations: catalog.ToolDestinations(l.conn.CatalogID, l.tool)}
		byName[l.name] = l
	}
	rulesRefused := func(err error) *Refusal {
		return &Refusal{Kind: RefusedRejected, Message: reasons.Msg(reasons.MsgJobPlanRulesRefused, strings.TrimRight(err.Error(), "."))}
	}
	rules, err := jp.Describe(ctx, uses, tools)
	if err != nil {
		return nil, nil, rulesRefused(err)
	}
	if len(rules) != len(uses) {
		slog.Error("the job rules worded a number of rules other than the uses", "uses", len(uses), "rules", len(rules))
		return nil, nil, &Refusal{Kind: RefusedUnavailable, Message: serverError}
	}
	examples, err := jp.Derive(ctx, uses, caller.Principal.Email)
	if err != nil {
		return nil, nil, rulesRefused(err)
	}
	// A scheduled job may also be run on demand: each example is asked as
	// both.
	triggers := []string{"manual"}
	if planned.Schedule != "" {
		triggers = []string{"schedule", "manual"}
	}
	for _, ex := range examples {
		l, ok := byName[ex.Tool]
		if !ok {
			slog.Error("a derived example names a tool off the call list", "tool", ex.Tool)
			return nil, nil, &Refusal{Kind: RefusedUnavailable, Message: serverError}
		}
		for _, trigger := range triggers {
			in := exampleInput(caller, agent, plan, planned, l, ex, trigger)
			w := &jobWatch{JobChecker: jp}
			if d := policy.EvaluateJob(ctx, w, uses, in); w.failed || (d.Effect != policy.Allow) != ex.Denied {
				// The page would show an example the rules do not decide
				// as shown, or the rules cannot decide it: Tapas's
				// templates are at fault, not the proposal.
				slog.Error("the job rules do not decide a derived example as labelled", "example", ex.Title, "tool", ex.Tool,
					"trigger", trigger, "denied", ex.Denied, "effect", d.Effect, "failed", w.failed)
				return nil, nil, &Refusal{Kind: RefusedUnavailable, Message: serverError}
			}
			if ex.Denied {
				continue
			}
			d, failed := b.orgDecision(ctx, in)
			if failed {
				slog.Error("a job-connectors proposal cannot be checked: the org rules did not answer", "example", ex.Title, "tool", ex.Tool)
				return nil, nil, &Refusal{Kind: RefusedUnavailable, Message: serverError}
			}
			if r := orgRefusal(ex, d, planned.Schedule != "" && trigger == "manual"); r != nil {
				return nil, nil, r
			}
		}
	}
	return rules, examples, nil
}

// jobWatch is a job rule checker that notes when it did not answer validly:
// an error, or an effect other than allow or deny.
type jobWatch struct {
	policy.JobChecker
	failed bool
}

func (w *jobWatch) CheckJob(ctx context.Context, uses []policy.JobRuleUse, in policy.Input) (policy.Decision, error) {
	d, err := w.JobChecker.CheckJob(ctx, uses, in)
	w.failed = w.failed || err != nil || d.Effect != policy.Allow && d.Effect != policy.Deny
	return d, err
}

// orgRefusal is why the org rules' decision d refuses the allowed example
// ex, naming it; nil when they allow it. A hold refuses: nobody is there to
// approve a job's call. onDemand says the decision is for a run on demand
// of a scheduled job, which the words then name.
func orgRefusal(ex policy.Example, d policy.Decision, onDemand bool) *Refusal {
	reason := strings.TrimRight(strings.TrimSpace(d.Reason), ".")
	denied, held, heldNoReason := reasons.MsgJobPlanExampleDenied, reasons.MsgJobPlanExampleHeld, reasons.MsgJobPlanExampleHeldNoReason
	if onDemand {
		denied, held, heldNoReason = reasons.MsgJobPlanExampleDeniedOnDemand, reasons.MsgJobPlanExampleHeldOnDemand, reasons.MsgJobPlanExampleHeldOnDemandNoReason
	}
	switch {
	case d.Effect == policy.Allow:
		return nil
	case d.Effect == policy.RequireApproval && reason == "":
		return &Refusal{Kind: RefusedRejected, Message: reasons.Msg(heldNoReason, ex.Title, ex.Tool)}
	case d.Effect == policy.RequireApproval:
		return &Refusal{Kind: RefusedRejected, Message: reasons.Msg(held, ex.Title, ex.Tool, reason)}
	}
	return &Refusal{Kind: RefusedRejected, Message: reasons.Msg(denied, ex.Title, ex.Tool, reason)}
}

// exampleInput is the input a run of the job would give the rules for the
// example ex of the listed tool l, as checkJob builds it: the phase by the
// tool's mode (read, or apply for a write, Q61), grant set with its plan
// (empty until the plan exists) and the owner approving, the job by name
// (a new job has no id yet), the run by trigger with the example's count,
// the proposing agent, and the owner's email from their row. The agent's
// token is left empty: the job's connector token does not exist yet.
func exampleInput(caller connectors.Caller, agent policy.Agent, plan string, planned connectors.JobPlanned, l listedTool, ex policy.Example, trigger string) policy.Input {
	phase := policy.PhaseApply
	if l.mode == connectors.ToolRead {
		phase = policy.PhaseRead
	}
	agent.Token = ""
	return policy.Input{
		Checkpoint: policy.CheckpointToolCall,
		Phase:      phase,
		Who:        policy.Who{Person: caller.Principal.ID, Email: caller.Principal.Email, Groups: caller.Principal.Groups},
		Agent:      agent,
		Where:      policy.Where{Connector: l.conn.Slug, Tool: l.tool, Mode: string(l.mode)},
		Connection: connectionOf(l.used),
		What:       policy.What{Arguments: ex.Arguments},
		Grant:      &policy.Grant{Plan: plan, By: caller.Principal.ID},
		Job:        &policy.Job{Name: planned.Name},
		Run:        &policy.Run{Trigger: trigger, Calls: ex.Calls},
	}
}

// plannedFields are the fields of a planned job that jobPlanned shows, or
// that only applying it compares. One added later and not named here is said
// not to be shown.
var plannedFields = map[reflect.Type][]string{
	reflect.TypeFor[connectors.JobPlanned](): {
		"Creates", "Name", "Template", "Schedule", "Command", "Secrets", "APIToken", "DisplayName", "Settings", "Unshown", "Had",
		"ID", "Version", "RunsDigest", "Size", "Namespace", "OwnerEmail",
	},
	reflect.TypeFor[actions.Change]():      nil,
	reflect.TypeFor[model.JobConnectors](): nil,
}

// unchecked reports whether no rule checks what the job sends in the write c:
// each on it only counts its calls.
func unchecked(c actions.JobPlanCall, rules []actions.JobPlanRule) bool {
	return c.Mode != string(connectors.ToolRead) && !slices.ContainsFunc(rules, func(r actions.JobPlanRule) bool {
		return r.Tool == c.Tool && r.Template != policy.TemplateMaxCallsPerRun
	})
}

// hadOf is the calls, rules and end date of had, the job's grant before the plan, as
// the plan shows its own; a connector has the name it has among calls.
func hadOf(had *model.JobConnectors, listed []listedTool) *actions.JobPlanHad {
	if had == nil {
		return nil
	}
	out := &actions.JobPlanHad{Calls: []actions.JobPlanCall{}, Rules: []actions.JobPlanRule{}, Until: utc(had.Until)}
	for i, r := range had.Described {
		rule := actions.JobPlanRule{Template: r.Template, Title: r.Title, Description: r.Description}
		if i < len(had.Rules) {
			rule.Tool = had.Rules[i].Tool()
		}
		out.Rules = append(out.Rules, rule)
	}
	for _, c := range had.Calls {
		slug, _, _ := connectors.SplitTool(c.Tool)
		call := actions.JobPlanCall{Connector: slug, ConnectorName: slug, Address: c.ConnectorURL, Tool: c.Tool, Mode: c.Mode, Account: c.Account}
		id, _ := connectors.SplitPin(c.ConnectorID)
		if i := slices.IndexFunc(listed, func(l listedTool) bool { return l.conn.ID == id }); i >= 0 {
			call.ConnectorName = listed[i].conn.Name
		}
		call.Unchecked = unchecked(call, out.Rules)
		out.Calls = append(out.Calls, call)
	}
	return out
}

// jobPlanned is the checked proposal as its plan: the parameters applying
// it checks again, and what the approval page shows (Planned.Job).
func jobPlanned(caller connectors.Caller, p actions.Proposal, prop jobProposal, planned connectors.JobPlanned,
	listed []listedTool, rules []policy.Rule, examples []policy.Example) actions.Planned {
	pins := make([]model.JobConnectorCall, len(listed))
	calls := make([]actions.JobPlanCall, len(listed))
	for i, l := range listed {
		pins[i] = l.call()
		calls[i] = actions.JobPlanCall{Connector: l.conn.Slug, ConnectorName: l.conn.Name, Address: l.conn.URL, Tool: l.name, Mode: string(l.mode), Account: l.used.Label()}
	}
	worded := make([]actions.JobPlanRule, len(rules))
	for i, r := range rules {
		worded[i] = actions.JobPlanRule{Template: prop.Rules[i].Template, Tool: model.JobRuleUse{Template: prop.Rules[i].Template, Params: prop.Rules[i].Params}.Tool(), Title: r.Title, Description: r.Description}
	}
	for i, c := range calls {
		calls[i].Unchecked = unchecked(c, worded)
	}
	unshown := planned.Unshown
	if actions.Unlisted(planned, plannedFields) {
		unshown = append(slices.Clone(unshown), "one of its settings")
	}
	shown := make([]actions.JobPlanExample, len(examples))
	for i, ex := range examples {
		shown[i] = actions.JobPlanExample{Title: ex.Title, Tool: ex.Tool, Arguments: ex.Arguments, Calls: ex.Calls, Expect: expectOf(ex)}
	}
	var body bytes.Buffer
	_ = json.Compact(&body, []byte(p.Params[jobParam])) // read by readJobProposal
	pinned, _ := json.Marshal(pins)                     // strings only: cannot fail
	agent, _ := json.Marshal(agentOf(caller))           // strings only: cannot fail
	pin, _ := json.Marshal(planned.Pin())               // strings, a number and a bool: cannot fail
	summary := reasons.MsgActionJobChange
	if planned.Creates {
		summary = reasons.MsgActionJobCreate
	}
	return actions.Planned{
		Proposal: actions.Proposal{
			Action: actions.JobConnectors, Target: p.Target, Owner: caller.Principal.ID,
			Params: map[string]string{
				jobParam: body.String(), jobPinParam: string(pin), pinsParam: string(pinned),
				agentParam: string(agent), trustedParam: strconv.FormatBool(caller.Trusted),
				actions.WordsParam: strings.TrimSpace(p.Params[actions.WordsParam]),
			},
		},
		TargetName: planned.Name,
		Summary:    reasons.Msg(summary, planned.Name),
		Changes:    []actions.Change{},
		Job: &actions.JobPlan{
			Creates: planned.Creates, RunsAs: caller.Principal.ID, Template: planned.Template,
			Schedule: planned.Schedule, Command: planned.Command, Secrets: planned.Secrets,
			Calls: calls, Rules: worded, Examples: shown, Until: utc(prop.Until),
			DisplayName: planned.DisplayName, Settings: planned.Settings, Unshown: unshown,
			Had: hadOf(planned.Had, listed),
		},
	}
}
