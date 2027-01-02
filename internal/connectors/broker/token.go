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

// token gets the bearer of the connection the call uses (used): the one it
// was approved with for an approved call and a job's, else the one the
// person chose. Whether it is a shared one is checked again here, whatever
// the token source answers: a caller that takes the person's own account
// alone never gets another.
func (b *Broker) token(ctx context.Context, c *call) *sdk.CallToolResult {
	bearer, used, err := b.bearer(ctx, c.caller, c.conn, c.pick())
	c.used = used
	switch {
	case errors.Is(err, connectors.ErrNotForCaller):
		return noSuchTool(c, outcomeDeniedAuthz)
	case errors.Is(err, connectors.ErrNotConnected), errors.Is(err, connectors.ErrUnavailable):
		return b.lapsed(c, err)
	case err != nil:
		return errorResult(c, outcomeUpstreamError, serverError)
	case c.caller.OwnOnly && used.Shared():
		c.used = connectors.Connection{}
		return b.notConnected(c)
	}
	if id, ok := c.pick().Pinned(); ok && id != used.ID {
		return movedConnection(c)
	}
	c.bearer = bearer
	return nil
}

// pick is the connection c must use: for an approved call and a job's, the
// one that was approved, whatever its person chose since. Any other call
// leaves it to their choice.
func (c *call) pick() connectors.Pick {
	switch {
	case c.job != nil:
		return pickOf(c.job.listed)
	case c.phase == phaseApply:
		return connectors.PickPinned(c.approved.Shared)
	}
	return connectors.Pick{}
}

// movedConnection ends a call approved for a connection that is no longer
// there for its person: it is made through no other.
func movedConnection(c *call) *sdk.CallToolResult {
	if c.job != nil {
		return errorResult(c, outcomeDeniedGrant, reasons.Msg(reasons.MsgJobCallConnectionChanged, c.name))
	}
	return errorResult(c, outcomeConnectorChanged, reasons.Msg(reasons.MsgConnectorConnectionMoved))
}

// lapsed ends c, whose connection gave no token for err (wrapping
// connectors.ErrNotConnected or ErrUnavailable), saying why in the words
// of the person's connections page: the shared account is gone or needs an
// admin, the connection was made with client settings that changed, it is not connected, or the vendor is not
// answering for now. A job's call is refused for all but the last, as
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
	case errors.Is(err, connectors.ErrSharedGone):
		if _, pinned := c.pick().Pinned(); pinned {
			return movedConnection(c)
		}
		return errorResult(c, refused, reasons.Msg(reasons.MsgConnectorSharedGone, c.conn.Name, where))
	case errors.Is(err, connectors.ErrSharedLapsed):
		return errorResult(c, refused, pick(reasons.MsgConnectorSharedLapsed, reasons.MsgJobCallSharedLapsed, c.used.Label(), c.conn.Name))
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

// ConnectionTokens is a token source with more than one connection for a
// caller: their own, and the shared ones they may use (the vault).
type ConnectionTokens interface {
	// TokenVia is the bearer of the connection of c that pick names, or that
	// caller chose, and which one it is.
	TokenVia(ctx context.Context, c connectors.Connector, caller connectors.Caller, pick connectors.Pick) (string, connectors.Connection, error)
	// InvalidateVia replaces refused, which c refused, on the connection
	// used.
	InvalidateVia(ctx context.Context, c connectors.Connector, caller connectors.Caller, used connectors.Connection, refused string) error
}

// bearer is the bearer for caller's calls to conn and the connection it
// came from: the one pick names or the caller chose (ConnectionTokens), the
// caller's own from any other token source; ErrNotConnected without a token
// source, a person or a connection, and ErrNotForCaller for a connector the
// caller may never use.
func (b *Broker) bearer(ctx context.Context, caller connectors.Caller, conn connectors.Connector, pick connectors.Pick) (string, connectors.Connection, error) {
	if b.c.Tokens == nil || caller.Principal.ID == "" {
		return "", connectors.Connection{}, connectors.ErrNotConnected
	}
	var bearer string
	var used connectors.Connection
	var err error
	switch t := b.c.Tokens.(type) {
	case ConnectionTokens:
		bearer, used, err = t.TokenVia(ctx, conn, caller, pick)
	case CallerTokens:
		bearer, err = t.TokenFor(ctx, conn, caller)
	default:
		bearer, err = b.c.Tokens.Token(ctx, conn, caller.Principal.ID)
	}
	if err != nil && !errors.Is(err, connectors.ErrNotConnected) && !errors.Is(err, connectors.ErrNotForCaller) {
		slog.Error("open a connector's token", "connector", conn.Slug, "err", err)
	}
	return bearer, used, err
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
