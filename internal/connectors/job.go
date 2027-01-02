package connectors

import (
	"slices"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/model"
)

// JobGrant is what the broker enforces for one run of a job.
type JobGrant struct {
	Job        policy.Job
	Run        policy.Run // Calls is filled by the broker, per tool
	Connectors model.JobConnectors
	// Void is why the grant no longer holds; "" while it does.
	Void string
}

// Why a job's grant no longer holds. Any of them refuses every call of the
// job until its owner approves a new plan.
const (
	// VoidJobChanged: what the job runs, or its schedule, differs from
	// what was approved (model.Job.RunsDigest).
	VoidJobChanged = "job-changed"
	// VoidToolMode: an admin's mode of a listed tool differs from the one
	// approved, off and a deleted connector included.
	VoidToolMode = "tool-mode-changed"
	// VoidOwnerEmail: the owner's verified email differs from the one
	// copied into the grant at approval.
	VoidOwnerEmail = "owner-email-changed"
	// VoidEnded: the approval's end date (model.JobConnectors.Until) has
	// come.
	VoidEnded = "approval-ended"
)

// JobPlanned is a job form checked for the job plan action.
type JobPlanned struct {
	Creates                           bool
	Name, Template, Schedule, Command string
	Secrets                           []string // names of the secrets the job binds
	Version                           int64    // the existing job's version; 0 for a new one
	RunsDigest                        string
	// ID is the existing job's row id; "" for a new one.
	ID string
	// APIToken is whether the job's template gives its runs an API token.
	APIToken bool
	// Size is the size its runs get, in words.
	Size string
	// Namespace is the one the job is in: its team's.
	Namespace string
	// OwnerEmail is the owner's email as their row has it now
	// (model.Person.Email): the one a grant copies and GrantVoid compares.
	OwnerEmail string
	// DisplayName is what people call the job, before the change of one.
	DisplayName string
	// Settings is all the job is set to, for the person who approves it, a
	// line each in the platform's words, with what it changes from. Unshown
	// names what there are no words for.
	Settings []actions.Change
	Unshown  []string
	// Had is the call list the job has now, while its approval holds; nil
	// for none.
	Had *model.JobConnectors
}

// Pin is what a plan keeps of the job it was checked against.
func (p JobPlanned) Pin() JobPin {
	return JobPin{ID: p.ID, Version: p.Version, RunsDigest: p.RunsDigest, Secrets: p.Secrets, APIToken: p.APIToken, Size: p.Size, Namespace: p.Namespace}
}

// JobPin is what a job-connectors plan keeps of its job as planned:
// approving it refuses (409, the agent proposes again) when the job it
// would now write differs in any of them, so the owner approves only what
// the approval page showed (Q48, Q50).
type JobPin struct {
	ID         string   `json:"id"` // "" for a new job
	Version    int64    `json:"version"`
	RunsDigest string   `json:"runsDigest"`
	Secrets    []string `json:"secrets"`
	APIToken   bool     `json:"apiToken"`
	// Size is the size its runs get, in words; "" in a plan stored before
	// sizes were pinned.
	Size string `json:"size,omitempty"`
	// Namespace is its team's; "" in a plan stored before it was pinned.
	Namespace string `json:"namespace,omitempty"`
}

// Equal reports whether p and o pin the same job: a list of no secrets
// equals an absent one, and a pin with no size or namespace any.
func (p JobPin) Equal(o JobPin) bool {
	return p.ID == o.ID && p.Version == o.Version && p.RunsDigest == o.RunsDigest &&
		slices.Equal(p.Secrets, o.Secrets) && p.APIToken == o.APIToken &&
		(p.Size == o.Size || p.Size == "" || o.Size == "") &&
		(p.Namespace == o.Namespace || p.Namespace == "" || o.Namespace == "")
}
