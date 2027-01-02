package broker

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
)

// A page of Tapas's own, such as Home, may read a connector for the person
// whose browser shows it (nebari-dev/tapas#296). The browser has no Tapas
// token, so identify does not admit it as an agent's caller; Read runs the
// steps of an agent's read instead, as the person: authorize, their own
// connection (Caller.OwnOnly: whatever account they chose for their agents,
// a page shows them their own), the admin's tool modes, the policy, narrowing and the audit
// row. Only a tool the admin set to read is called, and a policy that
// wants the read approved refuses it, since nobody is there to approve a
// page loading.

// PageClient is the client a page's reads are audited with.
const PageClient = "tapas-page"

// ReadOutcome is how a page's read ended.
type ReadOutcome string

const (
	// ReadOK: the connector answered; Result is its answer, a tool error
	// included.
	ReadOK ReadOutcome = "ok"
	// ReadNotConnected: the person has no usable connection to it.
	ReadNotConnected ReadOutcome = "not_connected"
	// ReadDenied: the connector policy refused it, or wanted it approved. A
	// policy that could not answer is ReadFailed.
	ReadDenied ReadOutcome = "denied"
	// ReadUnavailable: no such connector or tool for this person, a tool
	// that is not a read, or a caller with a token.
	ReadUnavailable ReadOutcome = "unavailable"
	// ReadFailed: the connector, or Tapas, failed.
	ReadFailed ReadOutcome = "failed"
)

// Window is a span of a listing's range, [Start, End).
type Window struct{ Start, End time.Time }

// PageRead is what a page's read answered: Result is the answer, as an
// agent's call would get it, and Withheld and Unasked the windows of a
// narrowed listing left out (narrow.go).
type PageRead struct {
	Result            *sdk.CallToolResult
	Outcome           ReadOutcome
	Withheld, Unasked []Window
}

// Read calls the read tool name (slug__tool) with args for caller, the
// person in their browser: a caller with a token is refused, as an agent
// reads through /mcp. The call is audited as an agent's read is.
func (b *Broker) Read(ctx context.Context, caller connectors.Caller, name string, args json.RawMessage) PageRead {
	caller.OwnOnly = true
	c := &call{caller: caller, name: name, args: args, started: b.c.Now(), phase: phasePage}
	ctx, end := b.startSpan(ctx, c)
	defer func() { end(c.spanEnd()) }()
	res := b.record(ctx, c, b.run(ctx, c))
	r := PageRead{Result: res, Withheld: c.withheld, Unasked: c.unasked}
	switch {
	case c.outcome == outcomeOK || c.outcome == outcomeToolError:
		r.Outcome = ReadOK
	case c.outcome == outcomeNotConnected:
		r.Outcome = ReadNotConnected
	case c.outcome == outcomeDeniedPolicy && c.policyFailed:
		// The policy could not answer (none configured, an error, no known
		// effect): the read is refused, but that is Tapas failing, not a
		// decision.
		r.Outcome = ReadFailed
	case c.outcome == outcomeDeniedPolicy:
		r.Outcome = ReadDenied
	case strings.HasPrefix(c.outcome, deniedPrefix):
		r.Outcome = ReadUnavailable
	default:
		r.Outcome = ReadFailed
	}
	if res.IsError && r.Outcome == ReadOK && c.outcome == outcomeOK {
		// The row could not be written: the answer was withheld.
		r.Outcome = ReadFailed
	}
	return r
}

// readsOnly refuses, for a page's read or a look, any tool that is not a
// read. It runs after resolve, which takes the mode.
func (b *Broker) readsOnly(_ context.Context, c *call) *sdk.CallToolResult {
	if c.mode != connectors.ToolRead {
		return noSuchTool(c, outcomeDeniedAuthz)
	}
	return nil
}

// CatalogConnectors are the enabled connectors made from the catalogue
// entry catalogID that caller may use, by short name.
func (b *Broker) CatalogConnectors(ctx context.Context, caller connectors.Caller, catalogID string) ([]connectors.Connector, error) {
	all, err := b.c.Connectors.ListEnabled(ctx)
	if err != nil {
		return nil, err
	}
	var out []connectors.Connector
	for _, conn := range all {
		if conn.CatalogID == catalogID && allowed(caller, conn) {
			out = append(out, conn)
		}
	}
	slices.SortFunc(out, func(a, b connectors.Connector) int { return strings.Compare(a.Slug, b.Slug) })
	return out, nil
}
