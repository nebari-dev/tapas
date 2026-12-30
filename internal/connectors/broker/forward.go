package broker

import (
	"context"
	"encoding/json"
	"errors"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/reasons"
)

// invalidator is a token source that can replace a token a connector
// refused (the vault).
type invalidator interface {
	Invalidate(ctx context.Context, c connectors.Connector, subject, refused string) error
}

// withToken runs do with bearer, from the connection via names. When the
// connector refuses it, a token source that can replace it is asked to, on
// that connection, and do runs once more with the new one, only while the
// caller's calls still use that connection. It answers the bearer do last
// ran with and do's error, which is still client.ErrUnauthorized when the
// token could not be replaced or the new one was refused too; when
// replacing it failed, that error is joined to it, so the answer can say
// why.
func (b *Broker) withToken(ctx context.Context, caller connectors.Caller, conn connectors.Connector, bearer string, via connectors.Via, do func(bearer string) error) (string, error) {
	err := do(bearer)
	if !errors.Is(err, client.ErrUnauthorized) {
		return bearer, err
	}
	var ierr error
	switch t := b.c.Tokens.(type) {
	case ConnectionTokens:
		ierr = t.InvalidateVia(ctx, conn, caller, via, bearer)
	case invalidator:
		ierr = t.Invalidate(ctx, conn, caller.Principal.ID, bearer)
	default:
		return bearer, err
	}
	if ierr != nil {
		return bearer, errors.Join(err, ierr)
	}
	fresh, now, terr := b.bearer(ctx, caller, conn)
	if terr != nil || now != via {
		return bearer, err
	}
	return fresh, do(fresh)
}

// forward calls the connector's tool with the arguments unchanged and
// answers its result as it came (the client caps its size). A refused
// token is replaced once (withToken). A Google Calendar listing a policy
// refused is asked again in parts (narrowed).
func (b *Broker) forward(ctx context.Context, c *call) *sdk.CallToolResult {
	var res *sdk.CallToolResult
	var err error
	c.bearer, err = b.withToken(ctx, c.caller, c.conn, c.bearer, c.via, func(bearer string) error {
		res, err = b.c.Forwarder.CallTool(ctx, client.Target{URL: c.conn.URL, Approved: c.phase == phaseApply, Declined: c.atOnce, Header: c.via.Header}, bearer, c.tool, c.args)
		return err
	})
	if err != nil && (c.phase == phaseApply || c.atOnce != nil || c.job != nil && c.job.listed.Mode == string(connectors.ToolWrite)) {
		return b.mayHaveActed(c, err)
	}
	if err != nil {
		return b.failed(c, err)
	}
	if narrowable(c) && restricted(res) {
		return masked(c, b.narrowed(ctx, c, res))
	}
	c.outcome = outcomeOK
	if res.IsError {
		c.outcome = outcomeToolError
	}
	return masked(c, res)
}

// masked is res with the credential of the connector's shared connection
// masked (client.Mask) when c went through it: the connector may repeat it
// in an answer, and the answer goes to people the credential is not theirs.
// Any other answer is returned as it is.
func masked(c *call, res *sdk.CallToolResult) *sdk.CallToolResult {
	if !c.via.Shared || res == nil {
		return res
	}
	for _, content := range res.Content {
		if t, ok := content.(*sdk.TextContent); ok {
			t.Text = client.Mask(t.Text, c.bearer)
		}
	}
	if res.StructuredContent != nil {
		raw, err := json.Marshal(res.StructuredContent)
		if text := client.Mask(string(raw), c.bearer); err != nil || text != string(raw) {
			var v any
			if err != nil || json.Unmarshal([]byte(text), &v) != nil {
				v = nil // what cannot be masked is not passed on
			}
			res.StructuredContent = v
		}
	}
	return res
}

// failed ends c with what err from the connector means: why the
// connection does not work (lapsed; a refusal for a job's call) when it
// refused the token, else its class.
func (b *Broker) failed(c *call, err error) *sdk.CallToolResult {
	if errors.Is(err, client.ErrUnauthorized) {
		return b.lapsed(c, err)
	}
	return errorResult(c, outcomeOf(err), upstreamText(err))
}

// mayHaveActed is the end of an approved call, or one made at once, the connector received but
// whose answer took too long or was too large: it may have made the
// change, and a second approval could make it twice, so the person is told
// to check first. A job's listed write is answered the same way: its
// script may otherwise retry it. Other errors are answered by failed.
func (b *Broker) mayHaveActed(c *call, err error) *sdk.CallToolResult {
	check := ", so the change may have been made. Check " + c.conn.Name + " before you ask for it again."
	switch {
	case errors.Is(err, client.ErrTimeout):
		return errorResult(c, outcomeOf(err), "The connector did not answer in time"+check)
	case errors.Is(err, client.ErrTooLarge):
		return errorResult(c, outcomeOf(err), "The connector's answer was too large to read"+check)
	}
	return b.failed(c, err)
}

// serverError is the answer when Tapas itself failed.
var serverError = reasons.Msg(reasons.MsgServerError)

// outcomeOf is the audit outcome of a client error.
func outcomeOf(err error) string {
	if errors.Is(err, client.ErrTimeout) {
		return outcomeTimeout
	}
	return outcomeUpstreamError
}

// upstreamText tells the agent what went wrong reaching a connector, by
// class only: the connector's own words are not passed on.
func upstreamText(err error) string {
	switch {
	case errors.Is(err, client.ErrTimeout):
		return "The connector did not answer in time."
	case errors.Is(err, client.ErrTooLarge):
		return reasons.Msg(reasons.MsgToolAnswerTooLarge, client.MaxResult>>20)
	}
	return "The connector could not be reached or failed. Try again later."
}
