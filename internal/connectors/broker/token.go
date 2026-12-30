package broker

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/reasons"
)

// token gets the bearer of the connection the caller's calls to the
// connector use: their own, or its shared connection (via). A job's call,
// and an approved call, must use the connection that was approved: a person
// whose calls have since moved to the other one is refused, and nothing is
// sent through it.
func (b *Broker) token(ctx context.Context, c *call) *sdk.CallToolResult {
	bearer, via, err := b.bearer(ctx, c.caller, c.conn)
	switch {
	case errors.Is(err, connectors.ErrNotForCaller):
		return noSuchTool(c, outcomeDeniedAuthz)
	case errors.Is(err, connectors.ErrNotConnected), errors.Is(err, connectors.ErrUnavailable):
		return b.lapsed(c, err)
	case err != nil:
		return errorResult(c, outcomeUpstreamError, serverError)
	}
	c.bearer, c.via = bearer, via
	switch {
	case c.phase == phasePage && via.Shared:
		// A page shows the person their own data as theirs: never a shared
		// account's.
		return b.notConnected(c)
	case c.job != nil && c.job.listed.Shared != via.Shared:
		return errorResult(c, outcomeDeniedGrant, reasons.Msg(reasons.MsgJobCallConnectionChanged, c.name))
	case c.phase == phaseApply && c.approved.Shared != via.Shared:
		return errorResult(c, outcomeConnectorChanged, reasons.Msg(reasons.MsgConnectorConnectionMoved))
	}
	return nil
}

// lapsed ends c, whose connection gave no token for err (wrapping
// connectors.ErrNotConnected or ErrUnavailable), saying why in the words
// of the person's connections page: the connection was made with client
// settings that changed, it is not connected, or the vendor is not
// answering for now. A job's call is refused for the first two, as
// notConnected says; the last is the vendor failing, not a refusal.
func (b *Broker) lapsed(c *call, err error) *sdk.CallToolResult {
	where := strings.TrimRight(b.c.PublicURL, "/") + connectionsPath
	refused := outcomeNotConnected
	if c.job != nil {
		refused = outcomeDeniedNotConnected
	}
	pick := func(person, job reasons.MessageCode, args ...any) string {
		if c.job != nil {
			return reasons.Msg(job, append([]any{c.name}, args...)...)
		}
		return reasons.Msg(person, args...)
	}
	switch {
	case errors.Is(err, connectors.ErrClientChanged):
		return errorResult(c, refused, pick(reasons.MsgConnectorSettingsChanged, reasons.MsgJobCallSettingsChanged, c.conn.Name, where))
	case errors.Is(err, connectors.ErrUnavailable):
		return errorResult(c, outcomeUpstreamError, pick(reasons.MsgConnectorUnavailable, reasons.MsgJobCallUnavailable, c.conn.Name))
	}
	return b.notConnected(c)
}

// CallerTokens is a token source that needs the whole caller, not only the
// person: a built-in connector whose bearer depends on the agent asking,
// such as Frames, which only an agent with the Frames cap may reach.
type CallerTokens interface {
	TokenFor(ctx context.Context, c connectors.Connector, caller connectors.Caller) (string, error)
}

// ConnectionTokens is a token source that picks the connection each
// caller's calls use: their own, or the connector's shared connection while
// they may use it (the vault).
type ConnectionTokens interface {
	// TokenVia is the bearer of the connection caller's calls to c use, and
	// which one it is.
	TokenVia(ctx context.Context, c connectors.Connector, caller connectors.Caller) (string, connectors.Via, error)
	// InvalidateVia replaces refused, which c refused, on the connection
	// via names.
	InvalidateVia(ctx context.Context, c connectors.Connector, caller connectors.Caller, via connectors.Via, refused string) error
}

// bearer is the bearer for caller's calls to conn and the connection it
// came from: the caller's own, or conn's shared connection when the token
// source picks it (ConnectionTokens); ErrNotConnected without a token
// source, a person or a connection, and ErrNotForCaller for a connector the
// caller may never use.
func (b *Broker) bearer(ctx context.Context, caller connectors.Caller, conn connectors.Connector) (string, connectors.Via, error) {
	if b.c.Tokens == nil || caller.Principal.ID == "" {
		return "", connectors.Via{}, connectors.ErrNotConnected
	}
	var bearer string
	var via connectors.Via
	var err error
	switch t := b.c.Tokens.(type) {
	case ConnectionTokens:
		bearer, via, err = t.TokenVia(ctx, conn, caller)
	case CallerTokens:
		bearer, err = t.TokenFor(ctx, conn, caller)
	default:
		bearer, err = b.c.Tokens.Token(ctx, conn, caller.Principal.ID)
	}
	if err != nil && !errors.Is(err, connectors.ErrNotConnected) && !errors.Is(err, connectors.ErrNotForCaller) {
		slog.Error("open a connector's token", "connector", conn.Slug, "err", err)
	}
	return bearer, via, err
}

// notConnected ends c as not connected and tells its caller where to
// connect the connector. A job's call is refused (a denied_ outcome, so it
// is audited, counted and recorded as a refusal of its run) and its answer
// names the tool, as the run's refusal is read by the owner; a person's
// call keeps not_connected.
func (b *Broker) notConnected(c *call) *sdk.CallToolResult {
	where := strings.TrimRight(b.c.PublicURL, "/") + connectionsPath
	switch {
	case c.job != nil:
		return errorResult(c, outcomeDeniedNotConnected, reasons.Msg(reasons.MsgJobCallNotConnected, c.name, c.conn.Name, where))
	case c.conn.NotConnected != "":
		return errorResult(c, outcomeNotConnected, c.conn.NotConnected)
	}
	return errorResult(c, outcomeNotConnected, reasons.Msg(reasons.MsgConnectorNotConnected, c.conn.Name, where))
}

// connectionsPath is the page of the UI people connect accounts at.
const connectionsPath = "/settings/connections"
