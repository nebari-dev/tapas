package broker

import (
	"context"
	"errors"
	"sync/atomic"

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

// withToken runs do with bearer. When the connector refuses it, a token
// source that can replace it is asked to, and do runs once more with the
// new one. It answers the bearer do last ran with and do's error, which is
// still client.ErrUnauthorized when the token could not be replaced or the
// new one was refused too; when replacing it failed, that error is joined
// to it, so the answer can say why.
func (b *Broker) withToken(ctx context.Context, caller connectors.Caller, conn connectors.Connector, bearer string, do func(bearer string) error) (string, error) {
	err := do(bearer)
	inv, ok := b.c.Tokens.(invalidator)
	if !ok || !errors.Is(err, client.ErrUnauthorized) {
		return bearer, err
	}
	if ierr := inv.Invalidate(ctx, conn, caller.Principal.ID, bearer); ierr != nil {
		return bearer, errors.Join(err, ierr)
	}
	fresh, terr := b.bearer(ctx, caller, conn)
	if terr != nil {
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
	var asked atomic.Pointer[string]
	c.bearer, err = b.withToken(ctx, c.caller, c.conn, c.bearer, func(bearer string) error {
		c.sent = true
		res, err = b.c.Forwarder.CallTool(ctx, client.Target{URL: c.conn.URL, Approved: c.phase == phaseApply, Declined: c.atOnce, Asked: &asked}, bearer, c.tool, c.args)
		return err
	})
	// Before err: a server may answer the declined form with one.
	if q := asked.Load(); q != nil {
		return errorResult(c, outcomeToolError, c.conn.Name+" asked something that your approval does not answer, so it was left unanswered. Check "+
			c.conn.Name+", and make the change there if it was not made. It asked: "+*q)
	}
	if err != nil && c.writes() {
		return b.mayHaveActed(c, err)
	}
	if err != nil {
		return b.failed(c, err)
	}
	if narrowable(c) && restricted(res) {
		return b.narrowed(ctx, c, res)
	}
	c.outcome = outcomeOK
	if res.IsError {
		c.outcome = outcomeToolError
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

// writes is whether c, being forwarded, may change something: an approved
// call, one made at once, or a job's listed write.
func (c *call) writes() bool {
	return c.phase == phaseApply || c.atOnce != nil || c.job != nil && c.job.listed.Mode == string(connectors.ToolWrite)
}

// panicked is the end of a call whose handling panicked. A change the
// connector was sent may have been made, so nobody is told to try again.
func (b *Broker) panicked(c *call) *sdk.CallToolResult {
	if c.sent && c.writes() {
		return errorResult(c, outcomeUpstreamError, "Something went wrong on our side"+checkFirst(c))
	}
	return errorResult(c, outcomeUpstreamError, serverError)
}

// checkFirst ends the sentence that says why c's change may have been made.
func checkFirst(c *call) string {
	return ", so the change may have been made. Check " + c.conn.Name + " before you ask for it again."
}

// mayHaveActed is the end of an approved call, or one made at once, the connector received but
// whose answer took too long or was too large: it may have made the
// change, and a second approval could make it twice, so the person is told
// to check first. A job's listed write is answered the same way: its
// script may otherwise retry it. Other errors are answered by failed.
func (b *Broker) mayHaveActed(c *call, err error) *sdk.CallToolResult {
	switch {
	case errors.Is(err, client.ErrTimeout):
		return errorResult(c, outcomeOf(err), "The connector did not answer in time"+checkFirst(c))
	case errors.Is(err, client.ErrTooLarge):
		return errorResult(c, outcomeOf(err), "The connector's answer was too large to read"+checkFirst(c))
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
