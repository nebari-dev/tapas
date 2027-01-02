// Package policy is the hook an organisation's own rules plug into before a
// connector tool runs. The broker asks it at each phase of a call and acts
// only on a well-formed answer: anything else denies.
package policy

import (
	"context"
	"encoding/json"
	"log/slog"
)

// Phase is the point of a call the check is for.
type Phase string

const (
	PhaseRead    Phase = "read"    // a read tool, about to be forwarded
	PhasePropose Phase = "propose" // a write tool, about to become a plan
	PhaseApply   Phase = "apply"   // an approved plan, about to be forwarded
)

// Effect is what a checker decided.
type Effect string

const (
	Allow           Effect = "allow"
	Deny            Effect = "deny"
	RequireApproval Effect = "require_approval"
)

// CheckpointToolCall is the checkpoint of a connector tool call.
const CheckpointToolCall = "tool_call"

// Input is the document the rules see for one check, the same shape at
// every checkpoint (who, which agent, where, what, findings). Identity comes
// from the verified Tapas token, never from the call's arguments; the rules
// read it as JSON, by the tags below.
type Input struct {
	Checkpoint string `json:"checkpoint"`
	Phase      Phase  `json:"phase"`
	Who        Who    `json:"who"`
	Agent      Agent  `json:"agent"`
	Where      Where  `json:"where"`
	What       What   `json:"what"`
	// Findings are what detectors spotted in What. No detector runs yet, so
	// it is always empty; rules may already match on it.
	Findings []Finding `json:"findings"`
	// Connection is set only for a call through an account an admin
	// connected for others. A call through the person's own has none, so its
	// input is what it was before there were shared ones.
	Connection *Connection `json:"connection,omitempty"`
	// Approval is the approved plan being applied: set in PhaseApply only.
	// A job's call never has it.
	Approval *Approval `json:"approval,omitempty"`
	// Grant, Job and Run are set only for a job's call, and mark it as one:
	// the approved plan it runs under, the job and the run. An interactive
	// call has none of them, so its input is what it was before they came.
	Grant *Grant `json:"grant,omitempty"`
	Job   *Job   `json:"job,omitempty"`
	Run   *Run   `json:"run,omitempty"`
	// App is set only for a call an app makes as the person using it
	// (Who), under its owner's approved list: the app and that approval.
	// Agent is empty for such a call.
	App *App `json:"app,omitempty"`
}

// Who is the person an agent acts for, and their groups. Email is set only
// for a job's call: the owner's verified email as the grant copied it when
// it was approved, never the person's current one.
type Who struct {
	Person string   `json:"person"`
	Email  string   `json:"email,omitempty"`
	Groups []string `json:"groups"`
}

// Agent is what made the call: the coding agent app's short and object
// names (empty for a personal token) and the token. What the MCP client
// calls itself is left out: the client chooses it, so no rule may rest on
// it. For a job's call, Name and App are the agent that proposed the plan,
// as recorded then, and Token is the job's connector token.
type Agent struct {
	Name  string `json:"name"`
	App   string `json:"app"`
	Token string `json:"token"`
}

// Where is the connector, its tool, and the tool's mode ("read" or "write")
// as the admin set it.
type Where struct {
	Connector string `json:"connector"`
	Tool      string `json:"tool"`
	Mode      string `json:"mode"`
}

// Connection is the shared account a call is made with: its id, the admin's
// name for it, and the account as the service named it, "" when it did not.
type Connection struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Account string `json:"account"`
}

// What is the content of the call: its arguments, a JSON object.
type What struct {
	Arguments json.RawMessage `json:"arguments"`
}

// Finding is one thing a detector spotted: which detector, and where in
// the input (a JSON path).
type Finding struct {
	Detector string `json:"detector"`
	Path     string `json:"path"`
}

// Approval is the plan whose apply is being checked, and who approved it.
type Approval struct {
	Plan string `json:"plan"`
	By   string `json:"by"`
}

// Grant is the approved plan a job's call runs under, and who approved it.
type Grant struct {
	Plan string `json:"plan"`
	By   string `json:"by"`
}

// App is the app making a call as the person using it: its row id, short
// name and owner, and the plan its owner approved its calls in.
type App struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Owner string `json:"owner"`
	Plan  string `json:"plan"`
}

// Job is the job making a call: its name and its row id.
type Job struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// Run is the run of a job making a call: its row id, what started it
// ("schedule" or "manual"), and how many calls of this tool the run has had
// forwarded so far, over all its attempts.
type Run struct {
	ID      string `json:"id"`
	Trigger string `json:"trigger"`
	Calls   int    `json:"calls"`
}

// Decision is a checker's answer. Reason is shown to the person on a deny.
// Rules are the titles of the rules that decided it, and Revision the rule
// set's, for the audit log. RuleIDs are the same rules' ids in the
// Describer's RuleSet, in the same order, when the checker has them.
type Decision struct {
	Effect   Effect
	Reason   string
	Rules    []string
	RuleIDs  []string
	Revision string
}

// Checker decides whether a tool call may go ahead.
type Checker interface {
	Check(ctx context.Context, in Input) (Decision, error)
}

// Evaluate asks c about in and fails closed: a nil checker, an error or an
// unknown effect denies. A deny always carries a reason. The error's text is
// not passed on, as it may hold what the checker saw.
func Evaluate(ctx context.Context, c Checker, in Input) Decision {
	if c == nil {
		return Decision{Effect: Deny, Reason: "No policy is configured."}
	}
	d, err := c.Check(ctx, in)
	switch {
	case err != nil:
		// Logged here, with what was asked of whom but not the arguments,
		// so an admin can tell a broken rule from a rule that denied.
		slog.Error("connector policy check failed; the call is denied", "phase", in.Phase, "person", in.Who.Person,
			"connector", in.Where.Connector, "tool", in.Where.Tool, "err", err)
		return Decision{Effect: Deny, Reason: "The policy check failed."}
	case d.Effect == Deny && d.Reason == "":
		d.Reason = "Denied by policy."
	case d.Effect != Allow && d.Effect != Deny && d.Effect != RequireApproval:
		return Decision{Effect: Deny, Reason: "The policy gave no valid answer."}
	}
	return d
}

// JobRuleUse is one use of a built-in job rule template: its id and its
// parameters, a JSON object. Every template's params.tool is the full call
// name of the tool it guards, <slug>__<tool>.
type JobRuleUse struct {
	Template string
	Params   json.RawMessage
}

// JobTemplate is one built-in job rule: its parameters and the tools whose
// arguments it knows. Covers is empty for a template that reads none.
type JobTemplate struct {
	ID     string
	Params []TemplateParam
	Covers []TemplateTool
}

// TemplateParam is one parameter of a template, and what it is for.
type TemplateParam struct{ Name, Doc string }

// TemplateTool is a tool a template covers, and every argument it knows for
// it: a call with another argument is denied.
type TemplateTool struct {
	Catalog, Tool string   // the connector's catalogue id and the tool's name
	Arguments     []string // every argument the template knows for the tool
}

// JobChecker decides a job's calls by the job's own rules, uses of the
// built-in templates.
type JobChecker interface {
	// Describe checks uses (templates known, parameters valid, each tool
	// covered and its listed arguments known) and words every rule; an
	// error says why the rules are refused. tools is each used tool with
	// its listed input schema.
	Describe(ctx context.Context, uses []JobRuleUse, tools []UsedTool) ([]Rule, error)
	// Derive is the examples Tapas makes for uses, for a job whose owner's
	// verified email is ownerEmail.
	Derive(ctx context.Context, uses []JobRuleUse, ownerEmail string) ([]Example, error)
	// CheckJob decides in by uses alone.
	CheckJob(ctx context.Context, uses []JobRuleUse, in Input) (Decision, error)
}

// UsedTool is a tool on a job's call list as its connector lists it.
type UsedTool struct {
	Catalog string // the connector's catalogue id
	Tool    string // the full call name, <slug>__<tool>
	Mode    string
	Schema  json.RawMessage // the tool's input schema as the connector lists it
	// Unlisted is set only to word a rule of a tool that is not listed
	// here, such as a published workflow's before it is proposed: a
	// template that compares its parameters with Schema then words the use
	// without comparing. A call list that is approved never sets it.
	Unlisted bool
	// Destinations is the noun for each argument of the tool that names
	// where a call acts, from the connector's catalogue entry; words only.
	Destinations map[string]string
}

// Example is a call Tapas made up to show what a rule does: a call of Tool
// with Arguments, as the run's Calls-th call of it, from a job whose owner
// is the one Derive was given. Denied is what the rules should decide.
type Example struct {
	Title, Tool string
	Arguments   json.RawMessage
	Denied      bool
	Calls       int // the input.run.calls it is evaluated with
}

// EvaluateJob asks c about in by uses and fails closed: a nil checker with
// any use, an error, or any effect but allow or deny denies, with a reason.
// With no uses the job's rules decide nothing, so the call is allowed. A
// job rule never asks for approval: nobody is there to give it.
func EvaluateJob(ctx context.Context, c JobChecker, uses []JobRuleUse, in Input) Decision {
	if len(uses) == 0 {
		return Decision{Effect: Allow}
	}
	if c == nil {
		return Decision{Effect: Deny, Reason: "No job rule checker is configured."}
	}
	d, err := c.CheckJob(ctx, uses, in)
	switch {
	case err != nil:
		slog.Error("job rule check failed; the call is denied", "connector", in.Where.Connector, "tool", in.Where.Tool,
			"job", jobID(in), "err", err)
		return Decision{Effect: Deny, Reason: "The job's rules could not be checked."}
	case d.Effect == Deny && d.Reason == "":
		d.Reason = "Denied by the job's rules."
	case d.Effect != Allow && d.Effect != Deny:
		return Decision{Effect: Deny, Reason: "The job's rules gave no valid answer."}
	}
	return d
}

func jobID(in Input) string {
	if in.Job == nil {
		return ""
	}
	return in.Job.ID
}
