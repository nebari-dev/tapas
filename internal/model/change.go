package model

import "time"

// The states of an AppChange. Requested: the gateway stored it and the
// controller has not opened its pull request yet. Open: the pull request is
// open. Failed: the controller could not go on (Message says why). Merging:
// someone allowed to asked to merge it. Merged: merged into the branch the
// app runs from. Conflict: the merge was refused (Message says why).
// Closed: the pull request was closed, or merged, on the code host itself.
const (
	ChangeRequested = "Requested"
	ChangeOpen      = "Open"
	ChangeFailed    = "Failed"
	ChangeMerging   = "Merging"
	ChangeMerged    = "Merged"
	ChangeConflict  = "Conflict"
	ChangeClosed    = "Closed"
)

// Limits of an AppChange.
const (
	MaxChangeTitle   = 200
	MaxChangeBody    = 4000
	MaxChangeMessage = 512
)

// AppChange is a change to an app's code that its owner or a collaborator
// proposed from a branch of the app's repository, and what became of it.
// Author, MergeRequestedBy and MergedBy are identity names: who made it,
// who asked to merge it and who merged it.
type AppChange struct {
	ID         string
	AppID      string
	Author     string
	Branch     string
	Title      string
	Body       string
	State      string
	PullNumber int32
	HeadSHA    string
	// Message is why a change Failed or met a Conflict; empty otherwise.
	Message          string
	MergeRequestedBy string
	// MergeVia is what let MergeRequestedBy merge (authz Decision.Via):
	// "owner", "platform-admin" or "collaborator".
	MergeVia string
	// MergeHead is the head commit the merger saw; the merge happens only
	// at that commit.
	MergeHead   string
	MergedBy    string
	MergeCommit string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Live is whether the change still goes on: not merged, failed or closed.
func (c AppChange) Live() bool {
	return c.State == ChangeRequested || c.State == ChangeOpen || c.State == ChangeMerging || c.State == ChangeConflict
}
