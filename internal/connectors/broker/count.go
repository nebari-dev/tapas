package broker

import (
	"context"
	"log/slog"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// count keeps the run's count of forwarded calls of the tool, over all its
// attempts (Q63). It runs twice for a job's call. Before checkPolicy it
// reads the count, which the rules see as input.run.calls. After it, the
// rules having passed, it adds this call, but only if the count is still
// the one read: when another replica added first, it reads the count again
// and asks the rules again (checkPolicy), so two replicas cannot both pass
// a limit. It tries for as long as the count moves, since each lost add
// means another call was counted. A lost add after which the count has not
// moved is a store that does not count, and refuses, as does a caller that
// has gone. A refused call is never added; a call that is added is counted
// even when the connector then fails.
func (b *Broker) count(ctx context.Context, c *call) *sdk.CallToolResult {
	j := c.job
	if !j.read {
		j.read = true
		return b.readCount(ctx, c)
	}
	for {
		added, err := b.c.Jobs.AddRunCall(ctx, j.grant.Job.ID, j.grant.Run.ID, c.name, j.calls)
		switch {
		case err != nil:
			slog.Error("count a job's call", "job", j.grant.Job.ID, "run", j.grant.Run.ID, "tool", c.name, "err", err)
			return errorResult(c, outcomeUpstreamError, serverError)
		case added:
			return nil
		case ctx.Err() != nil:
			return errorResult(c, outcomeUpstreamError, serverError)
		}
		was := j.calls
		if res := b.readCount(ctx, c); res != nil {
			return res
		}
		if j.calls == was {
			slog.Error("a job's call could not be counted: the count did not move after a lost add", "job", j.grant.Job.ID, "run", j.grant.Run.ID, "tool", c.name, "count", was)
			return errorResult(c, outcomeUpstreamError, serverError)
		}
		if res := b.checkPolicy(ctx, c); res != nil {
			return res
		}
	}
}

// readCount reads the run's count of c's tool into c.job.calls.
func (b *Broker) readCount(ctx context.Context, c *call) *sdk.CallToolResult {
	n, err := b.c.Jobs.RunCalls(ctx, c.job.grant.Run.ID, c.name)
	if err != nil {
		slog.Error("read a run's call count", "job", c.job.grant.Job.ID, "run", c.job.grant.Run.ID, "tool", c.name, "err", err)
		return errorResult(c, outcomeUpstreamError, serverError)
	}
	c.job.calls = n
	return nil
}
