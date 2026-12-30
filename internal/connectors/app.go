package connectors

import "github.com/nebari-dev/javo/internal/model"

// Why an app's grant (model.AppConnectors) no longer holds, beside the
// reasons it shares with a job's: VoidToolMode, VoidOwnerEmail and
// VoidEnded. Any of them refuses every call of the app until its owner
// approves a new plan.
const (
	// VoidAppChanged: what the app runs differs from what was approved
	// (model.App.RunsDigest).
	VoidAppChanged = "app-changed"
	// VoidOwnerChanged: the app has another owner than the one who
	// approved it.
	VoidOwnerChanged = "owner-changed"
	// VoidOthersCode: the app runs code its owner does not write alone
	// (editors, a managed source, a preview), as model.RunsOthersCode says.
	VoidOthersCode = "runs-others-code"
)

// AppPlanned is an app as the app-connectors action plans its grant: as
// the apps API reads the caller's app now.
type AppPlanned struct {
	ID, Name, DisplayName string
	// Owner is the owner's identity name, and OwnerEmail their email as
	// their row has it now (the one a grant copies).
	Owner, OwnerEmail string
	RunsDigest        string // model.App.RunsDigest
	// OthersCode is true for an app whose code someone other than its owner
	// can change (model.RunsOthersCode, or a preview).
	OthersCode bool
}

// Pin is what a plan keeps of the app it was checked against.
func (p AppPlanned) Pin() AppPin { return AppPin{ID: p.ID, Owner: p.Owner, RunsDigest: p.RunsDigest} }

// AppPin is what an app-connectors plan keeps of its app: approving it
// refuses (409, the agent proposes again) when the app differs in any of
// them, so the owner approves only for the app the page showed.
type AppPin struct {
	ID         string `json:"id"`
	Owner      string `json:"owner"`
	RunsDigest string `json:"runsDigest"`
}

// AppCaller is the app a call is made for as the person using it: the app
// by its row id, short name, object name and display name, its owner by
// identity name, and its grant, which the route found to hold.
type AppCaller struct {
	ID, Name, Object, DisplayName, Owner string
	Grant                                model.AppConnectors
}
