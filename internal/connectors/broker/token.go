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

// token gets the bearer of the caller's connection to the connector.
func (b *Broker) token(ctx context.Context, c *call) *sdk.CallToolResult {
	bearer, err := b.bearer(ctx, c.caller, c.conn)
	switch {
	case errors.Is(err, connectors.ErrNotForCaller):
		return noSuchTool(c, outcomeDeniedAuthz)
	case errors.Is(err, connectors.ErrNotConnected):
		return errorResult(c, outcomeNotConnected, b.notConnected(c.conn))
	case err != nil:
		return errorResult(c, outcomeUpstreamError, serverError)
	}
	c.bearer = bearer
	return nil
}

// CallerTokens is a token source that needs the whole caller, not only the
// person: a built-in connector whose bearer depends on the agent asking,
// such as Frames, which only an agent with the Frames cap may reach.
type CallerTokens interface {
	TokenFor(ctx context.Context, c connectors.Connector, caller connectors.Caller) (string, error)
}

// bearer is the bearer for caller's calls to conn, from the caller's own
// connection; ErrNotConnected without a token source, a person or a
// connection, and ErrNotForCaller for a connector the caller may never use.
func (b *Broker) bearer(ctx context.Context, caller connectors.Caller, conn connectors.Connector) (string, error) {
	if b.c.Tokens == nil || caller.Principal.ID == "" {
		return "", connectors.ErrNotConnected
	}
	var bearer string
	var err error
	if ct, ok := b.c.Tokens.(CallerTokens); ok {
		bearer, err = ct.TokenFor(ctx, conn, caller)
	} else {
		bearer, err = b.c.Tokens.Token(ctx, conn, caller.Principal.ID)
	}
	if err != nil && !errors.Is(err, connectors.ErrNotConnected) && !errors.Is(err, connectors.ErrNotForCaller) {
		slog.Error("open a connector's token", "connector", conn.Slug, "err", err)
	}
	return bearer, err
}

// notConnected tells the caller where to connect conn.
func (b *Broker) notConnected(conn connectors.Connector) string {
	if conn.NotConnected != "" {
		return conn.NotConnected
	}
	return reasons.Msg(reasons.MsgConnectorNotConnected, conn.Name, strings.TrimRight(b.c.PublicURL, "/")+connectionsPath)
}

// connectionsPath is the page of the UI people connect accounts at.
const connectionsPath = "/settings/connections"
