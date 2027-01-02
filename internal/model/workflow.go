package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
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
	// Model is whether the workflow's runs use a model (a pi step, or its
	// own calls): an installed copy's runs then get its owner's model
	// through their helper, as an agent app does, charged to the owner.
	Model bool `json:"model,omitempty"`
}

// WorkflowTrigger is one kind of trigger a workflow supports.
type WorkflowTrigger struct {
	Kind     string `json:"kind"`
	Cron     string `json:"cron,omitempty"`
	TimeZone string `json:"timeZone,omitempty"`
	// Inputs are the declared inputs an event fills, from its fields of
	// the same name (the event trigger only).
	Inputs []string `json:"inputs,omitempty"`
}

// WorkflowInput is one value a person fills in: a job parameter with a
// description to show them.
type WorkflowInput struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// Default is the value a run gets unless the installer gives one;
	// nil when workflow.yaml gives none, which makes the installer fill
	// it in. An empty default ("") is a value: the input is optional.
	Default     *string `json:"default,omitempty"`
	Description string  `json:"description,omitempty"`
}

// WorkflowAccess is the connector calls a workflow asks for and the job
// rules that guard them, as a job-connectors plan proposes them.
type WorkflowAccess struct {
	Calls []string       `json:"calls,omitempty"`
	Rules []WorkflowRule `json:"rules,omitempty"`
	// AskPeople is whether an installed copy may ask people other than
	// its owner questions, in its owner's name. Without it a copy asks
	// only its owner.
	AskPeople bool `json:"askPeople,omitempty"`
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
	j, err := YAMLToJSON(b)
	if err == nil {
		err = exactKeys(j, reflect.TypeOf(s), "")
	}
	if err == nil {
		d := json.NewDecoder(bytes.NewReader(j))
		d.DisallowUnknownFields()
		err = d.Decode(&s)
	}
	if err != nil {
		return WorkflowSpec{}, fmt.Errorf("%s: %w", WorkflowSpecFile, err)
	}
	return s, s.Validate()
}

// exactKeys refuses a key of the JSON document j that is not spelt exactly
// as a field of t names it: encoding/json would match "TASK" to task.
// Values of type json.RawMessage (a rule's params) are not looked into.
func exactKeys(j []byte, t reflect.Type, at string) error {
	if t == reflect.TypeOf(json.RawMessage{}) {
		return nil
	}
	switch t.Kind() {
	case reflect.Slice:
		var items []json.RawMessage
		if json.Unmarshal(j, &items) != nil {
			return nil // the decode reports the wrong type
		}
		for i, item := range items {
			if err := exactKeys(item, t.Elem(), fmt.Sprintf("%s[%d]", at, i)); err != nil {
				return err
			}
		}
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if json.Unmarshal(j, &fields) != nil {
			return nil
		}
		for k, v := range fields {
			f, ok := fieldByTag(t, k)
			if !ok {
				return fmt.Errorf("unknown field %q", strings.TrimPrefix(at+"."+k, "."))
			}
			if err := exactKeys(v, f.Type, strings.TrimPrefix(at+"."+k, ".")); err != nil {
				return err
			}
		}
	}
	return nil
}

func fieldByTag(t reflect.Type, key string) (reflect.StructField, bool) {
	for i := range t.NumField() {
		f := t.Field(i)
		if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name == key {
			return f, true
		}
	}
	return reflect.StructField{}, false
}

// The trigger kinds a workflow may list: a schedule, the answer trigger (a
// run starts when a question the copy asked is answered, declined or passes
// its due date) and the event trigger (a run starts when an event is
// delivered to the copy). Every copy can also be run by hand.
const (
	WorkflowTriggerSchedule = "schedule"
	WorkflowTriggerAnswer   = "answer"
	WorkflowTriggerEvent    = "event"
)

// WorkflowTriggerKinds is every trigger kind a workflow may list. The
// published schema (internal/workflow/workflow.schema.json) lists the same,
// which a test checks.
func WorkflowTriggerKinds() []string {
	return []string{WorkflowTriggerSchedule, WorkflowTriggerAnswer, WorkflowTriggerEvent}
}

// HasTrigger reports whether the spec lists a trigger of kind.
func (s *WorkflowSpec) HasTrigger(kind string) bool {
	for _, t := range s.Triggers {
		if t.Kind == kind {
			return true
		}
	}
	return false
}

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
		v.oneOf(f+".kind", t.Kind, false, WorkflowTriggerKinds()...)
		if seen[t.Kind] {
			v.add(f+".kind", fmt.Sprintf("kind %q is listed more than once", t.Kind))
		}
		seen[t.Kind] = true
		switch {
		case t.Cron == "" && t.TimeZone == "":
		case t.Kind != WorkflowTriggerSchedule:
			v.add(f+".cron", "only a schedule takes a cron and timeZone")
		case t.Cron == "" || t.TimeZone == "":
			v.add(f+".timeZone", "a suggested cron and timeZone are given together")
		default:
			(&JobSchedule{Cron: t.Cron, TimeZone: t.TimeZone}).validate(&v, f, nil)
		}
		s.validateEventInputs(&v, f, t)
	}
	s.validateInputs(&v)
	s.Access.validate(&v)
	return v.err()
}

// VisibleText reports whether s holds only what a person can see
// (PrintableText leaves it as it is): no control, format (zero-width,
// bidirectional), private-use or unassigned characters. A workflow's text
// is shown to the people who install it, so it must not hide or reorder
// anything.
func VisibleText(s string) bool { return PrintableText(s) == s }

func (v *validator) visible(field, s string) {
	if !VisibleText(s) {
		v.add(field, "must be visible text: no control, format, bidirectional or private-use characters")
	}
}

// Parameters is the inputs as the parameters of the job an install makes.
// DefaultValue is the input's default, "" when it has none.
func (in WorkflowInput) DefaultValue() string {
	if in.Default == nil {
		return ""
	}
	return *in.Default
}

// answerInputs are the inputs the answer trigger sets.
var answerInputs = []string{AnswerInputKey, AnswerInputAnswer, AnswerInputStatus}

// TriggerInputs are the inputs a run is given by its trigger, not by the
// installer: with the answer trigger, those of AnswerInputKey,
// AnswerInputAnswer and AnswerInputStatus the workflow declares; with the
// event trigger, its EventInputs.
func (s *WorkflowSpec) TriggerInputs() []string {
	out := []string{}
	if s.HasTrigger(WorkflowTriggerAnswer) {
		for _, name := range answerInputs {
			if slices.ContainsFunc(s.Inputs, func(in WorkflowInput) bool { return in.Name == name }) {
				out = append(out, name)
			}
		}
	}
	for _, name := range s.EventInputs() {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// InstalledAs is the mark of a copy installed from version of workflow
// with this spec: the triggers it answers and what its installer agreed to.
func (s *WorkflowSpec) InstalledAs(workflow string, version int64) JobInstalled {
	return JobInstalled{
		Workflow: workflow, Version: version, OnAnswer: s.HasTrigger(WorkflowTriggerAnswer),
		OnEvent: s.HasTrigger(WorkflowTriggerEvent), EventInputs: s.EventInputs(), AskOthers: s.Access.AskPeople, Model: s.Model,
	}
}

// EventInputs are the inputs the event trigger fills; none without it.
func (s *WorkflowSpec) EventInputs() []string {
	for _, t := range s.Triggers {
		if t.Kind == WorkflowTriggerEvent {
			return slices.Clone(t.Inputs)
		}
	}
	return nil
}

// validateEventInputs checks trigger t's inputs, at field f: the event
// trigger's only, each a declared input, once, and none the answer trigger
// sets, so an event cannot pass for a person's answer.
func (s *WorkflowSpec) validateEventInputs(v *validator, f string, t WorkflowTrigger) {
	if len(t.Inputs) > 0 && t.Kind != WorkflowTriggerEvent {
		v.add(f+".inputs", "only an event trigger fills inputs")
		return
	}
	answered := s.HasTrigger(WorkflowTriggerAnswer)
	for i, name := range t.Inputs {
		g := indexed(f+".inputs", i)
		if !slices.ContainsFunc(s.Inputs, func(in WorkflowInput) bool { return in.Name == name }) {
			v.add(g, fmt.Sprintf("%q names no input of the workflow", name))
		}
		if answered && slices.Contains(answerInputs, name) {
			v.add(g, fmt.Sprintf("input %q is set by the answer trigger", name))
		}
		if slices.Index(t.Inputs, name) != i {
			v.add(g, fmt.Sprintf("input %q is listed more than once", name))
		}
	}
}

// InstallerFills reports whether the installer must give input name a
// value: it has no default, and its trigger does not set it.
func (s *WorkflowSpec) InstallerFills(name string) bool {
	i := slices.IndexFunc(s.Inputs, func(in WorkflowInput) bool { return in.Name == name })
	return i >= 0 && s.Inputs[i].Default == nil && !slices.Contains(s.TriggerInputs(), name)
}

func (s *WorkflowSpec) Parameters() []JobParameter {
	params := make([]JobParameter, len(s.Inputs))
	for i, in := range s.Inputs {
		params[i] = JobParameter{Name: in.Name, Type: in.Type, Default: in.DefaultValue()}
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
		v.visible(indexed("inputs", i)+".description", in.Description)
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
