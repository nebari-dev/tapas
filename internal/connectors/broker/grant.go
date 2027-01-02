package broker

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// outcomeDeniedGrant is a job's call its grant does not allow: the tool is
// not on the job's list, the grant is void, or the connector or the tool's
// mode is not the one approved. A changed connector is a refusal of the
// job's call (audited as refused, a refusal row, counted), unlike a
// person's approved call, whose outcome stays connector_changed.
const outcomeDeniedGrant = "denied_grant"

// jobCall is what a job's call runs under, once grantRun found its run.
type jobCall struct {
	grant connectors.JobGrant
	// listed is the tool's entry on the job's list; its Tool is empty until
	// the call was found on the list.
	listed model.JobConnectorCall
	// calls is the run's count of the tool's forwarded calls as count last
	// read it, and read whether it has read it (count.go).
	calls int
	read  bool
}

// A job's grant is checked in two steps around authorize (Q81). grantRun
// runs first, before identify, so that every later refusal, identify's and
// authorize's included, is of a confirmed run and recorded against it;
// grantPin runs after authorize, as it needs the connector authorize read.

// grantRun confirms a job's call is of a run of the job and refuses one its
// grant does not allow by name. A call that names no run or attempt, or a
// run that is not the job's, is refused before anything else and is not
// recorded against a run. Then a void grant and a tool not on the list are
// refused, each naming the tool; a tool on a slug that is no connector is
// not on the list either.
func (b *Broker) grantRun(ctx context.Context, c *call) *sdk.CallToolResult {
	g, res := b.jobGrant(ctx, c.caller)
	if res != "" {
		return errorResult(c, res.outcome(), res.text())
	}
	c.job = &jobCall{grant: g}
	if g.Void != "" {
		text, ok := voidText(g, c.name)
		if !ok {
			slog.Error("a job's grant is void for an unknown reason", "job", g.Job.ID, "void", g.Void)
			text = serverError
		}
		return errorResult(c, outcomeDeniedGrant, text)
	}
	listed, ok := listedCall(g, c.name)
	if !ok {
		return errorResult(c, outcomeDeniedGrant, reasons.Msg(reasons.MsgJobCallNotListed, c.name))
	}
	c.job.listed = listed
	return nil
}

// grantPin refuses a job's listed call whose connector, as authorize read
// it, is not the one approved, by id and address, or whose tool's admin
// mode is not the approved one.
func (b *Broker) grantPin(_ context.Context, c *call) *sdk.CallToolResult {
	listed := c.job.listed
	if !pinned(listed, c.conn) {
		return errorResult(c, outcomeDeniedGrant, reasons.Msg(reasons.MsgJobCallConnectorChanged, c.name))
	}
	if string(connectors.ModeOf(c.conn.ToolModes, c.tool)) != listed.Mode {
		// The grant is void as soon as Tapas sees it (Q39); the mode is
		// read here too, so a change since the grant was read is not missed.
		return errorResult(c, outcomeDeniedGrant, reasons.Msg(reasons.MsgJobCallGrantToolModeChanged, c.name))
	}
	return nil
}

// A grant that could not be found for a job's caller: why, as an outcome
// and the text that goes with it.
type noGrant string

const (
	noRun        noGrant = "no-run"        // no run, or not the job's
	noGrantStore noGrant = "no-grant-read" // Jobs is nil or failed
)

// outcome is the audit outcome of a call refused for n.
func (n noGrant) outcome() string {
	if n == noRun {
		return outcomeDeniedToken
	}
	return outcomeUpstreamError
}

// text is what the caller is told for n.
func (n noGrant) text() string {
	if n == noRun {
		return reasons.Msg(reasons.MsgRunNotFound)
	}
	return serverError
}

// jobGrant is the grant caller's run makes calls under, or why there is
// none: the caller names no run or attempt, the run is not the job's, or
// the grant could not be read.
func (b *Broker) jobGrant(ctx context.Context, caller connectors.Caller) (connectors.JobGrant, noGrant) {
	j := caller.Job
	if j == nil || j.ID == "" || j.Run == "" || j.Attempt == "" {
		return connectors.JobGrant{}, noRun
	}
	if b.c.Jobs == nil {
		slog.Error("a job's connector call cannot be checked: no grants are configured", "job", j.ID)
		return connectors.JobGrant{}, noGrantStore
	}
	g, err := b.c.Jobs.Grant(ctx, j.ID, j.Run)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return connectors.JobGrant{}, noRun
	case err != nil:
		slog.Error("read a job's grant", "job", j.ID, "run", j.Run, "err", err)
		return connectors.JobGrant{}, noGrantStore
	case g.Job.ID != j.ID || g.Run.ID != j.Run:
		return connectors.JobGrant{}, noRun
	}
	return g, ""
}

// voidText is why a call of tool is refused under g, a void grant; false
// for a reason the broker does not know. An ended approval names when it
// ended, in UTC.
func voidText(g connectors.JobGrant, tool string) (string, bool) {
	if g.Void == connectors.VoidEnded && g.Connectors.Until != nil {
		return reasons.Msg(reasons.MsgJobCallGrantEnded, tool, reasons.FormatWhen(*g.Connectors.Until)), true
	}
	code, ok := map[string]reasons.MessageCode{
		connectors.VoidJobChanged: reasons.MsgJobCallGrantJobChanged,
		connectors.VoidToolMode:   reasons.MsgJobCallGrantToolModeChanged,
		connectors.VoidOwnerEmail: reasons.MsgJobCallGrantOwnerEmailChanged,
	}[g.Void]
	if !ok {
		return "", false
	}
	return reasons.Msg(code, tool), true
}

// listedCall is the entry of tool (slug__tool) on g's list.
func listedCall(g connectors.JobGrant, tool string) (model.JobConnectorCall, bool) {
	i := slices.IndexFunc(g.Connectors.Calls, func(l model.JobConnectorCall) bool { return l.Tool == tool })
	if i < 0 {
		return model.JobConnectorCall{}, false
	}
	return g.Connectors.Calls[i], true
}

// pinned reports whether conn is the connector listed was approved for, by
// id and address.
func pinned(listed model.JobConnectorCall, conn connectors.Connector) bool {
	id, _ := connectors.SplitPin(listed.ConnectorID)
	return id == conn.ID && listed.ConnectorURL == conn.URL
}

// pickOf is the connection listed was approved for.
func pickOf(listed model.JobConnectorCall) connectors.Pick {
	_, shared := connectors.SplitPin(listed.ConnectorID)
	return connectors.PickPinned(shared)
}
