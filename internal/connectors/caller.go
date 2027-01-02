package connectors

import (
	"context"
	"errors"
	"fmt"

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
	// Trusted is true when that agent's owner lets it act as their own
	// read-write token would, without asking (authn.Trusted).
	Trusted bool
	// Frames is true when the token's app may read Frames (its template
	// sets agentFrames); only such an agent reaches the built-in Frames
	// connector.
	Frames bool
	// Client is what the MCP client calls itself; display only.
	Client string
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
	// OwnOnly refuses shared connections: the caller's calls use the
	// person's own account or none, whatever the person chose for their
	// agents. Set it for whatever shows or does things as the person
	// themselves: Tapas's own pages, and an app calling as its visitor.
	OwnOnly bool
	// Job is the job and run a job's connectors token calls for. Set only
	// for a token whose Job is set and whose scope is connectors; nil for
	// every other caller.
	Job *JobCaller
	// App is the app and its grant a call is made for, as the person in
	// Principal, who uses the app: set only by the app calls route, for a
	// caller with no token (#551); nil for every other caller.
	App *AppCaller
}

// JobCaller is the job a call is made for: the job's row id, and the run's
// row id and the attempt the job's helper sent with the call.
type JobCaller struct{ ID, Run, Attempt string } // Run is the run's row id

// Proposed is a plan a proposal became: its handle and the page its owner
// approves it at.
type Proposed struct{ ID, ApproveURL string }

// ProposalRefused is a proposal the plans route turned down; Text is its
// answer, for the agent.
type ProposalRefused struct{ Text string }

func (e *ProposalRefused) Error() string { return e.Text }

// MayUseConnectors reports whether c's token may reach connectors at all:
// a personal token, the token of a coding agent's app, or a job's
// connectors token with its Job set. Any other app's token, and a job's
// ordinary API token, is refused, since people the app is shared with, or
// the job's code, could make it act. Admission is not permission: a job's
// calls are each decided by the broker against the job's grant.
func (c Caller) MayUseConnectors() bool {
	if c.App != nil {
		// An app's call carries no token at all: the route checked who
		// uses the app, and the broker checks the app's list.
		return c.Token == (token.Token{}) && c.Job == nil
	}
	if c.Token.ID == "" {
		return false
	}
	if c.Job != nil || c.Token.Scope == token.ScopeConnectors {
		return c.Job != nil && c.Token.Scope == token.ScopeConnectors &&
			c.Token.App == nil && c.Token.Job != "" && c.Token.Job == c.Job.ID
	}
	return !c.Token.Workload() || c.Token.App != nil && c.Token.Job == "" && c.AgentApp
}

// TokenSource gives the bearer a connector's calls carry for subject, the
// person whose own connection it is. An error wrapping ErrNotConnected
// means there is no usable connection (always for subject "").
type TokenSource interface {
	Token(ctx context.Context, c Connector, subject string) (string, error)
}

// ErrNotConnected is a connector with no usable connection for the subject.
var ErrNotConnected = errors.New("connectors: not connected")

// Why there is no usable connection (ErrNotConnected) when the one to use is
// a shared one. Another is never used in its place.
var (
	// ErrSharedGone: it was removed, or is not open to the person.
	ErrSharedGone = fmt.Errorf("%w: the shared connection is gone", ErrNotConnected)
	// ErrSharedLapsed: an admin must connect it again.
	ErrSharedLapsed = fmt.Errorf("%w: the shared connection needs an admin", ErrNotConnected)
)

// ErrNotForCaller is a connector this caller may never use, whatever the
// person does: a built-in connector for certain agents only (Frames). The
// broker answers it as an unknown tool.
var ErrNotForCaller = errors.New("connectors: not for this caller")
