package connectors

import (
	"context"
	"errors"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
)

// Caller is who calls a connector's tool, all from the verified Tapas
// token: nothing in a call's arguments or headers can name another person
// or agent.
type Caller struct {
	// Principal is the token's owner, from the store, and Roles theirs.
	Principal authz.Principal
	Roles     []authz.Role
	// Token is the token used; Token.App names an agent's app.
	Token token.Token
	// Agent is the coding agent app's short name, "" for a personal token.
	Agent string
	// AgentApp is true when the token's app is a coding agent.
	AgentApp bool
	// Frames is true when the token's app may read Frames (its template
	// sets agentFrames); only such an agent reaches the built-in Frames
	// connector.
	Frames bool
	// Client is what the MCP client calls itself; display only.
	Client string
	// JobRun is the run a scheduled job's call says it is made by: the
	// JobRunHeader of the request, as sent. It is read only for a job
	// caller (JobCaller), and only a run of the token's own job that is
	// going now is believed.
	JobRun string
	// ServiceToken gives the caller's person's token for one of the agent
	// token broker's services (agentTokens.services), built from the
	// request the caller was authenticated by: the agent's own token, or
	// the person's browser session as they apply an approved plan. nil when
	// agent tokens are off.
	ServiceToken func(ctx context.Context, service string) (string, error)
	// Propose stores p as a plan for this caller through POST /api/plans,
	// with the caller's own credentials, so the scope, owner and pending
	// cap checks of any proposal apply. A refusal by that route is a
	// *ProposalRefused. nil when the caller cannot propose.
	Propose func(ctx context.Context, p actions.Proposal) (Proposed, error)
	// Notify tells the caller something about its call while the call is
	// still open (an MCP progress notification). Set only for a caller that
	// asked to wait on a held write and can be told: the broker then keeps
	// the call open until the plan is decided, instead of answering with
	// the plan. nil for every other caller.
	Notify func(ctx context.Context, message string) error
}

// Proposed is a plan a proposal became: its handle and the page its owner
// approves it at.
type Proposed struct{ ID, ApproveURL string }

// ProposalRefused is a proposal the plans route turned down; Text is its
// answer, for the agent.
type ProposalRefused struct{ Text string }

func (e *ProposalRefused) Error() string { return e.Text }

// MayUseConnectors reports whether c's token may reach connectors at all:
// a personal token, or the token of a coding agent's app. Any other app's
// or job's token is refused, since people the app is shared with, or the
// job's code, could make it act.
func (c Caller) MayUseConnectors() bool {
	return c.Token.ID != "" && (!c.Token.Workload() || c.Token.App != nil && c.Token.Job == "" && c.AgentApp)
}

// JobCaller reports whether c is a scheduled job's run calling the
// connector tools its owner granted the job: the job's own token of scope
// connectors. MayUseConnectors still refuses it (D15); the broker lets it
// call only its job's granted read tools, while a run of the job is going.
func (c Caller) JobCaller() bool {
	return c.Token.ID != "" && c.Token.Job != "" && c.Token.App == nil && c.Token.Scope == token.ScopeConnectors
}

// JobRunHeader names, on a scheduled job's connector call, the run making
// it: the run's handle (its pod's run label). The agent helper in the
// run's pod sets it; the gateway accepts only a run of the token's own job
// that is going now.
const JobRunHeader = "Tapas-Job-Run"

// TokenSource gives the bearer a connector's calls carry for subject, the
// person whose own connection it is. An error wrapping ErrNotConnected
// means there is no usable connection (always for subject "").
type TokenSource interface {
	Token(ctx context.Context, c Connector, subject string) (string, error)
}

// ErrNotConnected is a connector with no usable connection for the subject.
var ErrNotConnected = errors.New("connectors: not connected")

// ErrNotForCaller is a connector this caller may never use, whatever the
// person does: a built-in connector for certain agents only (Frames). The
// broker answers it as an unknown tool.
var ErrNotForCaller = errors.New("connectors: not for this caller")
