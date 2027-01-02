package connectors

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// SignIn runs sign-ins at connectors' vendors (package oauth).
type SignIn interface {
	// Start returns the vendor's address to send person to, for their own
	// connection.
	Start(ctx context.Context, actor model.Actor, c connectors.Connector, person string) (string, error)
	// StartShared returns the vendor's address to send admin to, for a
	// shared connection to c as what says; the grant Complete gives has it in
	// Shared.
	StartShared(ctx context.Context, actor model.Actor, c connectors.Connector, admin string, what store.SharedSignIn) (string, error)
	// Complete finishes person's sign-in with what the vendor sent back.
	Complete(ctx context.Context, person, slug, state, code, iss string) (vault.Grant, error)
}

// ToolLister lists a connector's tools at its MCP server with bearer, of the
// connection used.
type ToolLister interface {
	ListTools(ctx context.Context, c connectors.Connector, bearer string, used connectors.Connection) ([]connectors.Tool, error)
}

// ConnectionsPath is the page of the UI people connect accounts at.
const ConnectionsPath = "/settings/connections"

// MyTool is one of a connector's tools as an agent sees it on /mcp.
type MyTool struct {
	Name string `json:"name" doc:"The tool's name on Tapas's MCP endpoint: slug__tool"`
	Mode string `json:"mode" enum:"read,write" doc:"read runs at once; write is proposed for you to approve"`
}

// MyConnector is a connector the caller may use, and whether they are
// connected to it.
type MyConnector struct {
	ID          string     `json:"id"`
	Slug        string     `json:"slug"`
	CatalogID   string     `json:"catalogId" doc:"The catalogue entry it was made from, for its vendor's logo; empty for a custom one"`
	Name        string     `json:"name"`
	Connected   bool       `json:"connected" doc:"You connected your account"`
	Status      string     `json:"status,omitempty" enum:"active,needs_reauth" doc:"needs_reauth: the vendor no longer accepts it; connect again"`
	ConnectedAt *time.Time `json:"connectedAt,omitempty"`
	State       string     `json:"state" enum:"not_connected,connected,needs_reconnect,settings_changed,unavailable" doc:"What the vendor last answered. connected: the last use or refresh worked. needs_reconnect: the vendor refused your grant; connect again. settings_changed: the connection was made with client settings the vendor no longer takes; connect again. unavailable: the vendor did not answer the last refresh; it may pass"`
	StateSince  *time.Time `json:"stateSince,omitempty" doc:"When the state began: when you connected, or when the problem was last seen"`
	ConnectURL  string     `json:"connectUrl" doc:"The page to connect it at"`
	Tools       []MyTool   `json:"tools" doc:"Its tools, from the last snapshot an admin took"`
	Shared      []MyShared `json:"shared" doc:"The shared accounts open to you: accounts an admin connected, which are not yours. Everyone one is open to sees what it can see"`
	Using       string     `json:"using" doc:"The id of the shared account your agents' calls use, as you chose; empty: your own. One that is not in shared is gone or no longer open to you, and calls stop until you choose again"`
}

type myListOutput struct {
	Body struct {
		Items []MyConnector `json:"items"`
	}
}

// AuthorizeURL is where to send the browser to sign in at the vendor.
type AuthorizeURL struct {
	AuthorizeURL string `json:"authorizeUrl" doc:"The vendor's sign-in page; it sends the browser back to the redirect address"`
}

type authorizeOutput struct{ Body AuthorizeURL }

// CompleteInput is what the vendor sent the browser back with.
type CompleteInput struct {
	Slug  string `json:"slug" minLength:"2" maxLength:"31" doc:"The connector whose callback page the vendor sent the browser back to (the last part of its path)"`
	State string `json:"state" minLength:"1" maxLength:"256"`
	Code  string `json:"code" minLength:"1" maxLength:"4096"`
	Iss   string `json:"iss,omitempty" maxLength:"2048" doc:"The issuer the vendor named (RFC 9207), when it sent one"`
}

type completeInput struct{ Body CompleteInput }

type completeOutput struct {
	Body struct {
		Connector MyConnector `json:"connector"`
		Shared    bool        `json:"shared,omitempty" doc:"The sign-in was an admin's, for a shared account"`
	}
}

// on reports whether connecting accounts works: connectors are on and this
// build has the vault and the sign-in.
func (a *API) on() bool { return a.Registry != nil && a.Vault != nil && a.SignIn != nil }

// registerMember adds the routes people connect their own accounts with.
func (a *API) registerMember(api huma.API) {
	tag := []string{"connectors"}
	huma.Register(api, huma.Operation{
		OperationID: "listConnectors", Method: http.MethodGet, Path: "/api/connectors",
		Summary:     "Connectors you may use, and whether you connected them",
		Description: "Each connector's tools are offered on /mcp as slug__tool once connected. Connect at connectUrl, in the browser.",
		Tags:        tag, Errors: []int{http.StatusUnauthorized, http.StatusConflict},
	}, func(ctx context.Context, _ *struct{}) (*myListOutput, error) {
		if a.Registry == nil || a.Vault == nil {
			return nil, off()
		}
		u := authn.User(ctx)
		all, err := a.Registry.ListEnabled(ctx)
		if err != nil {
			return nil, problem.Internal("list connectors", err)
		}
		mine, err := a.Vault.ForSubject(ctx, u.ID)
		if err != nil {
			return nil, problem.Internal("list connections", err)
		}
		out := &myListOutput{}
		out.Body.Items = []MyConnector{}
		for _, c := range all {
			if !a.mayUse(u, c) {
				continue
			}
			conn, ok := find(mine, c.ID)
			v, err := a.myView(ctx, u, c, conn, ok)
			if err != nil {
				return nil, err
			}
			out.Body.Items = append(out.Body.Items, v)
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "connectConnector", Method: http.MethodPost, Path: "/api/connectors/{id}/connect",
		Summary:     "Start connecting your account to a connector (browser session only)",
		Description: "Answers the vendor's sign-in address. The vendor sends the browser back to " + connectors.RedirectPath + "/{slug}, which finishes with POST /api/connectors/oauth/complete.",
		Tags:        tag, Security: authn.SessionOnly,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusBadGateway},
	}, func(ctx context.Context, in *idInput) (*authorizeOutput, error) {
		if !a.on() {
			return nil, off()
		}
		if err := authn.NoTokens(ctx); err != nil {
			return nil, err
		}
		u := authn.User(ctx)
		c, err := a.Registry.Get(ctx, in.ID)
		if err != nil || !a.mayUse(u, c) {
			return nil, notFound(err)
		}
		return a.start(ctx, c, u.ID)
	})

	huma.Register(api, huma.Operation{
		OperationID: "completeConnectorSignIn", Method: http.MethodPost, Path: "/api/connectors/oauth/complete",
		Summary:     "Finish connecting an account (browser session only)",
		Description: "Called by the page at " + connectors.RedirectPath + "/{slug} with what the vendor sent back and that slug. A sign-in can be finished once, within 10 minutes, by the person who started it, and only from the page of the connector it was started for.",
		Tags:        tag, Security: authn.SessionOnly,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusBadGateway},
	}, func(ctx context.Context, in *completeInput) (*completeOutput, error) {
		if !a.on() {
			return nil, off()
		}
		if err := authn.NoTokens(ctx); err != nil {
			return nil, err
		}
		u := authn.User(ctx)
		g, err := a.SignIn.Complete(ctx, u.ID, in.Body.Slug, in.Body.State, in.Body.Code, in.Body.Iss)
		if err != nil {
			return nil, signInFailed(err)
		}
		if g.Shared != nil {
			return a.completeShared(ctx, u, g)
		}
		// Who may connect is checked again, on the connector as it is now:
		// it may have changed since the sign-in started, or during the
		// exchange. Tokens that are not kept are forgotten, not revoked: that
		// could end connections of the same account that work.
		if now, err := a.Registry.Get(ctx, g.Connector.ID); err != nil || !a.mayUse(u, now) {
			discarded(g)
			return nil, notFound(err)
		}
		if err := a.Vault.Put(ctx, authn.Actor(ctx), g.Connector, u.ID, g.Tokens); errors.Is(err, store.ErrConflict) {
			// An admin changed the connector's address, endpoints or client
			// during the exchange: the tokens belong to its old
			// configuration and are not kept.
			discarded(g)
			return nil, signInFailed(connectors.ErrSignInExpired)
		} else if err != nil {
			return nil, problem.Internal("store a connection", err)
		}
		return a.mine(ctx, g.Connector, u)
	})

	huma.Register(api, huma.Operation{
		OperationID: "checkConnection", Method: http.MethodPost, Path: "/api/connectors/{id}/check",
		Summary:     "Check your connection to a connector with its vendor now",
		Description: "Tries a token refresh at the vendor now and answers the connection's state as it left it. Once per connection every 30 seconds (429 otherwise).",
		Tags:        tag,
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests},
	}, func(ctx context.Context, in *idInput) (*completeOutput, error) {
		if !a.on() {
			return nil, off()
		}
		u := authn.User(ctx)
		c, err := a.Registry.Get(ctx, in.ID)
		if err != nil || !a.mayUse(u, c) {
			return nil, notFound(err)
		}
		switch err := a.Vault.Check(ctx, c, u.ID); {
		case errors.Is(err, connectors.ErrNotConnected):
			return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgConnectorNotConnected, c.Name, a.connectURL()))
		case errors.Is(err, vault.ErrCheckTooSoon):
			return nil, problem.New(http.StatusTooManyRequests, reasons.Msg(reasons.MsgConnectorCheckTooSoon))
		case err != nil:
			return nil, problem.Internal("check a connection", err)
		}
		return a.mine(ctx, c, u)
	})

	huma.Register(api, huma.Operation{
		OperationID: "disconnectConnector", Method: http.MethodDelete, Path: "/api/connectors/{id}/connection",
		Summary:     "Disconnect your account from a connector (browser session only)",
		Description: "Revokes the tokens at the vendor when it allows it and no other connection would end with them, and deletes them whatever it answered. Says how the access at the vendor ended.",
		Tags:        tag, Security: authn.SessionOnly,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict},
	}, func(ctx context.Context, in *idInput) (*endedOutput, error) {
		if !a.on() {
			return nil, off()
		}
		if err := authn.NoTokens(ctx); err != nil {
			return nil, err
		}
		// Anyone may drop their own connection, even when no longer allowed
		// to use the connector; someone without one who may not use it
		// learns nothing of it.
		u := authn.User(ctx)
		c, err := a.Registry.Get(ctx, in.ID)
		if err != nil {
			return nil, notFound(err)
		}
		out, err := a.disconnect(ctx, c, u.ID)
		if err != nil && !a.mayUse(u, c) {
			return nil, notFound(nil)
		}
		return out, err
	})
}

// registerRefresh adds the platform admins' route that takes a new
// snapshot of a connector's tools.
func (a *API) registerRefresh(api huma.API, base string) {
	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminRefreshConnectorTools", Method: http.MethodPost, Path: base + "/{id}/tools/refresh",
		Summary:     "Take a new snapshot of a connector's tools (platform admins, browser session only)",
		Description: "Lists the tools at the connector's MCP server with your own connection to it, or, without one, a shared account.",
		Errors:      []int{http.StatusNotFound, http.StatusConflict, http.StatusBadGateway},
		Security:    authn.SessionOnly,
	}, func(ctx context.Context, in *idInput) (*connectorOutput, error) {
		if !a.on() || a.Tools == nil {
			return nil, off()
		}
		if err := authn.NoTokens(ctx); err != nil {
			return nil, err
		}
		c, err := a.Registry.Get(ctx, in.ID)
		if err != nil {
			return nil, failed("read the connector", err, "")
		}
		bearer, used, err := a.snapshotToken(ctx, c, authn.User(ctx).ID)
		if errors.Is(err, connectors.ErrNotConnected) {
			return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgConnectorNotConnected, c.Name, a.connectURL()))
		}
		if err != nil {
			return nil, problem.Internal("open a connection", err)
		}
		tools, err := a.Tools.ListTools(ctx, c, bearer, used)
		if err != nil {
			slog.Warn("list a connector's tools", "connector", c.Slug, "err", err)
			return nil, problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgServerError))
		}
		if c, err = a.Registry.SetTools(ctx, authn.Actor(ctx), c.ID, tools); err != nil {
			return nil, failed("save the tools", err, "")
		}
		v, err := a.adminView(ctx, c)
		if err != nil {
			return nil, err
		}
		return &connectorOutput{Body: v}, nil
	})
}

func (a *API) start(ctx context.Context, c connectors.Connector, person string) (*authorizeOutput, error) {
	u, err := a.SignIn.Start(ctx, authn.Actor(ctx), c, person)
	if err != nil {
		return nil, signInFailed(err)
	}
	return &authorizeOutput{Body: AuthorizeURL{AuthorizeURL: u}}, nil
}

func (a *API) disconnect(ctx context.Context, c connectors.Connector, subject string) (*endedOutput, error) {
	ended, err := a.Vault.Delete(ctx, authn.Actor(ctx), c, subject)
	if errors.Is(err, connectors.ErrNotConnected) {
		return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgConnectorNotConnected, c.Name, a.connectURL()))
	}
	if err != nil {
		return nil, problem.Internal("disconnect", err)
	}
	return endedOf(ended), nil
}

// AccessEnded is how the access at the service ended when a connection was
// removed here.
type AccessEnded struct {
	Revoke    string `json:"revoke" enum:"ok,kept,failed,none,skipped" doc:"ok: the service ended it; kept: left, since another connected account can be the same one and would have ended too; failed: the service did not end it; none: the service has no way to end it from here; skipped: it was not asked, as for a key"`
	AccessURL string `json:"accessUrl,omitempty" doc:"The service's page where the account's owner ends the access themselves, when it is known"`
}

type endedOutput struct{ Body AccessEnded }

func endedOf(e vault.Ended) *endedOutput {
	return &endedOutput{Body: AccessEnded{Revoke: e.Revoke, AccessURL: e.AccessURL}}
}

// discarded logs that g, a finished sign-in, is not kept as a connection.
func discarded(g vault.Grant) {
	slog.Info("connector.sign_in_discarded", "connector", g.Connector.Slug)
}

// mayUse reports whether p may use c (authz.ActUseConnector).
func (a *API) mayUse(p authz.Principal, c connectors.Connector) bool {
	return authz.Decide(p, authz.RolesOf(p, a.Roles), authz.ActUseConnector, authz.Object{
		Connector: &authz.ConnectorAsk{Enabled: c.Enabled, Groups: c.AllowedGroups},
	}).Allowed
}

func (a *API) connectURL() string { return strings.TrimRight(a.PublicURL, "/") + ConnectionsPath }

// mine answers c as the person p sees it, with their connection to it as
// stored now.
func (a *API) mine(ctx context.Context, c connectors.Connector, p authz.Principal) (*completeOutput, error) {
	all, err := a.Vault.ForSubject(ctx, p.ID)
	if err != nil {
		return nil, problem.Internal("read a connection", err)
	}
	conn, ok := find(all, c.ID)
	out := &completeOutput{}
	if out.Body.Connector, err = a.myView(ctx, p, c, conn, ok); err != nil {
		return nil, err
	}
	return out, nil
}

// snapshotToken is the bearer an admin's snapshot of c's tools is taken
// with: their own connection's, or, without one, a shared connection's.
func (a *API) snapshotToken(ctx context.Context, c connectors.Connector, admin string) (string, connectors.Connection, error) {
	bearer, err := a.Vault.Token(ctx, c, admin)
	if !errors.Is(err, connectors.ErrNotConnected) {
		return bearer, connectors.Connection{}, err
	}
	mine, gerr := a.Vault.ForSubject(ctx, admin)
	if _, own := find(mine, c.ID); gerr != nil || own {
		return "", connectors.Connection{}, err // their own connection lapsed: say so, never take another
	}
	return a.Vault.SharedToken(ctx, c)
}

func find(all []vault.Connection, connectorID string) (vault.Connection, bool) {
	for _, c := range all {
		if c.ConnectorID == connectorID {
			return c, true
		}
	}
	return vault.Connection{}, false
}

// myView is c as p sees it, with conn, their own connection when
// connected, the shared connections open to them, and their choice.
func (a *API) myView(ctx context.Context, p authz.Principal, c connectors.Connector, conn vault.Connection, connected bool) (MyConnector, error) {
	v := MyConnector{
		ID: c.ID, Slug: c.Slug, CatalogID: c.CatalogID, Name: c.Name, Connected: connected,
		ConnectURL: a.connectURL(), Tools: []MyTool{}, Shared: []MyShared{},
	}
	if connected {
		at := conn.ConnectedAt
		v.Status, v.ConnectedAt = conn.Status, &at
	}
	var since time.Time
	v.State, since = stateOf(conn, connected)
	if !since.IsZero() {
		v.StateSince = &since
	}
	for _, t := range c.Tools {
		mode := connectors.AgentModeOf(c.ToolModes, t.Name, t.ReadOnlyHint)
		name, ok := connectors.JoinTool(c.Slug, t.Name)
		if mode == connectors.ToolOff || !ok {
			continue
		}
		v.Tools = append(v.Tools, MyTool{Name: name, Mode: string(mode)})
	}
	shared, err := a.Vault.SharedFor(ctx, c, a.caller(p))
	if err != nil {
		return v, problem.Internal("read the shared accounts", err)
	}
	for _, s := range shared {
		state, _ := stateOf(s.Connection, true)
		v.Shared = append(v.Shared, MyShared{ID: s.ID, Name: s.Name, Account: s.Account, State: state})
	}
	if v.Using, err = a.Vault.Choice(ctx, c, p.ID); err != nil {
		return v, problem.Internal("read a choice of account", err)
	}
	return v, nil
}

// stateOf is what the person's row says of their connection (conn, when
// connected), from the vendor's last answer, and since when (zero when not
// known). The connector's oauth.clientStatus is a warning for admins: it
// changes no person's state and hides no Connect.
func stateOf(conn vault.Connection, connected bool) (string, time.Time) {
	switch {
	case !connected:
		return "not_connected", time.Time{}
	case conn.Status == store.ConnectionNeedsReauth && conn.Problem == store.ProblemClientRejected:
		return "settings_changed", conn.ProblemAt
	case conn.Status == store.ConnectionNeedsReauth:
		return "needs_reconnect", conn.ProblemAt
	case conn.Problem == store.ProblemUnavailable:
		return "unavailable", conn.ProblemAt
	}
	return "connected", conn.ConnectedAt
}

// notFound is the answer for a connector the caller may not see or use,
// or for err from reading it.
func notFound(err error) error {
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return problem.Internal("read the connector", err)
	}
	return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgConnectorNotFound))
}

// signInFailed is the answer for err from a sign-in.
func signInFailed(err error) error {
	var oe *connectors.OAuthError
	switch {
	case errors.Is(err, connectors.ErrSignInExpired):
		return problem.New(http.StatusBadRequest, reasons.Msg(reasons.MsgConnectorSignInExpired))
	case errors.Is(err, connectors.ErrNeedsClient):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgConnectorNeedsOAuthClient))
	case errors.Is(err, connectors.ErrServerMoved):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgConnectorServerMoved))
	case errors.As(err, &oe):
		return problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgConnectorSignInFailed, oe.Code))
	case errors.Is(err, store.ErrNotFound):
		return notFound(nil)
	}
	return problem.Internal("sign in to a connector", err)
}
