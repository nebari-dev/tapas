package actions

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// Change is one field a plan changes, as the review screen shows it.
type Change struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// Planned is a checked proposal: what it does in words and field by field.
type Planned struct {
	Proposal
	// TargetName is the display name of the app the change acts on.
	TargetName string   `json:"targetName,omitempty" doc:"Display name of the app the change acts on"`
	Summary    string   `json:"summary"`
	Changes    []Change `json:"changes"`
	// Destructive is true for a change that cannot be undone (deleting an app).
	Destructive bool `json:"destructive"`
	// AtOnce is true for a change made without asking the person
	// (internal/consent): it never waited for them.
	AtOnce bool `json:"atOnce,omitempty" doc:"The change was made at once, without waiting for the person"`
	// Account names the shared account a connector call is made with; "" for
	// the person's own, and for every other action.
	Account string `json:"account,omitempty" doc:"The shared account a connector call is made with; absent for the person's own"`
	// Job is what the approval page shows of a job-connectors plan; nil for
	// every other action, which then has no job key at all.
	Job *JobPlan `json:"job,omitempty" doc:"The job, its connector calls and job rules, for a job-connectors plan only"`
	// App is what the approval page shows of an app-connectors plan; nil
	// for every other action.
	App *AppPlan `json:"app,omitempty" doc:"The app and the connector calls it may make as the people using it, for an app-connectors plan only"`
}

// AppPlan is an app and the connector calls it may make as the people
// using it, as its owner sees them when approving. The rules' words are
// the platform's own, as for a job.
type AppPlan struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	DisplayName string        `json:"displayName"`
	Owner       string        `json:"owner"`
	Calls       []JobPlanCall `json:"calls"`
	Rules       []JobPlanRule `json:"rules"`
	// Until is when the approval ends, in UTC; nil for none.
	Until *time.Time `json:"until,omitempty"`
}

// JobPlan is a job and its connector calls as the person approving them
// sees it. Every rule's title and description, and every example, are
// Tapas's own words for a built-in template and its parameters: nothing
// here repeats how the proposing agent described a rule.
type JobPlan struct {
	// Creates is true for a new job, false for a change of an existing one.
	Creates bool `json:"creates"`
	// RunsAs is the identity name of the person the job runs as: its owner.
	RunsAs   string `json:"runsAs"`
	Template string `json:"template"`
	// Schedule is the cron expression and time zone; empty runs on demand.
	Schedule string `json:"schedule,omitempty"`
	Command  string `json:"command"`
	// Secrets are the names of the secrets the job binds.
	Secrets  []string         `json:"secrets,omitempty"`
	Calls    []JobPlanCall    `json:"calls"`
	Rules    []JobPlanRule    `json:"rules"`
	Examples []JobPlanExample `json:"examples"`
	// Until is when the approval ends, in UTC; nil for none.
	Until *time.Time `json:"until,omitempty"`
	// DisplayName is what people call the job, before the change of one.
	DisplayName string `json:"displayName,omitempty"`
	// Settings is all the job is set to, a line each in Tapas's words; From
	// is set only where the plan changes it. Empty in a plan stored before
	// it existed, which then does not show the whole job.
	Settings []Change `json:"settings,omitempty" doc:"All the job is set to, a line each; from is empty where the plan changes nothing"`
	// Unshown names what the job has that Settings has no words for.
	Unshown []string `json:"unshown,omitempty" doc:"What the job has that settings does not show"`
	// Had is what the job may call now; nil for a new job, or one whose
	// calls are not approved.
	Had *JobPlanHad `json:"had,omitempty" doc:"What the job may call before this change; absent when it may call nothing"`
}

// JobPlanHad is the calls and rules a job has before a plan changes them.
type JobPlanHad struct {
	Calls []JobPlanCall `json:"calls"`
	Rules []JobPlanRule `json:"rules"`
	// Until is when that approval ends, in UTC; nil for none.
	Until *time.Time `json:"until,omitempty"`
}

// JobPlanCall is one tool on the job's call list: its connector's short
// name and name, the full call name, and the admin's mode for it.
type JobPlanCall struct {
	Connector     string `json:"connector"`
	ConnectorName string `json:"connectorName"`
	// Address is the connector's: two may have one name, and one may move.
	Address string `json:"address,omitempty" doc:"Where the connector is"`
	Tool    string `json:"tool"`
	Mode    string `json:"mode"`
	// Unchecked is true for a write whose only rule is how often it is
	// called: the job may send it anything.
	Unchecked bool `json:"unchecked,omitempty" doc:"No rule checks what the job sends"`
	// Account names the shared account the call is made with; "" for the
	// owner's own.
	Account string `json:"account,omitempty" doc:"The shared account the call is made with; absent for the owner's own"`
}

// JobPlanRule is one use of a built-in job rule template, in Tapas's words.
type JobPlanRule struct {
	Template string `json:"template"`
	// Tool is the full call name, <slug>__<tool>, the rule guards, as on the
	// call list.
	Tool        string `json:"tool"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

// JobPlanExample is a call Tapas made up to show what the rules decide: a
// call of Tool with Arguments as the run's Calls-th call of it, and Expect,
// "allowed" or "denied".
type JobPlanExample struct {
	Title     string          `json:"title"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Calls     int             `json:"calls"`
	Expect    string          `json:"expect"`
}

// Param describes one parameter an action takes.
type Param struct {
	Name string `json:"name"`
	Doc  string `json:"doc"`
}

// Info describes an action to a model or an agent.
type Info struct {
	ID      string  `json:"id"`
	Summary string  `json:"summary"`
	Params  []Param `json:"params,omitempty"`
	// Hidden leaves the action out of Describe, so no agent or model is
	// offered it: it is proposed only by code that builds its parameters
	// (a connector call). A proposal naming it is planned as any other.
	Hidden bool `json:"-"`
}

// Action is one kind of change. Plan and Apply act as the person in ctx,
// through the same checks as the REST API: Plan reads only and fails as the
// API would (an app that is not theirs is not found); Apply makes the change.
type Action interface {
	Info() Info
	Plan(ctx context.Context, p Proposal) (Planned, error)
	Apply(ctx context.Context, p Proposal) error
}

// ErrUnknownAction is returned for a proposal naming no catalog action.
var ErrUnknownAction = errors.New("no such action")

// Catalog is the set of actions, in registration order.
type Catalog struct{ list []Action }

// NewCatalog returns a catalog of as.
func NewCatalog(as ...Action) *Catalog { return &Catalog{list: as} }

// Get returns the action with id.
func (c *Catalog) Get(id string) (Action, bool) {
	i := slices.IndexFunc(c.list, func(a Action) bool { return a.Info().ID == id })
	if i < 0 {
		return nil, false
	}
	return c.list[i], true
}

// Describe lists every action that is not hidden, for a model's or an
// agent's instructions.
func (c *Catalog) Describe() []Info {
	out := make([]Info, 0, len(c.list))
	for _, a := range c.list {
		if i := a.Info(); !i.Hidden {
			out = append(out, i)
		}
	}
	return out
}

// Plan checks p against its action.
func (c *Catalog) Plan(ctx context.Context, p Proposal) (Planned, error) {
	a, ok := c.Get(p.Action)
	if !ok {
		return Planned{}, ErrUnknownAction
	}
	return a.Plan(ctx, p)
}
