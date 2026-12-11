package broker

import (
	"context"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
)

// ProposeFor runs the propose step alone for caller's call of name in mode,
// to test it as a backstop no step list reaches for a job.
func ProposeFor(b *Broker, caller connectors.Caller, name string, mode connectors.ToolMode) *sdk.CallToolResult {
	return b.propose(context.Background(), &call{caller: caller, name: name, mode: mode})
}
