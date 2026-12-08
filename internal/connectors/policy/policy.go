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
	// Approval is the approved plan being applied: set in PhaseApply only.
	Approval *Approval `json:"approval,omitempty"`
	// Job, Run and Grant are set only for a scheduled job's call: the job,
	// the run making the call, and the tools its owner granted the job.
	// Agent.Kind is then AgentJob.
	Job   *Job   `json:"job,omitempty"`
	Run   *Run   `json:"run,omitempty"`
	Grant *Grant `json:"grant,omitempty"`
}

// Job is the job whose run makes a call: its row id and short name.
type Job struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Run is the run making a job's call, and what started it: "schedule" or
// "manual".
type Run struct {
	ID      string `json:"id"`
	Trigger string `json:"trigger"`
}

// Grant is the connector tools a job's owner granted it.
type Grant struct {
	Connectors []GrantedConnector `json:"connectors"`
}

// GrantedConnector is one connector of a grant and its granted tools.
type GrantedConnector struct {
	Connector string   `json:"connector"`
	Tools     []string `json:"tools"`
}

// Who is the person an agent acts for, and their groups.
type Who struct {
	Person string   `json:"person"`
	Groups []string `json:"groups"`
}

// Agent is what made the call: the coding agent app's short and object
// names (empty for a personal token) and the token. What the MCP client
// calls itself is left out: the client chooses it, so no rule may rest on
// it. Kind says what made the call, so a rule tells a person's own token
// from their coding agent and from a scheduled job (Input.Job).
type Agent struct {
	Kind  AgentKind `json:"kind"`
	Name  string    `json:"name"`
	App   string    `json:"app"`
	Token string    `json:"token"`
}

// AgentKind is what made a call.
type AgentKind string

const (
	// AgentPerson is the person's own personal token.
	AgentPerson AgentKind = "person"
	// AgentCoding is the token of the person's coding agent app.
	AgentCoding AgentKind = "agent"
	// AgentJob is a scheduled job's run, with its granted tools.
	AgentJob AgentKind = "job"
)

// Where is the connector, its tool, and the tool's mode ("read" or "write")
// as the admin set it.
type Where struct {
	Connector string `json:"connector"`
	Tool      string `json:"tool"`
	Mode      string `json:"mode"`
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
