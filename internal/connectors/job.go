package connectors

import (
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
)

// JobPlanned is a job form checked for the job plan action.
type JobPlanned struct {
	Creates                           bool
	Name, Template, Schedule, Command string
	Secrets                           []string // names of the secrets the job binds
	Version                           int64    // the existing job's version; 0 for a new one
	RunsDigest                        string
}
