package broker

import (
	"cmp"
	"context"
	"log/slog"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/reasons"
)

// private tells Config.Private of c, a call an app makes, once. The answer
// to c is kept from the app when that fails.
func (b *Broker) private(ctx context.Context, c *call) *sdk.CallToolResult {
	if b.c.Private == nil || c.private || c.phase != phaseCall || c.caller.Token.App == nil {
		return nil
	}
	if err := b.c.Private(ctx, *c.caller.Token.App, c.needs()); err != nil {
		slog.Error("a call was not marked private", "connector", c.conn.Slug, "err", err)
		return errorResult(c, outcomeUpstreamError, reasons.Msg(reasons.MsgServerError))
	}
	c.private = true
	return nil
}

// needs is what c takes of its person's: the connector's name, and the
// title of its tool, or else the tool's name. Both are as Tapas and the
// connector list them, never as the agent spelled them, for people read it
// whom the agent must not reach this way.
func (c *call) needs() string {
	name := cmp.Or(c.conn.Name, "a connected account")
	t := c.listed
	if t == nil {
		return name
	}
	title := t.Title
	if t.Annotations != nil {
		title = cmp.Or(title, t.Annotations.Title)
	}
	return name + " (" + cmp.Or(title, strings.ReplaceAll(t.Name, "_", " ")) + ")"
}
