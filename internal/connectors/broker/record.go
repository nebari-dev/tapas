package broker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// How a call ended, for its audit row.
const (
	outcomeOK           = "ok"
	outcomeToolError    = "tool_error"
	outcomeDeniedToken  = "denied_token"
	outcomeDeniedAuthz  = "denied_authz"
	outcomeDeniedPolicy = "denied_policy"
	outcomeNotConnected = "not_connected"
	// outcomeDeniedNotConnected is a job's call refused for a lapsed
	// connection: a refusal of the run, where a person's call is
	// not_connected.
	outcomeDeniedNotConnected = "denied_not_connected"
	outcomeUpstreamError      = "upstream_error"
	outcomeTimeout            = "timeout"
	// outcomeConnectorChanged: an approved call whose connector moved or was
	// made again since it was asked.
	outcomeConnectorChanged = "connector_changed"
	// outcomeProposed is a write that became a plan; nothing was forwarded.
	outcomeProposed = "proposed"
)

// actionCall is the audit action of a connector tool call.
const actionCall = "connector.call"

// auditTimeout bounds writing the row. The row is written even when the
// agent has gone, since the connector may already have acted.
const auditTimeout = 10 * time.Second

// callDetail is the detail of a call's audit row: names and the outcome
// only, never arguments, results, tokens or what a connector said.
type callDetail struct {
	// Tool is the name the caller asked for, which can be any text an agent
	// made up; ToolOffered is true when the connector's own list has it. It
	// is absent when the list does not, when the tool is off and when the
	// call was refused before the list was read.
	Tool        string `json:"tool"`
	ToolOffered bool   `json:"tool_offered,omitempty"`
	Mode        string `json:"mode"`
	Outcome     string `json:"outcome"`
	// Agent is the coding agent app's object name, "" for a personal token.
	Agent  string `json:"agent"`
	Client string `json:"client"`
	// AtOnce is true for a write made without asking its person.
	AtOnce bool `json:"at_once,omitempty"`
	// Plan is the plan a write became.
	Plan string `json:"plan,omitempty"`
	// Policy is the policy's effect; "" when it was not asked. PolicyRules
	// are the titles of the rules that decided it, and PolicyRevision the
	// rule set's revision.
	Policy         string   `json:"policy"`
	PolicyRules    []string `json:"policyRules,omitempty"`
	PolicyRevision string   `json:"policyRevision,omitempty"`
	// Connection is "shared" when the call went through a shared connection
	// of the connector (as the caller, who is still Actor and ObjectOwner),
	// and ConnectionID which one; both are absent for the caller's own, so
	// such a call writes the detail it always did.
	Connection   string `json:"connection,omitempty"`
	ConnectionID string `json:"connectionId,omitempty"`
	// UpstreamCalls is how many calls a narrowed call made to the
	// connector; absent when it was not narrowed.
	UpstreamCalls int   `json:"upstreamCalls,omitempty"`
	Ms            int64 `json:"ms"`
	// Job and Run are the row ids of the job and run a job's call was made
	// for, once grantRun found the run to be the job's. JobPolicy is the job's
	// own rules' effect and JobPolicyRules the titles of the rules that
	// decided it; Policy above is the org policy's. All are absent for
	// every other call, so its detail is what it was before jobs.
	Job            string   `json:"job,omitempty"`
	Run            string   `json:"run,omitempty"`
	JobPolicy      string   `json:"jobPolicy,omitempty"`
	JobPolicyRules []string `json:"jobPolicyRules,omitempty"`
	// App, AppName and AppOwner are the row id, short name and owner of
	// the app a call was made through as the person using it, and AppPlan
	// the plan its owner approved its calls in; absent for every other
	// call.
	App      string `json:"app,omitempty"`
	AppName  string `json:"appName,omitempty"`
	AppOwner string `json:"appOwner,omitempty"`
	AppPlan  string `json:"appPlan,omitempty"`
}

// record writes the call's audit row once its outcome is known and returns
// the answer to give. When the row cannot be written, res is withheld and
// the call answers an error (D19). A job's call Tapas refused is also
// recorded against its run (refuse).
func (b *Broker) record(ctx context.Context, c *call, res *sdk.CallToolResult) *sdk.CallToolResult {
	b.refuse(ctx, c, res)
	b.logRun(ctx, c, res)
	if b.appendRow(ctx, c) != nil {
		return errorResult(c, c.outcome, serverError)
	}
	return res
}

// refuse records a job's call Tapas refused against its run, with the text
// the call was answered with: every outcome starting denied_ (a call its
// grant or a rule did not allow, a tool the connector does not offer, a
// lapsed connection). A connector's
// own failure (a tool error, a timeout, no answer) and Tapas failing to
// check the call are not refusals, and a call not yet found to be a run of
// the job (c.job nil) is not recorded against any run. A row that cannot
// be written is logged: the call stays refused and its audit row records
// it.
func (b *Broker) refuse(ctx context.Context, c *call, res *sdk.CallToolResult) {
	reason, ok := refusalReason(c)
	if !ok || b.c.Jobs == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	r := model.RunRefusal{
		JobID: c.job.grant.Job.ID, RunID: c.job.grant.Run.ID, Attempt: c.caller.Job.Attempt, At: b.c.Now(),
		Reason: string(reason), Tool: c.name, Message: answerText(res),
	}
	if err := b.c.Jobs.Refuse(ctx, r); err != nil {
		slog.Error("record a job's refused call", "job", r.JobID, "run", r.RunID, "tool", r.Tool, "outcome", c.outcome, "err", err)
	}
}

// answerText is the text a call was answered with when it is one text
// block: a refusal's words.
func answerText(res *sdk.CallToolResult) string {
	if res != nil && len(res.Content) == 1 {
		if t, ok := res.Content[0].(*sdk.TextContent); ok {
			return t.Text
		}
	}
	return ""
}

// logRun keeps a job's call in its run's call log, allowed or refused,
// with a summary of what it asked (askedOf) and, for a refused call, the
// words it was answered with. A call not yet found to be a run of the job
// is not kept. A row that cannot be written is logged; the call's answer
// and audit row stay as they are.
func (b *Broker) logRun(ctx context.Context, c *call, res *sdk.CallToolResult) {
	if c.job == nil || c.caller.Job == nil || b.c.Jobs == nil {
		return
	}
	e := model.RunCallEntry{
		JobID: c.job.grant.Job.ID, RunID: c.job.grant.Run.ID, Attempt: c.caller.Job.Attempt, At: b.c.Now(),
		Tool: c.name, Outcome: c.outcome, Allowed: !strings.HasPrefix(c.outcome, deniedPrefix), Asked: askedOf(c.args),
	}
	if !e.Allowed {
		e.Message = answerText(res)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	if err := b.c.Jobs.Log(ctx, e); err != nil {
		slog.Error("log a job's connector call", "job", e.JobID, "run", e.RunID, "tool", e.Tool, "outcome", e.Outcome, "err", err)
	}
}

// refusalReason is the run reason of a job's call Tapas refused; false for
// any other call.
func refusalReason(c *call) (reasons.Code, bool) {
	switch {
	case c.job == nil || c.caller.Job == nil:
		return "", false
	case c.outcome == outcomeDeniedNotConnected:
		return reasons.ConnectorNotConnected, true
	case strings.HasPrefix(c.outcome, deniedPrefix):
		return reasons.ConnectorCallRefused, true
	}
	return "", false
}

// deniedPrefix starts every outcome of a call Tapas refused.
const deniedPrefix = "denied_"

// appendRow writes c's audit row; a failure is logged and returned.
func (b *Broker) appendRow(ctx context.Context, c *call) error {
	if b.c.Audit == nil {
		slog.Error("connector calls cannot be audited: no audit log is configured")
		return errNoAudit
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	if err := b.c.Audit.Append(ctx, auditRow(c, b.c.Now())); err != nil {
		slog.Error("audit a connector call", "connector", c.conn.Slug, "outcome", c.outcome, "err", err)
		return err
	}
	return nil
}

var errNoAudit = errors.New("broker: no audit log")

// auditRow is c's audit row, at now.
func auditRow(c *call, now time.Time) store.AuditEvent {
	who, via := store.ActorStrings(model.Actor{Person: c.caller.Principal.ID, Token: c.caller.Token.ID})
	d := callDetail{
		Tool: c.tool, ToolOffered: c.listed != nil, Mode: string(c.mode), Outcome: c.outcome, Client: c.caller.Client, AtOnce: c.atOnce != nil,
		Plan: c.plan, Policy: string(c.decision.Effect), PolicyRules: c.decision.Rules, PolicyRevision: c.decision.Revision,
		UpstreamCalls: c.upstreamCalls, Ms: now.Sub(c.started).Milliseconds(), ConnectionID: c.used.ID,
	}
	if c.used.Shared() {
		d.Connection = "shared"
	}
	if j := c.job; j != nil {
		d.Job, d.Run = j.grant.Job.ID, j.grant.Run.ID
		d.JobPolicy, d.JobPolicyRules = string(c.jobDecision.Effect), c.jobDecision.Rules
	}
	if app := c.caller.Token.App; app != nil {
		d.Agent = app.Name
	}
	if a := c.appOf(); a != nil {
		d.App, d.AppName, d.AppOwner, d.AppPlan = a.ID, a.Name, a.Owner, a.Plan
	}
	detail, _ := json.Marshal(d) // plain strings and a number: cannot fail
	return store.AuditEvent{
		Actor: who, Via: via, Action: actionCall, ObjectKind: "connector",
		ObjectName: c.conn.Slug, ObjectID: c.conn.ID, ObjectOwner: c.caller.Principal.ID,
		Allowed: !strings.HasPrefix(c.outcome, deniedPrefix), Detail: detail,
	}
}
