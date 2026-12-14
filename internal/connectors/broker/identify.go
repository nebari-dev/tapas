package broker

import (
	"context"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/reasons"
)

// identify refuses a caller whose token may not use connectors (D15) and
// splits the tool's name (named). A job's connectors token is admitted
// here, by MayUseConnectors; whether it may make this call is for grantRun
// and grantPin to decide. An approved plan is applied by its owner in the
// browser, so it has no token to check: the one that proposed it was
// checked then. A page's read (page.go) is the person in their browser
// too, and is refused when it carries a token.
func (b *Broker) identify(_ context.Context, c *call) *sdk.CallToolResult {
	c.named()
	if c.phase == phasePage && c.caller.Token.ID != "" {
		// A page reads for the person in their browser; a token's caller
		// is an agent, which reads through /mcp.
		return noSuchTool(c, outcomeDeniedToken)
	}
	if c.phase != phaseApply && c.phase != phasePage && !c.caller.MayUseConnectors() {
		msg := reasons.MsgConnectorNotForAppTokens
		if c.caller.Token.ID == "" {
			msg = reasons.MsgConnectorForAgents // a browser session
		}
		return errorResult(c, outcomeDeniedToken, reasons.Msg(msg))
	}
	if c.tool == "" {
		return noSuchTool(c, outcomeDeniedAuthz)
	}
	return nil
}

// noSuchTool is the one answer for an unknown connector or tool and for one
// the caller may not use, so a caller cannot tell them apart. A job's call
// whose run grantRun confirmed is refused naming its tool instead, as the
// run's refusal is read by the owner; the tool is on the job's approved
// list, so naming it tells the job nothing new.
func noSuchTool(c *call, outcome string) *sdk.CallToolResult {
	if c.job != nil {
		return errorResult(c, outcome, reasons.Msg(reasons.MsgJobCallToolUnavailable, c.name))
	}
	return errorResult(c, outcome, reasons.Msg(reasons.MsgConnectorToolNotFound))
}

// named splits c's tool name into its connector's slug and the tool, so
// the audit row names them whichever step answers, grantRun included. A
// name longer than any Tapas offers, or one not spelled as a connector's
// tool, is unknown and leaves both empty, so the audit row never holds an
// overlong or malformed name an agent made up.
func (c *call) named() {
	slug, tool, ok := connectors.SplitTool(c.name)
	if ok && len(c.name) <= connectors.MaxToolName {
		c.conn.Slug, c.tool = slug, tool
	}
}
