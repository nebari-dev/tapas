package connectors

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/reasons"
)

// PolicyCondition is one check of a rule.
type PolicyCondition struct {
	Text    string   `json:"text,omitempty" doc:"The check in words; empty when only its Rego says it"`
	Rego    string   `json:"rego,omitempty" doc:"The line of the rule it came from; empty for a check the rule's METADATA custom.when wrote"`
	Kind    string   `json:"kind,omitempty" enum:"connector,tool,mode,person,group,agent,approval,phase" doc:"What the check is about; empty when it is not in words or custom.when wrote it"`
	Negated bool     `json:"negated,omitempty" doc:"The check holds when that is not so (not in the group, not approved)"`
	Values  []string `json:"values,omitempty" doc:"What the check compares with: connectors' slugs, tools, a group"`
}

// PolicyRule is one deny or require_approval rule as an admin reads it.
type PolicyRule struct {
	ID          string            `json:"id" doc:"Where the rule is, file:line"`
	Package     string            `json:"package"`
	Effect      string            `json:"effect" enum:"deny,require_approval" doc:"deny blocks the call; require_approval holds it for a person to approve"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	File        string            `json:"file"`
	Line        int               `json:"line"`
	Connectors  []string          `json:"connectors" doc:"The connectors' slugs the rule is about; empty: any, or its checks do not say"`
	Tools       []string          `json:"tools" doc:"The tools the rule is about; empty: any, or its checks do not say"`
	Conditions  []PolicyCondition `json:"conditions" doc:"The rule's checks in order; it applies when every one holds. From METADATA custom.when when the rule has it, else read off its body"`
	Source      string            `json:"source" doc:"The rule's Rego, METADATA included"`
}

// PolicyFile is one loaded file of rules.
type PolicyFile struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

// PolicyLoadFailure is a newer version of the rules that did not load.
type PolicyLoadFailure struct {
	Revision string `json:"revision"`
	Error    string `json:"error"`
}

// PolicySet is the connector policy rules the gateway has loaded.
type PolicySet struct {
	Revision string             `json:"revision" doc:"The loaded rules' revision; empty: none have loaded, so every connector call is denied"`
	Files    []PolicyFile       `json:"files"`
	Rules    []PolicyRule       `json:"rules"`
	Failed   *PolicyLoadFailure `json:"failed,omitempty" doc:"A newer version of the files that did not load; the rules above still decide"`
}

type policySetOutput struct{ Body PolicySet }

// PolicyTry is a connector call to check against the loaded rules.
type PolicyTry struct {
	Connector string          `json:"connector" minLength:"1" maxLength:"31" doc:"The connector's slug"`
	Tool      string          `json:"tool" minLength:"1" maxLength:"128" doc:"The tool's name, without the connector's prefix"`
	Mode      string          `json:"mode,omitempty" enum:"read,write" doc:"The tool's mode; default write"`
	Person    string          `json:"person,omitempty" maxLength:"256" doc:"Who the call is for; default the admin asking"`
	Groups    []string        `json:"groups,omitempty" maxItems:"100" doc:"That person's groups"`
	Approved  bool            `json:"approved,omitempty" doc:"Check the call as a plan a person approved, about to run"`
	Arguments json.RawMessage `json:"arguments,omitempty" doc:"The call's arguments, a JSON object"`
	Rule      string          `json:"rule,omitempty" maxLength:"300" doc:"A rule's id: the answer also says how each of its checks went"`
	Job       *PolicyTryJob   `json:"job,omitempty" doc:"Check the call as a scheduled job's run would make it: a read nobody can approve, with the job, its run and its grant in the input"`
}

// PolicyTryJob is the job whose run makes a tried call.
type PolicyTryJob struct {
	Name    string                 `json:"name" minLength:"1" maxLength:"63" doc:"The job's short name"`
	Trigger string                 `json:"trigger,omitempty" enum:"schedule,manual" doc:"What started the run; default schedule"`
	Grant   []PolicyTryGrantedTool `json:"grant,omitempty" maxItems:"8" doc:"The tools the job's owner granted it; default the tried tool alone"`
}

// PolicyTryGrantedTool is one connector of a tried job's grant.
type PolicyTryGrantedTool struct {
	Connector string   `json:"connector" minLength:"1" maxLength:"31"`
	Tools     []string `json:"tools" maxItems:"32"`
}

// PolicyTrace is how one rule's checks went for a tried call.
type PolicyTrace struct {
	Rule   string   `json:"rule"`
	Held   bool     `json:"held" doc:"Every check held, so the rule fired; what the call gets is still the decision's effect, as a deny elsewhere beats it"`
	Checks []string `json:"checks" doc:"Each check's state, in the order of the rule's conditions: held, failed, skipped (an earlier check failed) or unknown (it cannot be asked on its own). Empty when the conditions are the rule's custom.when"`
}

// PolicyRuleRef is a rule that made a decision.
type PolicyRuleRef struct {
	ID    string `json:"id" doc:"The rule's id in the rule set; empty when the rule did not name itself by its METADATA"`
	Title string `json:"title"`
}

// PolicyDecision is what the loaded rules decide for a call.
type PolicyDecision struct {
	Effect   string          `json:"effect" enum:"allow,deny,require_approval"`
	Reason   string          `json:"reason,omitempty" doc:"What the person would be told: the deciding rules' descriptions"`
	Rules    []PolicyRuleRef `json:"rules" doc:"The rules that decided it; empty for an allow, and for a deny no rule made (rules not loaded, a failed check)"`
	Revision string          `json:"revision,omitempty"`
	Trace    *PolicyTrace    `json:"trace,omitempty" doc:"With rule in the request: how that rule's checks went"`
}

type policyTryInput struct{ Body PolicyTry }

type policyDecisionOutput struct{ Body PolicyDecision }

// registerPolicies adds the admin routes that show the connector policy.
func (a *API) registerPolicies(api huma.API) {
	const base = "/api/admin/connector-policies"
	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminConnectorPolicies", Method: http.MethodGet, Path: base,
		Summary:     "The connector policy rules the gateway has loaded (platform admins)",
		Description: "Each deny and require_approval rule with its METADATA, its checks and its Rego, and the loaded files. Read only: the rules are changed in their ConfigMap.",
		Errors:      []int{http.StatusConflict},
	}, func(context.Context, *struct{}) (*policySetOutput, error) {
		if a.Registry == nil {
			return nil, off()
		}
		var rs policy.RuleSet
		if d, ok := a.Policy.(policy.Describer); ok {
			rs = d.Rules()
		}
		return &policySetOutput{Body: policySetOf(rs)}, nil
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminTryConnectorPolicy", Method: http.MethodPost, Path: base + "/evaluate",
		Summary:     "What the loaded rules decide for a connector call (platform admins)",
		Description: "Checks the call as the gateway would, failing closed the same way. Nothing is sent to the connector and nothing is recorded.",
		Errors:      []int{http.StatusConflict, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, in *policyTryInput) (*policyDecisionOutput, error) {
		if a.Registry == nil {
			return nil, off()
		}
		if j := in.Body.Job; j != nil && (in.Body.Approved || in.Body.Mode == "write") {
			return nil, huma.Error422UnprocessableEntity("a job's call is a read nobody approves", &huma.ErrorDetail{Location: "body.job", Message: "a job's call is always a read, never approved"})
		}
		if len(in.Body.Arguments) > 0 {
			var obj map[string]any
			if json.Unmarshal(in.Body.Arguments, &obj) != nil || obj == nil {
				return nil, huma.Error422UnprocessableEntity("arguments must be a JSON object", &huma.ErrorDetail{Location: "body.arguments", Message: "must be a JSON object"})
			}
		}
		call := tryInput(authn.User(ctx).ID, in.Body)
		d := policy.Evaluate(ctx, a.Policy, call)
		if call.Job != nil && d.Effect == policy.RequireApproval {
			d.Effect, d.Reason = policy.Deny, reasons.Msg(reasons.MsgConnectorJobNeedsApproval)
		}
		out := PolicyDecision{Effect: string(d.Effect), Reason: d.Reason, Revision: d.Revision, Rules: []PolicyRuleRef{}}
		for i, title := range d.Rules {
			ref := PolicyRuleRef{Title: title}
			if i < len(d.RuleIDs) {
				ref.ID = d.RuleIDs[i]
			}
			out.Rules = append(out.Rules, ref)
		}
		if in.Body.Rule != "" {
			tr, ok := a.Policy.(policy.Tracer)
			if !ok {
				return &policyDecisionOutput{Body: out}, nil
			}
			t, err := tr.Trace(ctx, call, in.Body.Rule)
			switch {
			case errors.Is(err, policy.ErrNoRule):
				return nil, huma.Error422UnprocessableEntity("rule is not in the loaded rules", &huma.ErrorDetail{Location: "body.rule", Message: "not in the loaded rules"})
			case err == nil:
				out.Trace = &PolicyTrace{Rule: in.Body.Rule, Held: t.Held, Checks: []string{}}
				for _, s := range t.Checks {
					out.Trace.Checks = append(out.Trace.Checks, string(s))
				}
			}
		}
		return &policyDecisionOutput{Body: out}, nil
	})
}

// tryInput is the policy input of a tried call, as the broker would build
// it for the same call at the phase it would be at.
func tryInput(admin string, t PolicyTry) policy.Input {
	mode := t.Mode
	if mode == "" {
		mode = "write"
	}
	in := policy.Input{
		Checkpoint: policy.CheckpointToolCall,
		Phase:      policy.PhasePropose,
		Who:        policy.Who{Person: t.Person, Groups: t.Groups},
		Where:      policy.Where{Connector: t.Connector, Tool: t.Tool, Mode: mode},
		What:       policy.What{Arguments: t.Arguments},
	}
	if in.Who.Person == "" {
		in.Who.Person = admin
	}
	switch {
	case t.Job != nil:
		jobInput(&in, *t.Job)
	case t.Approved:
		in.Phase, in.Approval = policy.PhaseApply, &policy.Approval{Plan: "try", By: in.Who.Person}
	case mode == "read":
		in.Phase = policy.PhaseRead
	}
	return in
}

// jobInput makes in a call of job's run, as the broker checks one: a read,
// with the job, the run and the grant, made by a job.
func jobInput(in *policy.Input, job PolicyTryJob) {
	in.Phase, in.Where.Mode = policy.PhaseRead, "read"
	in.Agent = policy.Agent{Kind: policy.AgentJob, Token: "try"}
	trigger := cmp.Or(job.Trigger, "schedule")
	in.Job = &policy.Job{ID: "try", Name: job.Name}
	in.Run = &policy.Run{ID: "try", Trigger: trigger}
	in.Grant = &policy.Grant{Connectors: []policy.GrantedConnector{}}
	for _, g := range job.Grant {
		in.Grant.Connectors = append(in.Grant.Connectors, policy.GrantedConnector{Connector: g.Connector, Tools: slices.Clone(g.Tools)})
	}
	if job.Grant == nil {
		in.Grant.Connectors = []policy.GrantedConnector{{Connector: in.Where.Connector, Tools: []string{in.Where.Tool}}}
	}
}

func policySetOf(rs policy.RuleSet) PolicySet {
	out := PolicySet{Revision: rs.Revision, Files: []PolicyFile{}, Rules: []PolicyRule{}}
	for _, f := range rs.Files {
		out.Files = append(out.Files, PolicyFile{Name: f.Name, Source: f.Source})
	}
	for _, r := range rs.Rules {
		pr := PolicyRule{
			ID: r.ID, Package: r.Package, Effect: string(r.Effect), Title: r.Title, Description: r.Description,
			File: r.File, Line: r.Line, Connectors: nonNil(r.Connectors), Tools: nonNil(r.Tools), Conditions: []PolicyCondition{}, Source: r.Source,
		}
		for _, c := range r.Conditions {
			pr.Conditions = append(pr.Conditions, PolicyCondition{Text: c.Text, Rego: c.Rego, Kind: string(c.Kind), Negated: c.Negated, Values: c.Values})
		}
		out.Rules = append(out.Rules, pr)
	}
	if rs.Failed != nil {
		out.Failed = &PolicyLoadFailure{Revision: rs.Failed.Revision, Error: rs.Failed.Error}
	}
	return out
}
