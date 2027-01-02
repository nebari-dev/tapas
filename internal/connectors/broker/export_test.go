package broker

import (
	"context"
	"encoding/json"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
)

// ProposeFor runs the propose step alone for caller's call of name in mode,
// to test it as a backstop no step list reaches for a job.
func ProposeFor(b *Broker, caller connectors.Caller, name string, mode connectors.ToolMode) *sdk.CallToolResult {
	return b.propose(context.Background(), &call{caller: caller, name: name, mode: mode})
}

// JobRuleUse is one rule of a proposal as ReadJobProposal returns it.
type JobRuleUse struct {
	Template string
	Params   json.RawMessage
}

// ReadJobProposal reads raw as the job-connectors action reads a proposal's
// job param, strictly, and returns its fields; ok is false when the action
// would refuse it.
func ReadJobProposal(raw string) (job json.RawMessage, calls []string, rules []JobRuleUse, ok bool) {
	prop, r := readJobProposal(raw)
	if r != nil {
		return nil, nil, nil, false
	}
	for _, u := range prop.Rules {
		rules = append(rules, JobRuleUse{Template: u.Template, Params: u.Params})
	}
	return prop.Job, prop.Calls, rules, true
}

// Offered is t as Tapas offers it to an agent of conn.
func Offered(conn connectors.Connector, t *sdk.Tool) *sdk.Tool {
	return offered(conn, connectors.Connection{}, t, nil)
}

// WithNow is a broker with b's settings and the clock now.
func WithNow(b *Broker, now func() time.Time) *Broker {
	c := b.c
	c.Now = now
	return New(c)
}
