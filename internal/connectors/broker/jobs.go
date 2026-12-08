package broker

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// Jobs is where the broker finds a scheduled job's call (G6) and counts
// it for its run (G8): the store in production (StoreJobs).
type Jobs interface {
	// JobCall is the job jobID and its run the executor knows as
	// runHandle, while the job exists and that run is going; ErrNoJobCall
	// otherwise.
	JobCall(ctx context.Context, jobID, runHandle string) (JobCall, error)
	// CountCall counts one call of connector's tool by run that ended with
	// outcome, at at.
	CountCall(ctx context.Context, runID, connector, tool, outcome string, at time.Time) error
}

// JobCall is the job a call is made for, as it is now, and its run making
// the call.
type JobCall struct {
	JobID, JobName, Owner string
	Grant                 []model.JobConnectorGrant
	RunID, Trigger        string
}

// granted reports whether the job's grant holds conn's tool.
func (j JobCall) granted(conn, tool string) bool {
	return slices.ContainsFunc(j.Grant, func(g model.JobConnectorGrant) bool {
		return g.Connector == conn && slices.Contains(g.Tools, tool)
	})
}

// ErrNoJobCall is a job's call with no job or no run of it going.
var ErrNoJobCall = errors.New("broker: no run of the job is going")

// StoreJobs is Jobs over the store.
type StoreJobs struct{ DB *store.Store }

func (s StoreJobs) JobCall(ctx context.Context, jobID, runHandle string) (JobCall, error) {
	job, err := s.DB.Jobs().Get(ctx, jobID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return JobCall{}, ErrNoJobCall
	case err != nil:
		return JobCall{}, err
	case !job.DeletedAt.IsZero():
		return JobCall{}, ErrNoJobCall
	}
	run, err := s.DB.Jobs().RunByHandle(ctx, jobID, runHandle)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return JobCall{}, ErrNoJobCall
	case err != nil:
		return JobCall{}, err
	case run.Outcome != model.RunOutcomeRunning || !run.FinishTime.IsZero():
		return JobCall{}, ErrNoJobCall
	}
	return JobCall{
		JobID: job.ID, JobName: job.Name, Owner: job.Owner, Grant: job.Spec.Connectors,
		RunID: run.ID, Trigger: run.Trigger,
	}, nil
}

func (s StoreJobs) CountCall(ctx context.Context, runID, connector, tool, outcome string, at time.Time) error {
	return s.DB.Jobs().CountToolCall(ctx, runID, connector, tool, outcome, at)
}

// liveJobCall is caller's job and run, when caller is a job caller whose
// job exists, is its owner's, and has the run caller names going now.
// false otherwise; an error reading them is logged and is false too.
func (b *Broker) liveJobCall(ctx context.Context, caller connectors.Caller) (JobCall, bool) {
	if !caller.JobCaller() || b.c.Jobs == nil {
		return JobCall{}, false
	}
	j, err := b.c.Jobs.JobCall(ctx, caller.Token.Job, caller.JobRun)
	if err != nil {
		if !errors.Is(err, ErrNoJobCall) {
			slog.Error("read a job's connector call", "job", caller.Token.Job, "err", err)
		}
		return JobCall{}, false
	}
	return j, j.Owner == caller.Token.Owner && j.Owner == caller.Principal.ID
}

// identifyJob lets a job caller's call go on only when its job's run is
// going and the tool is in the job's grant (G6); any other call answers as
// an unknown tool. The mode is checked once the connector is read
// (authorize).
func (b *Broker) identifyJob(ctx context.Context, c *call) *sdk.CallToolResult {
	j, ok := b.liveJobCall(ctx, c.caller)
	if !ok {
		return noSuchTool(c, outcomeDeniedToken)
	}
	if c.tool == "" || !j.granted(c.conn.Slug, c.tool) {
		return noSuchTool(c, outcomeDeniedAuthz)
	}
	c.job = &j
	return nil
}

// jobInput adds j to the policy's input of its call (G7): the job, its run
// and its grant, made by a job with its token.
func jobInput(in *policy.Input, j *JobCall, tok string) {
	in.Agent = policy.Agent{Kind: policy.AgentJob, Token: tok}
	in.Job = &policy.Job{ID: j.JobID, Name: j.JobName}
	in.Run = &policy.Run{ID: j.RunID, Trigger: j.Trigger}
	grant := &policy.Grant{Connectors: []policy.GrantedConnector{}}
	for _, g := range j.Grant {
		grant.Connectors = append(grant.Connectors, policy.GrantedConnector{Connector: g.Connector, Tools: slices.Clone(g.Tools)})
	}
	in.Grant = grant
}

// jobTools are the tools a job caller lists: its job's granted tools the
// admin has as reads, of the connectors its owner may use and has
// connected; none while no run of the job is going.
func (b *Broker) jobTools(ctx context.Context, caller connectors.Caller) []*sdk.Tool {
	j, ok := b.liveJobCall(ctx, caller)
	if !ok {
		return nil
	}
	var out []*sdk.Tool
	for _, g := range j.Grant {
		conn, err := b.c.Connectors.BySlug(ctx, g.Connector)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				slog.Error("read a connector", "connector", g.Connector, "err", err)
			}
			continue
		}
		if !allowed(caller, conn) {
			continue
		}
		for _, t := range b.toolsOf(ctx, caller, conn) {
			slug, tool, _ := connectors.SplitTool(t.Name)
			if slug == conn.Slug && j.granted(slug, tool) && connectors.ModeOf(conn.ToolModes, tool) == connectors.ToolRead {
				out = append(out, t)
			}
		}
	}
	return out
}
