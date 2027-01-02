//go:build !local

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/httpx"
	"github.com/nebari-dev/javo/internal/reasons"
)

// FramesConnectorSlug is the built-in Frames connector's short name: its
// tools are frames__list_frames, frames__get_frame, frames__create_frame and
// frames__update_frame on /mcp, and a
// connector policy rule matches it as input.where.connector == "frames".
const FramesConnectorSlug = "frames"

// framesConnectorID is the built-in connector's id. A plan records it, and
// applying the plan checks it again, so it must never change.
const framesConnectorID = connectors.FramesConnectorID

// framesConnector is Frames as a connector of the broker, from the frames
// section: the one way agents reach Frames. Its reads run at once; each
// write becomes a plan the person approves in the browser. Every call is
// checked against the connector policy.
func framesConnector(f config.FramesCfg) (connectors.Connector, bool) {
	endpoint, err := url.JoinPath(f.URL, "mcp")
	if err != nil || f.URL == "" {
		return connectors.Connector{}, false
	}
	return connectors.Connector{
		ID: framesConnectorID, Slug: FramesConnectorSlug, Name: "Frames", URL: endpoint,
		Enabled: true, AllowedGroups: []string{"*"}, Rev: "1",
		NotConnected: reasons.Msg(reasons.MsgFramesSignInAgain),
		ToolModes: map[string]connectors.ToolMode{
			"list_frames":  connectors.ToolRead,
			"get_frame":    connectors.ToolRead,
			"create_frame": connectors.ToolWrite,
			"update_frame": connectors.ToolWrite,
		},
	}, true
}

// withFrames is the connector registry with the built-in Frames connector
// first. A connector an admin added with the short name frames is hidden:
// the built-in one takes its name.
type withFrames struct {
	base   broker.Connectors
	frames connectors.Connector
}

func (w withFrames) ListEnabled(ctx context.Context) ([]connectors.Connector, error) {
	conns, err := w.base.ListEnabled(ctx)
	if err != nil {
		return nil, err
	}
	out := []connectors.Connector{w.frames}
	for _, c := range conns {
		if c.Slug == FramesConnectorSlug {
			slog.Warn("a connector named frames is hidden by the built-in Frames connector", "connector_id", c.ID)
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

func (w withFrames) BySlug(ctx context.Context, slug string) (connectors.Connector, error) {
	if slug == FramesConnectorSlug {
		return w.frames, nil
	}
	return w.base.BySlug(ctx, slug)
}

// framesTokens gives the built-in Frames connector the person's Frames token
// from the agent token broker, through the caller's ServiceToken, and every
// other connector its bearer from base (the vault).
//
// An agent gets the token only when its app has the Frames cap. A browser
// session gets it in two places, with no app token: as a plan is applied,
// since the person approved the exact call and the agent that proposed it
// was checked when it was planned; and as Knowledge reads Frames for the
// person (the broker's page read, read tools only), with a token of scope
// read (authn.PageRequest).
//
// Its refusals are of three kinds, so the agent is told to have the person
// sign in only when that helps:
//   - connectors.ErrNotForCaller, answered as an unknown tool: a caller who
//     may never use Frames (a personal token, an agent without the Frames
//     cap, a token below the service's minimum scope);
//   - connectors.ErrNotConnected, answered with MsgFramesSignInAgain: the
//     person has no usable stored agent token;
//   - any other error, answered as a failure of Tapas and logged.
type framesTokens struct {
	base    connectors.TokenSource
	service string
}

var (
	_ broker.CallerTokens     = framesTokens{}
	_ broker.ConnectionTokens = framesTokens{}
)

func (t framesTokens) Token(ctx context.Context, c connectors.Connector, subject string) (string, error) {
	if c.Slug == FramesConnectorSlug {
		return "", connectors.ErrNotForCaller // needs the caller (TokenFor)
	}
	if t.base == nil {
		return "", connectors.ErrNotConnected
	}
	return t.base.Token(ctx, c, subject)
}

func (t framesTokens) TokenFor(ctx context.Context, c connectors.Connector, caller connectors.Caller) (string, error) {
	if c.Slug != FramesConnectorSlug {
		return t.Token(ctx, c, caller.Principal.ID)
	}
	agent := caller.Token.ID != ""
	if caller.ServiceToken == nil || agent && (!caller.Frames || caller.Token.App == nil || caller.Token.Job != "") {
		return "", connectors.ErrNotForCaller
	}
	tok, err := caller.ServiceToken(ctx, t.service)
	switch {
	case err == nil:
		return tok, nil
	case errors.Is(err, agenttoken.ErrSignInAgain):
		return "", errors.Join(connectors.ErrNotConnected, err)
	case errors.Is(err, agenttoken.ErrScopeTooLow), errors.Is(err, authn.ErrNoAgent), errors.Is(err, authn.ErrNoSession):
		return "", errors.Join(connectors.ErrNotForCaller, err)
	}
	return "", err
}

// Invalidate passes a refused token of another connector to base, so the
// vault can replace it. A refused Frames token is not replaced: the broker
// answers that the person is not connected.
func (t framesTokens) Invalidate(ctx context.Context, c connectors.Connector, subject, refused string) error {
	inv, ok := t.base.(interface {
		Invalidate(context.Context, connectors.Connector, string, string) error
	})
	if c.Slug == FramesConnectorSlug || !ok {
		return errors.New("gateway: the token cannot be replaced")
	}
	return inv.Invalidate(ctx, c, subject, refused)
}

// TokenVia is Frames' token for the caller, as TokenFor gives it, and every
// other connector's bearer from base with the connection it came from. Frames
// has no shared connection, so a pick of one is none.
func (t framesTokens) TokenVia(ctx context.Context, c connectors.Connector, caller connectors.Caller, pick connectors.Pick) (string, connectors.Connection, error) {
	if base, ok := t.base.(broker.ConnectionTokens); ok && c.Slug != FramesConnectorSlug {
		return base.TokenVia(ctx, c, caller, pick)
	}
	if id, _ := pick.Pinned(); id != "" {
		return "", connectors.Connection{}, connectors.ErrSharedGone
	}
	tok, err := t.TokenFor(ctx, c, caller)
	return tok, connectors.Connection{}, err
}

// InvalidateVia passes a refused token of another connector to base, on the
// connection it came from. A refused Frames token is not replaced.
func (t framesTokens) InvalidateVia(ctx context.Context, c connectors.Connector, caller connectors.Caller, used connectors.Connection, refused string) error {
	if base, ok := t.base.(broker.ConnectionTokens); ok && c.Slug != FramesConnectorSlug {
		return base.InvalidateVia(ctx, c, caller, used, refused)
	}
	return t.Invalidate(ctx, c, caller.Principal.ID, refused)
}

// framesForwarder sends the built-in Frames connector's calls through
// frames, a client that may reach Frames' own host even when it is inside
// the cluster, and every other connector's through base, which reaches
// public addresses only.
type framesForwarder struct {
	base, frames client.Forwarder
	url          string
}

func (f framesForwarder) pick(t client.Target) client.Forwarder {
	if t.URL == f.url {
		return f.frames
	}
	return f.base
}

func (f framesForwarder) ListTools(ctx context.Context, t client.Target, bearer string) ([]*sdk.Tool, error) {
	tools, err := f.pick(t).ListTools(ctx, t, bearer)
	return tools, f.refused(t, err)
}

func (f framesForwarder) CallTool(ctx context.Context, t client.Target, bearer, name string, args json.RawMessage) (*sdk.CallToolResult, error) {
	res, err := f.pick(t).CallTool(ctx, t, bearer, name, args)
	return res, f.refused(t, err)
}

// CallTools is client.SessionForwarder's, so a connector's many calls of
// one tool still share a session behind this forwarder.
func (f framesForwarder) CallTools(ctx context.Context, t client.Target, bearer, name string, do func(client.CallFunc) error) error {
	return f.refused(t, client.Calls(ctx, f.pick(t), t, bearer, name, do))
}

// refused turns Frames refusing the token Tapas minted into a failure of
// the connector, and logs it. The person connects nothing for Frames, so
// signing in again would not help: the usual cause is the audience or scope
// of Frames' entry in agentTokens.services. Any other connector's error is
// returned as it is.
func (f framesForwarder) refused(t client.Target, err error) error {
	if t.URL != f.url || !errors.Is(err, client.ErrUnauthorized) {
		return err
	}
	slog.Warn("frames.token_refused", "connector", FramesConnectorSlug)
	return fmt.Errorf("%w: Frames refused the token", client.ErrUpstream)
}

// framesClient reaches Frames at fc.URL: public addresses, and Frames' host
// over plain http or at a private address.
func framesClient(fc connectors.Connector, timeout time.Duration) client.Forwarder {
	g := httpx.Guard{PublicOnly: true}
	if u, err := url.Parse(fc.URL); err == nil {
		g.Internal = []string{u.Hostname()}
	}
	return &client.Client{HTTP: g.Client(), CallTimeout: timeout, ListTimeout: timeout}
}
