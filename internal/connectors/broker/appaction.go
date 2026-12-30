package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/catalog"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// The parameters of an app-connectors proposal and of its plan, as for a
// job's (jobaction.go): the proposal is appParam alone; its plan adds the
// app as planned (appPinParam), the calls as pinned (pinsParam), and the
// proposing agent and whether it was trusted (agentParam, trustedParam).
const (
	// appParam is the proposal, a JSON object:
	// {"calls": ["<slug>__<tool>", ...], "rules": [{"template": "<id>", "params": {...}}, ...], "until": "<RFC 3339>"}.
	appParam = "app"
	// appPinParam is connectors.AppPin as JSON.
	appPinParam = "appPin"
)

// AppWriter reads and writes the caller's app for the app-connectors
// action, with the checks of the apps routes, as the person in ctx: the
// apps API in production.
type AppWriter interface {
	// PlanApp reads the caller's own app target. Its error is the apps
	// routes' own answer (an app that is not theirs is not found).
	PlanApp(ctx context.Context, target string) (connectors.AppPlanned, error)
	// ApplyApp writes c as the app's grant, refusing when the app is no
	// longer the one pinned as planned.
	ApplyApp(ctx context.Context, target string, pin connectors.AppPin, c model.AppConnectors) error
}

// AppActionOptions are the platform's settings for the app-connectors
// action.
type AppActionOptions struct {
	// Enabled is connectors.appCalls.enabled: false refuses every proposal and
	// every approval with MsgAppPlansOff.
	Enabled bool
	// Throttle spends the proposer's limit once the checks of who proposes
	// have passed; nil limits nothing.
	Throttle func(context.Context) error
}

// AppAction is the app-connectors catalog action: a coding agent proposes
// the connector calls the owner's app may make as each person using it, and
// the job rule templates that limit them; the owner approves the list in
// the browser. A nil Broker (connectors are off) refuses every proposal.
func (b *Broker) AppAction(callerOf func(context.Context) connectors.Caller, apps AppWriter, o AppActionOptions) *AppAction {
	return &AppAction{b: b, callerOf: callerOf, apps: apps, o: o}
}

// AppAction is the app-connectors catalog action.
type AppAction struct {
	b        *Broker
	callerOf func(context.Context) connectors.Caller
	apps     AppWriter
	o        AppActionOptions
}

func (a *AppAction) Info() actions.Info {
	return actions.Info{
		ID:      actions.AppConnectors,
		Summary: "Set the connector calls an app may make as the people using it, and the rules that limit them",
		Params: []actions.Param{{Name: appParam, Doc: `A JSON object: {"calls": ["<connector>__<tool>", ...], ` +
			`"rules": [{"template": "<id>", "params": {...}}, ...]}, and optionally "until", when the approval ends.`}},
		Hidden: true,
	}
}

// PlanAudit names the app a plan of p acts on in the audit log, by the id
// it was planned against.
func (a *AppAction) PlanAudit(p actions.Proposal) plans.Audit {
	var pin connectors.AppPin
	_ = json.Unmarshal([]byte(p.Params[appPinParam]), &pin)
	return plans.Audit{Kind: "app", Name: p.Target, ID: pin.ID, Owner: p.Owner}
}

// appListWords are the words of an app's call list refusals.
var appListWords = listWords{refused: reasons.MsgAppPlanCallRefused, frames: reasons.MsgAppPlanFramesTool}

// off refuses while connectors or app plans are off.
func (a *AppAction) off() *Refusal {
	switch {
	case a.b == nil:
		return &Refusal{Kind: RefusedUnsupported, Message: reasons.Msg(reasons.MsgConnectorsOff)}
	case !a.o.Enabled:
		return &Refusal{Kind: RefusedUnsupported, Message: reasons.Msg(reasons.MsgAppPlansOff)}
	}
	return nil
}

// Plan checks p as a proposal by the person in ctx: app plans are on; the
// caller is a person's own token or their coding agent's, for their own
// app; the proposer's limit; the proposal's shape; the app, which must run
// only code its owner writes; each call as planned for the owner
// (listJobCalls, Frames refused); and the rules, which may only be ones
// worded for any app (appRuleRefusal) and are checked against the listed
// tools by the job rules. A write tool needs no rule: each of its calls
// then asks the person using the app.
func (a *AppAction) Plan(ctx context.Context, p actions.Proposal) (actions.Planned, error) {
	if r := a.off(); r != nil {
		return actions.Planned{}, r
	}
	caller := a.callerOf(ctx)
	if r := mayProposeApp(caller, p); r != nil {
		return actions.Planned{}, r
	}
	if a.o.Throttle != nil {
		if err := a.o.Throttle(ctx); err != nil {
			return actions.Planned{}, err
		}
	}
	prop, r := readAppProposal(p.Params[appParam])
	if r != nil {
		return actions.Planned{}, r
	}
	if r := (&JobAction{b: a.b}).untilAhead(jobProposal{Until: prop.Until}); r != nil {
		return actions.Planned{}, r
	}
	planned, err := a.apps.PlanApp(ctx, p.Target)
	if err != nil {
		return actions.Planned{}, err
	}
	if planned.OthersCode {
		return actions.Planned{}, &Refusal{Kind: RefusedRejected, Message: reasons.Msg(reasons.MsgAppPlanOthersCode, planned.DisplayName)}
	}
	listed, r := a.b.listCalls(ctx, caller, prop.Calls, nil, appListWords)
	if r != nil {
		return actions.Planned{}, r
	}
	rules, r := a.b.checkAppRules(ctx, prop.Rules, listed)
	if r != nil {
		return actions.Planned{}, r
	}
	return appPlanned(caller, p, prop, planned, listed, rules), nil
}

// Apply writes the approved plan p for its owner, who approves it in the
// browser: every check of Plan again, as the owner, with the agent that
// proposed it as recorded then; the app and each call's connector, by id,
// address and the admin's mode, compared with the plan's (409: the agent
// proposes again); then the grant is written. Nothing is written when any
// check refuses.
func (a *AppAction) Apply(ctx context.Context, p actions.Proposal) error {
	if r := a.off(); r != nil {
		return r
	}
	caller := a.callerOf(ctx)
	switch {
	case caller.Token.ID != "":
		return &Refusal{Kind: RefusedForbidden, Message: reasons.Msg(reasons.MsgPlanSessionOnly)}
	case p.Owner != caller.Principal.ID:
		return &Refusal{Kind: RefusedForbidden, Message: reasons.Msg(reasons.MsgAppPlanOwnerOnly)}
	}
	prop, r := readAppProposal(p.Params[appParam])
	if r != nil {
		return r
	}
	if r := (&JobAction{b: a.b}).untilAhead(jobProposal{Until: prop.Until}); r != nil {
		return r
	}
	ap, pin, r := readAppApproval(p.Params)
	if r != nil {
		return r
	}
	ap.plan = plans.ApplyingID(ctx)
	planned, err := a.apps.PlanApp(ctx, p.Target)
	if err != nil {
		return err
	}
	if planned.Pin() != pin {
		return &Refusal{Kind: RefusedChanged, Message: reasons.Msg(reasons.MsgAppPlanChanged)}
	}
	if planned.OthersCode {
		return &Refusal{Kind: RefusedRejected, Message: reasons.Msg(reasons.MsgAppPlanOthersCode, planned.DisplayName)}
	}
	caller.Principal.Email = planned.OwnerEmail
	listed, r := a.b.listCalls(ctx, caller, prop.Calls, ap, appListWords)
	if r != nil {
		return r
	}
	rules, r := a.b.checkAppRules(ctx, prop.Rules, listed)
	if r != nil {
		return r
	}
	g := model.AppConnectors{
		Plan: ap.plan, ApprovedBy: caller.Principal.ID, ApprovedAt: a.b.c.Now(),
		ProposedBy: ap.agent.Name, ProposedByName: ap.agent.App, OwnerEmail: planned.OwnerEmail, Until: utc(prop.Until),
	}
	for _, l := range listed {
		g.Calls = append(g.Calls, model.JobConnectorCall{Tool: l.name, ConnectorID: l.conn.ID, ConnectorURL: l.conn.URL, Mode: string(l.mode)})
	}
	for i, u := range prop.Rules {
		g.Rules = append(g.Rules, model.JobRuleUse{Template: u.Template, Params: u.Params})
		g.Described = append(g.Described, model.JobRule{Title: rules[i].Title, Description: rules[i].Description, Template: u.Template})
	}
	return a.apps.ApplyApp(ctx, p.Target, pin, g)
}

// mayProposeApp refuses a proposal its caller may not make: from a browser
// session, from any token but a person's own or their coding agent's (an
// app's or a job's included), or for another person's app.
func mayProposeApp(c connectors.Caller, p actions.Proposal) *Refusal {
	switch {
	case c.Token.ID == "":
		return &Refusal{Kind: RefusedForbidden, Message: reasons.Msg(reasons.MsgConnectorForAgents)}
	case c.Job != nil || c.App != nil || c.Token.Job != "" || !c.MayUseConnectors():
		return &Refusal{Kind: RefusedForbidden, Message: reasons.Msg(reasons.MsgAppPlanTokenRefused)}
	case p.Owner != "" && p.Owner != c.Principal.ID:
		return &Refusal{Kind: RefusedForbidden, Message: reasons.Msg(reasons.MsgAppPlanOwnerOnly)}
	}
	return nil
}

// appProposal is the appParam object, read strictly.
type appProposal struct {
	Calls []string          `json:"calls"`
	Rules []jobRuleProposal `json:"rules"`
	Until *time.Time        `json:"until"`
}

// readAppProposal is raw read strictly, within the limits of a grant
// (model.MaxJobCalls, MaxJobRuleUses), each tool listed once; every key
// spelled as declared, none twice, and nothing after the object.
func readAppProposal(raw string) (appProposal, *Refusal) {
	rejected := func(code reasons.MessageCode, args ...any) (appProposal, *Refusal) {
		return appProposal{}, &Refusal{Kind: RefusedRejected, Message: reasons.Msg(code, args...)}
	}
	var prop appProposal
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if !namesOnce([]byte(raw)) || dec.Decode(&prop) != nil {
		return rejected(reasons.MsgAppPlanBodyInvalid)
	}
	if _, err := dec.Token(); err != io.EOF || !appSpelledAsDeclared([]byte(raw)) {
		return rejected(reasons.MsgAppPlanBodyInvalid)
	}
	switch {
	case len(prop.Calls) == 0:
		return rejected(reasons.MsgAppPlanNoCalls)
	case len(prop.Calls) > model.MaxJobCalls:
		return rejected(reasons.MsgAppPlanTooManyCalls, model.MaxJobCalls)
	case len(prop.Rules) > model.MaxJobRuleUses:
		return rejected(reasons.MsgAppPlanTooManyRules, model.MaxJobRuleUses)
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

// appSpelledAsDeclared is spelledAsDeclared for an app's proposal: its
// keys are calls, rules and until.
func appSpelledAsDeclared(raw []byte) bool {
	var top map[string]json.RawMessage
	if !keysAmong(raw, &top, "calls", "rules", "until") {
		return false
	}
	if until, ok := top["until"]; ok && !bytes.HasPrefix(bytes.TrimSpace(until), []byte(`"`)) {
		return false
	}
	var rules []json.RawMessage
	if json.Unmarshal(top["rules"], &rules) != nil && top["rules"] != nil {
		return false
	}
	for _, r := range rules {
		if !keysAmong(r, new(map[string]json.RawMessage), "template", "params") {
			return false
		}
	}
	return true
}

// readAppApproval reads what Plan stored beside the proposal; one it cannot
// read is Tapas's own failure.
func readAppApproval(params map[string]string) (*jobApproval, connectors.AppPin, *Refusal) {
	ap := &jobApproval{proposer: params[agentParam]}
	var pin connectors.AppPin
	err := json.Unmarshal([]byte(params[appPinParam]), &pin)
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
		slog.Error("an approved app-connectors plan cannot be read", "err", err)
		return nil, pin, &Refusal{Kind: RefusedUnavailable, Message: serverError}
	}
	return ap, pin, nil
}

// appRuleRefusal is why rule i (from 0) cannot limit an app's calls: the
// job rule templates whose words are about a job (its owner, its run) are
// not for apps, and nor is an argument limit to the owner's address. The
// templates left are repo-in-orgs and argument-limits.
func appRuleRefusal(i int, u jobRuleProposal) *Refusal {
	notForApps := &Refusal{Kind: RefusedRejected, Message: reasons.Msg(reasons.MsgAppPlanRuleNotForApps, i+1, u.Template)}
	switch u.Template {
	case policy.TemplateRepoInOrgs:
		return nil
	case policy.TemplateArgumentLimits:
		var p struct {
			Limits []map[string]json.RawMessage `json:"limits"`
		}
		_ = json.Unmarshal(u.Params, &p) // a malformed use is the job rules' to refuse
		if slices.ContainsFunc(p.Limits, func(l map[string]json.RawMessage) bool { _, ok := l["isOwner"]; return ok }) {
			return notForApps
		}
		return nil
	}
	return notForApps
}

// checkAppRules checks the rules of an app's proposal against its listed
// tools and words them: only the templates worded for any app
// (appRuleRefusal), checked by the job rules against the tools they name.
// A listed tool no rule names is left out of that check, so a write may go
// without a rule.
func (b *Broker) checkAppRules(ctx context.Context, rules []jobRuleProposal, listed []listedTool) ([]policy.Rule, *Refusal) {
	for i, u := range rules {
		if r := appRuleRefusal(i, u); r != nil {
			return nil, r
		}
	}
	if len(rules) == 0 {
		return nil, nil
	}
	jp := b.c.JobPolicy
	if jp == nil {
		slog.Error("an app-connectors proposal cannot be checked: no job rules are configured")
		return nil, &Refusal{Kind: RefusedUnavailable, Message: serverError}
	}
	named := map[string]bool{}
	for _, u := range rules {
		named[model.JobRuleUse{Template: u.Template, Params: u.Params}.Tool()] = true
	}
	tools := make([]policy.UsedTool, 0, len(listed))
	for _, l := range listed {
		if !named[l.name] {
			continue
		}
		tools = append(tools, policy.UsedTool{Catalog: l.conn.CatalogID, Tool: l.name, Mode: string(l.mode), Schema: l.schema,
			Destinations: catalog.ToolDestinations(l.conn.CatalogID, l.tool)})
	}
	worded, err := jp.Describe(ctx, jobRuleUses(rules), tools)
	if err != nil {
		return nil, &Refusal{Kind: RefusedRejected, Message: reasons.Msg(reasons.MsgAppPlanRulesRefused, strings.TrimRight(err.Error(), "."))}
	}
	if len(worded) != len(rules) {
		slog.Error("the job rules worded a number of rules other than the uses", "uses", len(rules), "rules", len(worded))
		return nil, &Refusal{Kind: RefusedUnavailable, Message: serverError}
	}
	return worded, nil
}

// appPlanned is the checked proposal as its plan: the parameters applying
// it checks again, and what the approval page shows (Planned.App).
func appPlanned(caller connectors.Caller, p actions.Proposal, prop appProposal, planned connectors.AppPlanned,
	listed []listedTool, rules []policy.Rule) actions.Planned {
	pins := make([]model.JobConnectorCall, len(listed))
	calls := make([]actions.JobPlanCall, len(listed))
	for i, l := range listed {
		pins[i] = model.JobConnectorCall{Tool: l.name, ConnectorID: l.conn.ID, ConnectorURL: l.conn.URL, Mode: string(l.mode)}
		calls[i] = actions.JobPlanCall{Connector: l.conn.Slug, ConnectorName: l.conn.Name, Tool: l.name, Mode: string(l.mode)}
	}
	worded := make([]actions.JobPlanRule, len(rules))
	for i, r := range rules {
		u := model.JobRuleUse{Template: prop.Rules[i].Template, Params: prop.Rules[i].Params}
		worded[i] = actions.JobPlanRule{Template: u.Template, Tool: u.Tool(), Title: r.Title, Description: r.Description}
	}
	var body bytes.Buffer
	_ = json.Compact(&body, []byte(p.Params[appParam])) // read by readAppProposal
	pinned, _ := json.Marshal(pins)                     // strings only: cannot fail
	agent, _ := json.Marshal(agentOf(caller))           // strings only: cannot fail
	pin, _ := json.Marshal(planned.Pin())               // strings only: cannot fail
	return actions.Planned{
		Proposal: actions.Proposal{
			Action: actions.AppConnectors, Target: p.Target, Owner: caller.Principal.ID,
			Params: map[string]string{
				appParam: body.String(), appPinParam: string(pin), pinsParam: string(pinned),
				agentParam: string(agent), trustedParam: strconv.FormatBool(caller.Trusted),
			},
		},
		TargetName: planned.DisplayName,
		Summary:    reasons.Msg(reasons.MsgActionAppConnectors, planned.DisplayName),
		Changes:    []actions.Change{},
		App: &actions.AppPlan{
			ID: planned.ID, Name: planned.Name, DisplayName: planned.DisplayName, Owner: planned.Owner,
			Calls: calls, Rules: worded, Until: utc(prop.Until),
		},
	}
}
