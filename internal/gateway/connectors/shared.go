package connectors

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// AdminShared is a connector's shared connection as an admin sees it: never
// its credential.
type AdminShared struct {
	Credential  string     `json:"credential" enum:"oauth,key" doc:"oauth: an account an admin signed in with; key: a key the service gave"`
	Header      string     `json:"header,omitempty" doc:"The header the key is sent in; empty: Authorization: Bearer"`
	Groups      []string   `json:"groups" doc:"Groups whose members may use it, among those the connector is open to; * is everyone it is open to"`
	ConnectedBy string     `json:"connectedBy" doc:"The admin who connected the account or gave the key"`
	ConnectedAt time.Time  `json:"connectedAt"`
	State       string     `json:"state" enum:"connected,needs_reconnect,settings_changed,unavailable" doc:"As a person's connection: needs_reconnect: the service refused it; connect again or give a new key"`
	StateSince  *time.Time `json:"stateSince,omitempty"`
}

// MyShared is a connector's shared connection as someone who may use it
// sees it.
type MyShared struct {
	InUse bool   `json:"inUse" doc:"Your calls use it: you have no connection of your own, or you chose it"`
	State string `json:"state" enum:"connected,needs_reconnect,settings_changed,unavailable" doc:"needs_reconnect: an admin must connect it again"`
}

// SharedInput is an admin's change of a connector's shared connection.
type SharedInput struct {
	Groups []string `json:"groups" maxItems:"100" doc:"Groups whose members may use it, among those the connector is open to; * is everyone it is open to; empty is nobody"`
	Key    string   `json:"key,omitempty" maxLength:"4096" doc:"Write-only: a key the service gave, replacing the credential it holds; leave out to keep it"`
	Header string   `json:"header,omitempty" maxLength:"64" doc:"With key: the header to send it in, such as X-Api-Key; empty: Authorization: Bearer. Headers that carry sign-in, the host or the connection itself are refused"`
}

type sharedInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body SharedInput
}

// SharedConnectInput is the groups an admin's sign-in for a shared
// connection is for.
type SharedConnectInput struct {
	Groups []string `json:"groups" maxItems:"100" doc:"As SharedInput.groups"`
}

type sharedConnectInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body SharedConnectInput
}

// UseInput is which connection a person's calls to a connector use.
type UseInput struct {
	Shared bool `json:"shared" doc:"true: the connector's shared connection; false: your own"`
}

type useInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body UseInput
}

// registerShared adds the platform admins' routes for a connector's shared
// connection: one account, connected once, that people in some groups use
// as themselves.
func (a *API) registerShared(api huma.API, base string) {
	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminConnectSharedConnection", Method: http.MethodPost, Path: base + "/{id}/shared/connect",
		Summary:     "Start connecting a connector's shared account (platform admins, browser session only)",
		Description: "Answers the vendor's sign-in address, as POST /api/connectors/{id}/connect does. Finishing the sign-in replaces the shared connection's credential with the account, for groups.",
		Errors:      []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusBadGateway},
		Security:    authn.SessionOnly,
	}, func(ctx context.Context, in *sharedConnectInput) (*authorizeOutput, error) {
		if !a.on() {
			return nil, off()
		}
		if err := authn.NoTokens(ctx); err != nil {
			return nil, err
		}
		if err := connectors.CheckSharedGroups(in.Body.Groups); err != nil {
			return nil, failed("", err, "")
		}
		c, err := a.Registry.Get(ctx, in.ID)
		if err != nil {
			return nil, failed("read the connector", err, "")
		}
		u, err := a.SignIn.StartShared(ctx, authn.Actor(ctx), c, authn.User(ctx).ID, in.Body.Groups)
		if err != nil {
			return nil, signInFailed(err)
		}
		return &authorizeOutput{Body: AuthorizeURL{AuthorizeURL: u}}, nil
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminSetSharedConnection", Method: http.MethodPut, Path: base + "/{id}/shared",
		Summary:     "Give a key for a connector's shared connection, or change its groups (platform admins, browser session only)",
		Description: "With key, the key replaces the credential the shared connection holds (made if there is none), sent in header; calls that use it go on with the new one. Without key, only the groups change. The key is stored encrypted and never returned or logged.",
		Errors:      []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
		Security:    authn.SessionOnly,
	}, func(ctx context.Context, in *sharedInput) (*connectorOutput, error) {
		if a.Registry == nil || a.Vault == nil {
			return nil, off()
		}
		if err := authn.NoTokens(ctx); err != nil {
			return nil, err
		}
		c, err := a.Registry.Get(ctx, in.ID)
		if err != nil {
			return nil, failed("read the connector", err, "")
		}
		b := in.Body
		switch {
		case b.Key != "":
			err = a.Vault.PutSharedKey(ctx, authn.Actor(ctx), c, b.Groups, b.Key, b.Header)
		case b.Header != "":
			err = &connectors.FieldError{Field: "key", Code: reasons.MsgConnectorKeyInvalid}
		default:
			err = a.Vault.SetSharedGroups(ctx, authn.Actor(ctx), c, b.Groups)
		}
		if err != nil {
			return nil, sharedFailed("change the shared connection", err)
		}
		v, err := a.adminView(ctx, c)
		if err != nil {
			return nil, err
		}
		return &connectorOutput{Body: v}, nil
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminDeleteSharedConnection", Method: http.MethodDelete, Path: base + "/{id}/shared",
		Summary:       "Remove a connector's shared connection (platform admins, browser session only)",
		Description:   "Revokes a signed-in account's tokens at the vendor when it allows it, and deletes the credential whatever it answered. Calls that used it stop at once; people with their own connection go on with it.",
		DefaultStatus: http.StatusNoContent, Errors: []int{http.StatusNotFound, http.StatusConflict},
		Security: authn.SessionOnly,
	}, func(ctx context.Context, in *idInput) (*struct{}, error) {
		if a.Registry == nil || a.Vault == nil {
			return nil, off()
		}
		if err := authn.NoTokens(ctx); err != nil {
			return nil, err
		}
		c, err := a.Registry.Get(ctx, in.ID)
		if err != nil {
			return nil, failed("read the connector", err, "")
		}
		if err := a.Vault.DeleteShared(ctx, authn.Actor(ctx), c); err != nil {
			return nil, sharedFailed("remove the shared connection", err)
		}
		return nil, nil
	})
}

// registerUse adds the route a person chooses between their own connection
// and the connector's shared one with.
func (a *API) registerUse(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "chooseConnection", Method: http.MethodPut, Path: "/api/connectors/{id}/use",
		Summary:     "Choose whether your calls to a connector use your own connection or its shared one (browser session only)",
		Description: "Only with a connection of your own (409 otherwise: your calls already use the shared one) and, to choose it, the shared connection open to you. The choice stays until you change it; if the connection you chose stops working, calls stop too rather than move to the other.",
		Tags:        []string{"connectors"}, Security: authn.SessionOnly,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict},
	}, func(ctx context.Context, in *useInput) (*completeOutput, error) {
		if a.Registry == nil || a.Vault == nil {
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
		if in.Body.Shared {
			if _, ok, err := a.sharedFor(ctx, u, c); err != nil || !ok {
				return nil, notFound(err)
			}
		}
		err = a.Vault.SetUseShared(ctx, authn.Actor(ctx), c, u.ID, in.Body.Shared)
		if errors.Is(err, connectors.ErrNotConnected) {
			return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgConnectorSharedNeedsOwn))
		}
		if err != nil {
			return nil, problem.Internal("choose a connection", err)
		}
		return a.mine(ctx, c, u)
	})
}

// completeShared keeps g, an admin's sign-in for c's shared connection, if
// the person who finished it, u, is still a platform admin.
func (a *API) completeShared(ctx context.Context, u authz.Principal, g vault.Grant) (*completeOutput, error) {
	if d := authz.Decide(u, authz.RolesOf(u, a.Roles), authz.ActAdminConsole, authz.Object{}); !d.Allowed {
		a.Vault.Discard(ctx, g)
		return nil, problem.New(http.StatusForbidden, reasons.Msg(d.Code, d.Args...))
	}
	c, err := a.Registry.Get(ctx, g.Connector.ID)
	if err != nil {
		a.Vault.Discard(ctx, g)
		return nil, notFound(err)
	}
	if err := a.Vault.PutShared(ctx, authn.Actor(ctx), g.Connector, g.Groups, g.Tokens); err != nil {
		a.Vault.Discard(ctx, g)
		if errors.Is(err, store.ErrConflict) {
			return nil, signInFailed(connectors.ErrSignInExpired)
		}
		return nil, sharedFailed("store the shared connection", err)
	}
	out, err := a.mine(ctx, c, u)
	if err == nil {
		out.Body.Shared = true
	}
	return out, err
}

// sharedFor is c's shared connection when p may use it: ok false when it
// has none or p is not in its groups.
func (a *API) sharedFor(ctx context.Context, p authz.Principal, c connectors.Connector) (vault.SharedConnection, bool, error) {
	s, err := a.Vault.Shared(ctx, c)
	if errors.Is(err, connectors.ErrNotConnected) {
		return s, false, nil
	}
	if err != nil {
		return s, false, problem.Internal("read the shared connection", err)
	}
	return s, connectors.MayUseShared(p, authz.RolesOf(p, a.Roles), c, s.Groups), nil
}

// sharedView is s as an admin sees it.
func sharedView(s vault.SharedConnection) *AdminShared {
	v := &AdminShared{
		Credential: s.Credential, Header: s.Header, Groups: nonNil(s.Groups),
		ConnectedBy: s.ConnectedBy, ConnectedAt: s.ConnectedAt,
	}
	var since time.Time
	v.State, since = stateOf(s.Connection, true)
	if !since.IsZero() {
		v.StateSince = &since
	}
	return v
}

// sharedFailed is the problem answer for err from the vault's shared
// connection.
func sharedFailed(what string, err error) error {
	var fe *connectors.FieldError
	switch {
	case errors.As(err, &fe):
		return problem.FieldError(fe.Field, fe.Code, fe.Args...)
	case errors.Is(err, connectors.ErrNotConnected):
		return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgConnectorSharedNotFound))
	case errors.Is(err, store.ErrConflict):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgConnectorChanged))
	}
	return problem.Internal(what, err)
}
