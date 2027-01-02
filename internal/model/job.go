package model

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nebari-dev/javo/internal/jobs/schedule"
	"github.com/nebari-dev/javo/internal/reasons"
)

// Job phases.
const (
	JobPhaseReady   = "Ready"
	JobPhasePaused  = "Paused"
	JobPhaseInvalid = "Invalid"
	JobPhaseBlocked = "Blocked"
)

// Job condition types (ConditionScheduled is shared with App).
const (
	ConditionValid = "Valid"
	// ConditionNotified is False when a failure notice for a run could not be sent.
	ConditionNotified = "Notified"
)

// BackupTemplate is the built-in template of the backup and restore jobs:
// their runs follow a full backup or restore that the
// platform does.
const BackupTemplate = "backup"

// Run outcomes.
const (
	RunOutcomeRunning   = "Running"
	RunOutcomeSucceeded = "Succeeded"
	RunOutcomeFailed    = "Failed"
	RunOutcomeTimedOut  = "TimedOut"
	RunOutcomeSkipped   = "Skipped"
	RunOutcomeMissed    = "Missed"
	RunOutcomeCancelled = "Cancelled"
	RunOutcomeLost      = "Lost"
)

// JobSource names the notebook or script in the owner's home.
// +kubebuilder:object:generate=true
type JobSource struct {
	// Path is relative to the owner's home. Empty only for engine command,
	// which may run without a file.
	Path string `json:"path,omitempty"`
}

// JobParameter is one named input, passed to the engine as a typed value.
// +kubebuilder:object:generate=true
type JobParameter struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// Default is the value as text; it must parse as Type.
	Default string `json:"default,omitempty"`
}

// EnvVar is an environment variable with a plain value: an
// app's container or a job's run gets it as is. A value from a secret is a
// SecretBinding instead.
// +kubebuilder:object:generate=true
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
}

// JobRunPolicy bounds one run.
// +kubebuilder:object:generate=true
type JobRunPolicy struct {
	Timeout *metav1.Duration `json:"timeout,omitempty"`
	// Retries applies to infrastructure failures only; a notebook error
	// fails the run at once.
	Retries     int32            `json:"retries,omitempty"`
	CellTimeout *metav1.Duration `json:"cellTimeout,omitempty"`
}

// JobSchedule is a cron schedule in an explicit IANA time zone.
// +kubebuilder:object:generate=true
type JobSchedule struct {
	Cron             string           `json:"cron"`
	TimeZone         string           `json:"timeZone"`
	Concurrency      string           `json:"concurrency,omitempty"`
	StartingDeadline *metav1.Duration `json:"startingDeadline,omitempty"`
	Paused           bool             `json:"paused,omitempty"`
}

// JobHistory says how many finished runs to keep.
// +kubebuilder:object:generate=true
type JobHistory struct {
	KeepRuns int32 `json:"keepRuns,omitempty"`
	// Pointers so that an explicit 0 is kept instead of replaced by the default.
	KeepSucceeded *int32 `json:"keepSucceeded,omitempty"`
	KeepFailed    *int32 `json:"keepFailed,omitempty"`
}

// JobNotify says when to tell the owner about a run.
// +kubebuilder:object:generate=true
type JobNotify struct {
	// A pointer so that an explicit false is kept instead of replaced by the default.
	OnFailure *bool `json:"onFailure,omitempty"`
	OnSuccess bool  `json:"onSuccess,omitempty"`
}

// JobSpec is what a person writes for a job: the notebook or script to run,
// where, and when. The owner is on Job, not here.
type JobSpec struct {
	DisplayName string `json:"displayName,omitempty"`

	// Template is the name of the template whose image runs the job.
	Template string `json:"template"`

	// Engine is papermill, marimo, quarto, command or bash.
	Engine string `json:"engine"`

	Source JobSource `json:"source"`

	// Command is the argv for engine command, or the one script for engine
	// bash.
	Command []string `json:"command,omitempty"`

	// Kernel names the Jupyter kernel, for engine papermill.
	Kernel string `json:"kernel,omitempty"`

	Parameters []JobParameter `json:"parameters,omitempty"`

	Env []EnvVar `json:"env,omitempty"`

	// Environment is the pixi environment each run gets; nil runs the
	// template image's own tools. It is set when the job is created.
	Environment *Environment `json:"environment,omitempty"`

	Run JobRunPolicy `json:"run,omitempty"`

	// Schedule is nil for a job that only runs on demand.
	Schedule *JobSchedule `json:"schedule,omitempty"`

	// Paused is Schedule.Paused for an installed copy with no schedule,
	// which events start; a job with a schedule is paused by that
	// (IsPaused, SetPaused).
	Paused bool `json:"paused,omitempty"`

	History JobHistory `json:"history,omitempty"`
	Notify  JobNotify  `json:"notify,omitempty"`
}

// IsPaused reports whether the job starts no run by itself: none of its
// schedule's and none for an event.
func (s *JobSpec) IsPaused() bool {
	return s.Paused || s.Schedule != nil && s.Schedule.Paused
}

// SetPaused pauses or resumes the job, in the one place that holds it: its
// schedule when it has one.
func (s *JobSpec) SetPaused(paused bool) {
	s.Paused = paused && s.Schedule == nil
	if s.Schedule != nil {
		s.Schedule.Paused = paused
	}
}

// JobStatus is the observed state of a job. The controller writes it; the
// gateway never does.
type JobStatus struct {
	Phase            string             `json:"phase,omitempty"`
	Conditions       []metav1.Condition `json:"conditions,omitempty"`
	NextRunTimes     []time.Time        `json:"nextRunTimes,omitempty"`
	LastScheduleTime time.Time          `json:"lastScheduleTime,omitzero"`
	// FiredThrough is the time up to which the controller has decided
	// every slot of the schedule: it starts no run for an earlier one. Zero
	// while the job has no schedule the controller has taken up.
	FiredThrough time.Time `json:"firedThrough,omitzero"`
	// ObservedVersion is the Version of the spec the controller last acted on.
	// It has its own column, so it is not part of the stored JSON.
	ObservedVersion int64 `json:"-"`
}

// Job is one row of the jobs table. The zero time means "not set".
type Job struct {
	ID        string
	Namespace string
	Name      string
	Owner     string
	Spec      JobSpec
	// Size names one of the admin-defined sizes each run gets; empty means
	// the default. Resources is a custom CPU and memory instead, for people
	// the admin allows; nil runs at Size. A change applies from the next run.
	Size      string
	Resources *AppResources
	// MadeBy is App.MadeBy for a job: the coding agent whose token made it
	// or last changed what its runs execute. It is not part of the spec a
	// person writes; only the store sets it.
	MadeBy  string
	Version int64
	// CreatedAt orders lists newest first.
	CreatedAt time.Time
	// DeletedAt is set when the owner deletes the job; the controller removes
	// its objects and the row is then purged.
	DeletedAt time.Time
	Status    JobStatus
	// Connectors is the job's approved connector calls and job rules; nil for
	// a job that makes none. Only the store sets it, from an approved plan.
	Connectors *JobConnectors
	// Installed is the shared workflow version the job is an installed copy
	// of; nil for a job its owner made. Only the store sets it.
	Installed *JobInstalled
}

// JobInstalled names the workflow version an installed job runs.
type JobInstalled struct {
	Workflow string `json:"workflow"`
	Version  int64  `json:"version"`
	// OnAnswer is whether the version's workflow.yaml has the answer
	// trigger: an answer to a question the copy asked (or its decline, or
	// its due date passing) starts a run of it.
	OnAnswer bool `json:"onAnswer,omitempty"`
	// OnEvent is whether the version's workflow.yaml has the event
	// trigger: an event delivered to the copy starts a run of it, with
	// EventInputs, the inputs the trigger names, filled from the event.
	OnEvent     bool     `json:"onEvent,omitempty"`
	EventInputs []string `json:"eventInputs,omitempty"`
	// AskOthers is whether the version's workflow.yaml declares
	// access.askPeople, shown to the installer before they install or
	// move: without it the copy asks only its owner.
	AskOthers bool `json:"askOthers,omitempty"`
	// Model is whether the version's workflow.yaml declares model: true,
	// shown to the installer before they install or move: its runs then
	// get the owner's model through their helper, charged to the owner.
	Model bool `json:"model,omitempty"`
}

type JobConnectors struct {
	Calls      []JobConnectorCall `json:"calls"`
	Rules      []JobRuleUse       `json:"rules,omitempty"`     // built-in templates with parameters
	Described  []JobRule          `json:"described,omitempty"` // each use's title and description, as Tapas worded them at approval
	Examples   []JobRuleExample   `json:"examples,omitempty"`
	Plan       string             `json:"plan"`       // stored id of the approved plan
	ApprovedBy string             `json:"approvedBy"` // identity name
	ApprovedAt time.Time          `json:"approvedAt"`
	// ProposedBy is the short name of the coding agent app that proposed
	// the plan: the MadeBy mark, the same value as actor.Agent and the
	// rules' agent.name. ProposedByName is that app's Name, the rules'
	// agent.app. Both are "" when a person proposed it.
	ProposedBy     string `json:"proposedBy,omitempty"`
	ProposedByName string `json:"proposedByName,omitempty"`
	OwnerEmail     string `json:"ownerEmail,omitempty"` // the owner's verified email at approval
	RunsDigest     string `json:"runsDigest"`           // Job.RunsDigest() when approved
	// Until is when the approval ends, nil for none: from then on every
	// call of the job is refused until its owner approves a new plan. It is
	// stored as a rule use (MarshalJSON).
	Until *time.Time `json:"-"`
}

// templateApprovalEnds names the rule use a stored grant's end date is. No
// job rule template has this name.
const templateApprovalEnds = "approval-ends"

// approvalEnds is the parameters of that use.
type approvalEnds struct {
	Until *time.Time `json:"until"`
}

// MarshalJSON writes c with its end date, if any, as one more rule use,
// last, with its description. A version that does not know end dates then
// refuses every call, as it does for any rule it does not know, and keeps
// the date when it saves the job; a field of its own it would ignore and
// drop.
func (c JobConnectors) MarshalJSON() ([]byte, error) {
	if c.Until != nil {
		until := c.Until.UTC()
		params, err := json.Marshal(approvalEnds{&until})
		if err != nil {
			return nil, err
		}
		c.Rules = append(slices.Clone(c.Rules), JobRuleUse{Template: templateApprovalEnds, Params: params})
		c.Described = append(slices.Clone(c.Described), JobRule{
			Template: templateApprovalEnds, Title: "The approval ends on " + reasons.FormatWhen(until),
			Description: "From then on every call is refused until the job's owner approves a new plan.",
		})
	}
	type plain JobConnectors
	return json.Marshal(plain(c))
}

// UnmarshalJSON reads what MarshalJSON wrote. An end date it cannot read
// stays among the rules, where it refuses every call.
func (c *JobConnectors) UnmarshalJSON(raw []byte) error {
	type plain JobConnectors
	var p plain
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	*c = JobConnectors(p)
	last := len(c.Rules) - 1
	if last < 0 || c.Rules[last].Template != templateApprovalEnds || len(c.Described) != len(c.Rules) {
		return nil
	}
	var ends approvalEnds
	dec := json.NewDecoder(bytes.NewReader(c.Rules[last].Params))
	dec.DisallowUnknownFields()
	if dec.Decode(&ends) != nil || ends.Until == nil {
		return nil
	}
	c.Until, c.Rules, c.Described = ends.Until, c.Rules[:last], c.Described[:last]
	if last == 0 {
		c.Rules, c.Described = nil, nil // as a grant with no rules reads
	}
	return nil
}

type JobConnectorCall struct {
	Tool         string `json:"tool"`         // <slug>__<tool>
	ConnectorID  string `json:"connectorId"`  // pinned at approval, with the shared connection it goes through (connectors.PinOf)
	ConnectorURL string `json:"connectorUrl"` // pinned at approval
	Mode         string `json:"mode"`         // the admin's mode at approval; a later change voids the grant
	// Account names the shared account the call was approved with, to show;
	// "" for the owner's own. Which one it is, is in ConnectorID.
	Account string `json:"account,omitempty"`
}

type JobRuleUse struct {
	Template string          `json:"template"`
	Params   json.RawMessage `json:"params"`
}

// Tool is the full call name, <slug>__<tool>, the rule guards: the "tool"
// parameter every built-in template has. It is "" when Params has none or is
// not a JSON object.
func (u JobRuleUse) Tool() string {
	var p struct {
		Tool string `json:"tool"`
	}
	if json.Unmarshal(u.Params, &p) != nil {
		return ""
	}
	return p.Tool
}

// JobRule is one template use as people are shown it, in Tapas's words.
type JobRule struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Template    string `json:"template"`
}

type JobRuleExample struct {
	Title     string          `json:"title"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Expect    string          `json:"expect"`          // "allowed" or "denied"
	Calls     int             `json:"calls,omitempty"` // the input.run.calls it is evaluated with (Q77)
}

// RunRefusal is one connector call Tapas refused for a run.
type RunRefusal struct {
	JobID, RunID, Attempt string
	At                    time.Time
	Reason                string // a reasons.Code
	Tool                  string
	Message               string
}

// MaxRunCallEntries is how many connector calls a run's call log keeps:
// later ones are in the audit log only.
const MaxRunCallEntries = 200

// RunCallEntry is one connector call a run made, allowed or refused, as the
// run's activity shows it to its owner.
type RunCallEntry struct {
	JobID, RunID, Attempt string
	At                    time.Time
	Tool                  string // <slug>__<tool>, as the run called it
	// Outcome is how the call ended, as its connector.call audit row says
	// (ok, tool_error, denied_policy, ...); Allowed is false for a call
	// Tapas refused.
	Outcome string
	Allowed bool
	// Message is the text a refused call was answered with; empty for
	// any other call.
	Message string
	// Asked is a short summary of the call's arguments: only arguments
	// that name what the call is about (a repository, a recipient, a
	// subject), never a body, a file or a credential.
	Asked []Asked
}

// Asked is one argument of a call as its summary shows it.
type Asked struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Run is the record of one run, kept after its Kubernetes Job is gone.
type Run struct {
	ID    string
	JobID string
	// Handle is the name the executor knows the run by, and of its run
	// folder; empty until the controller has started it.
	Handle string
	// Slot is the time of the schedule the run was started for: a job has
	// one run per slot. Zero for a run a person started, and for runs
	// recorded before the controller started them itself.
	Slot time.Time
	// Trigger is schedule or manual.
	Trigger string
	// RequestedAt is when a person asked for a manual run. A run with no
	// Outcome has been requested and not yet started.
	RequestedAt   time.Time
	ScheduledTime time.Time
	StartTime     time.Time
	FinishTime    time.Time
	Outcome       string
	Reason        string
	Message       string
	// OutputPath is the run folder, relative to the home folder.
	OutputPath string
	// Outputs are the files the engine made, relative to OutputPath.
	Outputs    []string
	Parameters map[string]string
	// NotifiedAt is when the owner was told about this run; zero if not yet.
	NotifiedAt time.Time
	// CancelRequested is set by the gateway; the controller acts on it.
	CancelRequested bool
	// Result is the one line the run set for people to see as its line
	// (a workflow run's set_result); "" until it sets one.
	Result string
	// Event is the event that started the run (trigger event); nil for
	// any other run.
	Event *RunEvent
}

// RunEvent names the event that started a run: its source, the sender's id
// for it (untrusted text), when the sender says it happened and the
// workflow version the copy was at when it took it.
type RunEvent struct {
	Source  string
	ID      string
	At      time.Time
	Version int64
}

// StartsFrom reports whether the job's present version is the one that took
// ev, and so may run with what ev filled.
func (j *Job) StartsFrom(ev *RunEvent) bool {
	return ev != nil && j.Installed != nil && j.Installed.OnEvent && j.Installed.Version == ev.Version
}

var (
	paramName   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	integerText = regexp.MustCompile(`^-?[0-9]+$`)
	numberText  = regexp.MustCompile(`^-?[0-9]+([.][0-9]+)?$`)
)

// ApplyDefaults fills what an unset field means. A pointer field that is set,
// even to 0 or false, is kept.
func (j *Job) ApplyDefaults() {
	s := &j.Spec
	if s.Schedule != nil && s.Schedule.Concurrency == "" {
		s.Schedule.Concurrency = "Forbid"
	}
	if s.History.KeepRuns == 0 {
		s.History.KeepRuns = 20
	}
	if s.History.KeepSucceeded == nil {
		s.History.KeepSucceeded = ptr(int32(3))
	}
	if s.History.KeepFailed == nil {
		s.History.KeepFailed = ptr(int32(3))
	}
	if s.Notify.OnFailure == nil {
		s.Notify.OnFailure = ptr(true)
	}
}

func ptr[T any](v T) *T { return &v }

// Validate checks the rules every saved job satisfies.
func (j *Job) Validate() error { return j.validate(nil) }

func (j *Job) validate(had *JobSchedule) error {
	var v validator
	v.name(j.Name)
	v.owner("spec.owner", j.Owner)
	v.size(j.Size, j.Resources)
	return v.merge(j.Spec.validate(had))
}

// ValidateUpdate is Validate plus the rules for changing old into j: the
// owner never changes, and a schedule that new jobs are refused is kept as
// long as it stays as it is.
func (j *Job) ValidateUpdate(old *Job) error {
	var v validator
	v.immutable("spec.owner", "owner is immutable", j.Owner, old.Owner)
	return v.merge(j.validate(old.Spec.Schedule))
}

// RunsCommand says whether the job runs typed text (engine command or bash)
// instead of a file.
func (s *JobSpec) RunsCommand() bool { return s.Engine == "command" || s.Engine == "bash" }

// Validate checks the job's spec. The schedule is read with the parser
// Kubernetes uses for CronJobs.
func (s *JobSpec) Validate() error { return s.validate(nil) }

func (s *JobSpec) validate(had *JobSchedule) error {
	var v validator
	if s.Template == "" {
		v.add("spec.template", "template is required")
	}
	v.oneOf("spec.engine", s.Engine, false, jobEngines...)
	switch {
	case s.Engine == "bash":
		if len(s.Command) != 1 {
			v.add("spec.command", "engine bash takes one script")
		}
	case s.Engine == EngineWorkflow:
		if len(s.Command) != 1 || !pixiTaskName.MatchString(s.Command[0]) {
			v.add("spec.command", "engine workflow takes one pixi task name")
		}
	case (s.Engine == "command") != (len(s.Command) > 0):
		v.add("spec.command", "command is required for engine command and not allowed otherwise")
	}
	v.maxItems("spec.command", len(s.Command), 64)
	if s.Kernel != "" && s.Engine != "papermill" {
		v.add("spec.kernel", "kernel is only for engine papermill")
	}
	if !s.RunsCommand() && s.Source.Path == "" {
		v.add("spec.source.path", "source.path is required for every engine but command")
	}
	v.maxLen("spec.source.path", s.Source.Path, 4096)
	validateParameters(&v, "spec.parameters", s.Parameters)
	for i, e := range s.Env {
		if e.Name == "" {
			v.add(indexed("spec.env", i)+".name", "name is required")
		}
	}
	if s.Run.Retries < 0 || s.Run.Retries > 5 {
		v.add("spec.run.retries", "retries must be between 0 and 5")
	}
	if sc := s.Schedule; sc != nil {
		sc.validate(&v, "spec.schedule", had)
	}
	// Callers run ApplyDefaults before Validate, as CRD defaulting did, so an
	// unset keepRuns is 20 here and 0 means a write skipped the defaults.
	h := s.History
	if h.KeepRuns < 1 || h.KeepRuns > 200 {
		v.add("spec.history.keepRuns", "keepRuns must be between 1 and 200")
	}
	for field, n := range map[string]*int32{"keepSucceeded": h.KeepSucceeded, "keepFailed": h.KeepFailed} {
		if n != nil && (*n < 0 || *n > 20) {
			v.add("spec.history."+field, field+" must be between 0 and 20")
		}
	}
	s.Environment.validate(&v, "spec.environment")
	return v.err()
}

// validate checks sc; had is the schedule it replaces, nil for none.
func (sc *JobSchedule) validate(v *validator, field string, had *JobSchedule) {
	v.oneOf(field+".concurrency", sc.Concurrency, true, "Allow", "Forbid", "Replace")
	if sc.Cron == "" {
		v.add(field+".cron", "cron is required")
	}
	if sc.TimeZone == "" {
		v.add(field+".timeZone", "timeZone is required")
	}
	if sc.Cron == "" || sc.TimeZone == "" {
		return
	}
	kept := had != nil && had.Cron == sc.Cron && had.TimeZone == sc.TimeZone
	switch err := schedule.Validate(sc.Cron, sc.TimeZone); {
	case kept && errors.Is(err, schedule.ErrCronRefused):
	case errors.Is(err, schedule.ErrCronInvalid):
		v.add(field+".cron", err.Error())
	case errors.Is(err, schedule.ErrTimeZoneInvalid):
		v.add(field+".timeZone", err.Error())
	}
}

func validateParameters(v *validator, field string, params []JobParameter) {
	v.maxItems(field, len(params), 32)
	for i, p := range params {
		f := indexed(field, i)
		if !paramName.MatchString(p.Name) {
			v.add(f+".name", "name must start with a letter or underscore and have at most 64 letters, digits and underscores")
		}
		v.oneOf(f+".type", p.Type, false, "string", "integer", "number", "boolean")
		v.maxLen(f+".default", p.Default, 1024)
		switch {
		case p.Default == "":
		case p.Type == "integer" && !integerText.MatchString(p.Default):
			v.add(f+".default", "default must be an integer")
		case p.Type == "number" && !numberText.MatchString(p.Default):
			v.add(f+".default", "default must be a number")
		case p.Type == "boolean" && p.Default != "true" && p.Default != "false":
			v.add(f+".default", "default must be true or false")
		}
	}
}

// Limits of one job's grant.
const (
	MaxJobCalls    = 16
	MaxJobRuleUses = 16
)

// Validate checks the rules every stored grant satisfies: at least one call
// and at most MaxJobCalls, each tool once and each with mode "read" or
// "write"; at most MaxJobRuleUses rule uses, each naming a call of the
// grant, the one it guards, in params.tool (the full <slug>__<tool>
// name); every write call named by a use; one description per use; and the
// plan, approver, approval time and digest set together. Whether a template
// may guard a tool is the policy package's to say, not this one's.
func (c *JobConnectors) Validate() error {
	var v validator
	if len(c.Calls) == 0 {
		v.add("connectors.calls", "at least one call is required")
	}
	v.maxItems("connectors.calls", len(c.Calls), MaxJobCalls)
	v.maxItems("connectors.rules", len(c.Rules), MaxJobRuleUses)
	listed := map[string]bool{}
	for _, call := range c.Calls {
		listed[call.Tool] = true
	}
	guarded := map[string]bool{}
	for i, r := range c.Rules {
		f := indexed("connectors.rules", i) + ".params"
		var p struct {
			Tool *string `json:"tool"`
		}
		if err := json.Unmarshal(r.Params, &p); err != nil || p.Tool == nil {
			v.add(f, "params must be an object with a string tool")
			continue
		}
		if !listed[*p.Tool] {
			v.add(f, fmt.Sprintf("tool %q names no call of the grant", *p.Tool))
		}
		guarded[*p.Tool] = true
	}
	seen := map[string]bool{}
	for i, call := range c.Calls {
		// The literals, not connectors.ToolRead and ToolWrite: see below.
		v.oneOf(indexed("connectors.calls", i)+".mode", call.Mode, false, "read", "write")
		f := indexed("connectors.calls", i) + ".tool"
		if seen[call.Tool] {
			v.add(f, fmt.Sprintf("tool %q is listed more than once", call.Tool))
		}
		seen[call.Tool] = true
		// The literal, not connectors.ToolWrite: internal/connectors imports
		// this package, so this package cannot import it.
		if call.Mode == "write" && !guarded[call.Tool] {
			v.add(f, fmt.Sprintf("write tool %q needs a rule use naming it", call.Tool))
		}
	}
	if len(c.Described) != len(c.Rules) {
		v.add("connectors.described", "described must have one entry per rule use")
	}
	if c.Until != nil && !c.Until.After(c.ApprovedAt) {
		v.add("connectors.until", "until must be after approvedAt")
	}
	set := []bool{c.Plan != "", c.ApprovedBy != "", !c.ApprovedAt.IsZero(), c.RunsDigest != ""}
	if slices.Contains(set, true) && slices.Contains(set, false) {
		v.add("connectors.plan", "plan, approvedBy, approvedAt and runsDigest are set together")
	}
	return v.err()
}

// runsDigest is what a job's grant covers: its engine, command, source
// path, template, kernel, parameters, environment, env, and its schedule's
// cron expression and time zone. Pausing, the overlap rule and the starting
// deadline are not in it; with no schedule, Cron and TimeZone are "".
type runsDigest struct {
	Engine      string         `json:"engine"`
	Command     []string       `json:"command"`
	SourcePath  string         `json:"sourcePath"`
	Template    string         `json:"template"`
	Kernel      string         `json:"kernel"`
	Parameters  []JobParameter `json:"parameters"`
	Environment *Environment   `json:"environment"`
	Env         []EnvVar       `json:"env"`
	Cron        string         `json:"cron"`
	TimeZone    string         `json:"timeZone"`
}

// HasRunToken reports whether the job's runs get the run token, held by
// the agent helper beside each run: a job with a call list makes its
// connector calls with it, and a workflow job (engine workflow) also asks
// people and keeps state between runs with it, call list or not. A workflow
// job a coding agent made or last changed (MadeBy) has none until its owner
// reviews it: no agent makes a job that asks people without the person.
func (j *Job) HasRunToken() bool {
	return j.Connectors != nil || j.Spec.Engine == EngineWorkflow && j.MadeBy == ""
}

// RunsDigest is the hex SHA-256 of what the job's runs execute, as a grant
// covers it (runsDigest). Env is hashed sorted by name, since saving the
// job form may store the same variables in another order. An empty slice
// is hashed as a nil one: the stored JSON leaves both out, so they read
// back the same.
func (j *Job) RunsDigest() string {
	s := &j.Spec
	d := runsDigest{
		Engine:      s.Engine,
		Command:     noneIfEmpty(s.Command),
		SourcePath:  s.Source.Path,
		Template:    s.Template,
		Kernel:      s.Kernel,
		Parameters:  noneIfEmpty(s.Parameters),
		Environment: s.Environment,
		Env:         noneIfEmpty(slices.Clone(s.Env)),
	}
	slices.SortStableFunc(d.Env, func(a, b EnvVar) int { return cmp.Compare(a.Name, b.Name) })
	if sc := s.Schedule; sc != nil {
		d.Cron, d.TimeZone = sc.Cron, sc.TimeZone
	}
	b, err := json.Marshal(d)
	if err != nil {
		// Strings, slices of plain structs and a pointer to one always marshal.
		panic(fmt.Errorf("marshal runs digest: %w", err))
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// noneIfEmpty is s, or nil when s has nothing in it.
func noneIfEmpty[T any](s []T) []T {
	if len(s) == 0 {
		return nil
	}
	return s
}
