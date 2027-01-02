package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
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

// withToken runs do with bearer, from the connection used. When the
// connector refuses it, a token source that can replace it is asked to, on
// that connection, and do runs once more with that connection's new one. It answers the bearer do last
// ran with and do's error, which is still client.ErrUnauthorized when the
// token could not be replaced or the new one was refused too; when
// replacing it failed, that error is joined to it, so the answer can say
// why.
func (b *Broker) withToken(ctx context.Context, caller connectors.Caller, conn connectors.Connector, bearer string, used connectors.Connection, do func(bearer string) error) (string, error) {
	err := do(bearer)
	if !errors.Is(err, client.ErrUnauthorized) {
		return bearer, err
	}
	var ierr error
	switch t := b.c.Tokens.(type) {
	case ConnectionTokens:
		ierr = t.InvalidateVia(ctx, conn, caller, used, bearer)
	case invalidator:
		ierr = t.Invalidate(ctx, conn, caller.Principal.ID, bearer)
	default:
		return bearer, err
	}
	if ierr != nil {
		return bearer, errors.Join(err, ierr)
	}
	fresh, now, terr := b.bearer(ctx, caller, conn, connectors.PickPinned(used.ID))
	if terr != nil || now.ID != used.ID {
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
	c.bearer, err = b.withToken(ctx, c.caller, c.conn, c.bearer, c.used, func(bearer string) error {
		c.sent = true
		res, err = b.c.Forwarder.CallTool(ctx, client.Target{URL: c.conn.URL, Approved: c.phase == phaseApply, Declined: c.atOnce, Asked: &asked, Header: c.used.Header}, bearer, c.tool, c.args)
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
		return named(c, masked(c, b.narrowed(ctx, c, res)))
	}
	c.outcome = outcomeOK
	if res.IsError {
		c.outcome = outcomeToolError
	}
	return named(c, masked(c, res))
}

// named is res, an answer through a shared connection, with whose account it
// is from said at the end, so an agent does not take it for its person's
// own. A job's answer is as the connector gave it: its script reads it.
func named(c *call, res *sdk.CallToolResult) *sdk.CallToolResult {
	if !c.used.Shared() || c.job != nil || res == nil || res.IsError {
		return res
	}
	out := *res
	out.Content = append(slices.Clone(res.Content), &sdk.TextContent{Text: reasons.Msg(reasons.MsgConnectorAnswerShared, c.conn.Name, c.used.Label())})
	return &out
}

// masked is res with the credential of the shared connection
// c went through masked (client.Mask) when c went through it: the connector may repeat it
// anywhere in an answer, and the answer goes to people the credential is
// not theirs. Every text the answer carries is masked, its items' and its
// own; an item that cannot be masked (binary content holding the
// credential, or one that no longer reads once masked) is left out, and an
// answer whose other parts cannot be is withheld. Any other answer is
// returned as it is.
func masked(c *call, res *sdk.CallToolResult) *sdk.CallToolResult {
	if !c.used.Shared() || res == nil {
		return res
	}
	content := make([]sdk.Content, 0, len(res.Content))
	for _, item := range res.Content {
		if item, ok := maskedItem(item, c.bearer); ok {
			content = append(content, item)
		}
	}
	rest := *res
	rest.Content = nil
	raw, err := json.Marshal(&rest)
	if text := client.Mask(string(raw), c.bearer); err != nil || text != string(raw) {
		rest = sdk.CallToolResult{}
		if err != nil || json.Unmarshal([]byte(text), &rest) != nil {
			return errorResult(c, outcomeUpstreamError, reasons.Msg(reasons.MsgConnectorAnswerWithheld))
		}
	}
	rest.Content = content
	return &rest
}

// maskedItem is item with cred masked in all its text, and false when that
// cannot be done.
func maskedItem(item sdk.Content, cred string) (sdk.Content, bool) {
	var data []byte
	switch x := item.(type) {
	case *sdk.ImageContent:
		data = x.Data
	case *sdk.AudioContent:
		data = x.Data
	case *sdk.EmbeddedResource:
		if x.Resource != nil {
			data = x.Resource.Blob
		}
	}
	if bytes.Contains(data, []byte(cred)) {
		return nil, false
	}
	raw, err := json.Marshal(item)
	if err != nil {
		return nil, false
	}
	text := client.Mask(string(raw), cred)
	if text == string(raw) {
		return item, true
	}
	var one sdk.CallToolResult
	if json.Unmarshal([]byte(`{"content":[`+text+`]}`), &one) != nil || len(one.Content) != 1 {
		return nil, false
	}
	return one.Content[0], true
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
