package model

import (
	"encoding/json"
	"fmt"
	"regexp"

	"sigs.k8s.io/yaml"
)

// WorkflowSpecFile is the spec's name at the root of a workflow bundle.
const WorkflowSpecFile = "workflow.yaml"

// WorkflowSpec is a workflow bundle's workflow.yaml: what runs, how it may
// be started, what a person fills in and which connector calls it needs.
// It holds nothing that belongs to whoever runs it: their trigger, their
// input values, secrets and connector approval are the installer's.
type WorkflowSpec struct {
	// Task is the pixi task a run starts, a task of the bundle's pixi.toml.
	Task string `json:"task"`
	// Triggers are the kinds of trigger the workflow supports. A
	// schedule's cron and time zone are the author's suggestion only.
	Triggers []WorkflowTrigger `json:"triggers"`
	// Inputs are the values a person fills in, given to a run as a job's
	// parameters.
	Inputs []WorkflowInput `json:"inputs,omitempty"`
	// Access is the connector calls the workflow needs, in the shape of a
	// job-connectors plan body. A request only: the installer's approval
	// grants them.
	Access WorkflowAccess `json:"access,omitempty"`
}

// WorkflowTrigger is one kind of trigger a workflow supports.
type WorkflowTrigger struct {
	Kind     string `json:"kind"`
	Cron     string `json:"cron,omitempty"`
	TimeZone string `json:"timeZone,omitempty"`
}

// WorkflowInput is one value a person fills in: a job parameter with a
// description to show them.
type WorkflowInput struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Default     string `json:"default,omitempty"`
	Description string `json:"description,omitempty"`
}

// WorkflowAccess is the connector calls a workflow asks for and the job
// rules that guard them, as a job-connectors plan proposes them.
type WorkflowAccess struct {
	Calls []string       `json:"calls,omitempty"`
	Rules []WorkflowRule `json:"rules,omitempty"`
}

// WorkflowRule is one job rule use: a built-in template and its parameters.
type WorkflowRule struct {
	Template string          `json:"template"`
	Params   json.RawMessage `json:"params"`
}

// ParseWorkflowSpec reads a workflow.yaml. A field the format does not have
// is an error, so a misspelt key is never silently dropped.
func ParseWorkflowSpec(b []byte) (WorkflowSpec, error) {
	var s WorkflowSpec
	if err := yaml.UnmarshalStrict(b, &s); err != nil {
		return WorkflowSpec{}, fmt.Errorf("%s: %w", WorkflowSpecFile, err)
	}
	return s, s.Validate()
}

// WorkflowTriggerSchedule is the one trigger kind supported so far; event
// kinds come later and are refused until then.
const WorkflowTriggerSchedule = "schedule"

// pixiTaskName is the task names a spec may start: no spaces or shell
// characters, as the name is passed to `pixi run` as one word.
var pixiTaskName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,63}$`)

// Validate checks the rules every spec satisfies: a pixi task name; at
// least one trigger, each a supported kind once, a schedule's suggested cron
// and time zone given together and valid.
func (s *WorkflowSpec) Validate() error {
	var v validator
	switch {
	case s.Task == "":
		v.add("task", "task is required: the pixi task a run starts")
	case !pixiTaskName.MatchString(s.Task):
		v.add("task", "task must be a pixi task name: letters, digits, _ . : - and at most 64 characters")
	}
	if len(s.Triggers) == 0 {
		v.add("triggers", "at least one trigger is required")
	}
	seen := map[string]bool{}
	for i, t := range s.Triggers {
		f := indexed("triggers", i)
		v.oneOf(f+".kind", t.Kind, false, WorkflowTriggerSchedule)
		if seen[t.Kind] {
			v.add(f+".kind", fmt.Sprintf("kind %q is listed more than once", t.Kind))
		}
		seen[t.Kind] = true
		switch {
		case t.Cron == "" && t.TimeZone == "":
		case t.Cron == "" || t.TimeZone == "":
			v.add(f+".timeZone", "a suggested cron and timeZone are given together")
		default:
			(&JobSchedule{Cron: t.Cron, TimeZone: t.TimeZone}).validate(&v, f)
		}
	}
	s.validateInputs(&v)
	s.Access.validate(&v)
	return v.err()
}

// Parameters is the inputs as the parameters of the job an install makes.
func (s *WorkflowSpec) Parameters() []JobParameter {
	params := make([]JobParameter, len(s.Inputs))
	for i, in := range s.Inputs {
		params[i] = JobParameter{Name: in.Name, Type: in.Type, Default: in.Default}
	}
	return params
}

func (s *WorkflowSpec) validateInputs(v *validator) {
	seen := map[string]bool{}
	for i, in := range s.Inputs {
		if seen[in.Name] {
			v.add(indexed("inputs", i)+".name", fmt.Sprintf("input %q is listed more than once", in.Name))
		}
		seen[in.Name] = true
		v.maxLen(indexed("inputs", i)+".description", in.Description, 500)
	}
	validateParameters(v, "inputs", s.Parameters())
}

// connectorCall is a connector tool's name on Tapas's MCP endpoint,
// <slug>__<tool>, with the slug rule of connectors.ValidSlug and at most
// connectors.MaxToolName characters. The literal, as internal/connectors
// imports this package.
var connectorCall = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}__[A-Za-z0-9_.-]+$`)

// validate checks the access list as a job-connectors plan would take it:
// each call once and named <slug>__<tool>, at most MaxJobCalls of them and
// MaxJobRuleUses rules, each rule a template whose params.tool names a
// listed call. Whether the calls exist and which need a rule (write mode)
// is the installer's plan to check, against their organization's
// connectors.
func (a *WorkflowAccess) validate(v *validator) {
	v.maxItems("access.calls", len(a.Calls), MaxJobCalls)
	v.maxItems("access.rules", len(a.Rules), MaxJobRuleUses)
	listed := map[string]bool{}
	for i, c := range a.Calls {
		f := indexed("access.calls", i)
		if !connectorCall.MatchString(c) || len(c) > 128 {
			v.add(f, fmt.Sprintf("call %q must be named <connector>__<tool>", c))
		}
		if listed[c] {
			v.add(f, fmt.Sprintf("call %q is listed more than once", c))
		}
		listed[c] = true
	}
	for i, r := range a.Rules {
		f := indexed("access.rules", i)
		if r.Template == "" {
			v.add(f+".template", "template is required")
		}
		var p struct {
			Tool *string `json:"tool"`
		}
		if err := json.Unmarshal(r.Params, &p); err != nil || p.Tool == nil {
			v.add(f+".params", "params must be an object with a string tool")
			continue
		}
		if !listed[*p.Tool] {
			v.add(f+".params", fmt.Sprintf("tool %q names no call of the access list", *p.Tool))
		}
	}
}
