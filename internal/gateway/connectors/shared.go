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

// AdminShared is a shared account of a connector as an admin sees it: never
// its credential.
type AdminShared struct {
	ID          string     `json:"id" doc:"Names this account for as long as it is shared: approvals and the audit log hold it"`
	Rev         string     `json:"rev" doc:"Another one once the sign-in or the key is replaced; send it to confirm what you saw"`
	Name        string     `json:"name" doc:"What an admin called it"`
	Account     string     `json:"account" doc:"Which account it is, as the service named it; empty when the service did not say"`
	Confirmed   bool       `json:"confirmed" doc:"An admin confirmed that it is the right account; nobody can use it before"`
	Credential  string     `json:"credential" enum:"oauth,key" doc:"oauth: an account an admin signed in with; key: a key the service gave"`
	Header      string     `json:"header,omitempty" doc:"The header the key is sent in; empty: Authorization: Bearer"`
	Groups      []string   `json:"groups" doc:"Groups whose members may choose it, among those the connector is open to; * is everyone it is open to"`
	ConnectedBy string     `json:"connectedBy" doc:"The admin who connected the account or gave the key"`
	ConnectedAt time.Time  `json:"connectedAt"`
	State       string     `json:"state" enum:"connected,needs_reconnect,settings_changed,unavailable" doc:"As a person's connection: needs_reconnect: the service refused it; connect again or give a new key"`
	StateSince  *time.Time `json:"stateSince,omitempty"`
}

// MyShared is a shared account someone may use, as they see it.
type MyShared struct {
	ID      string `json:"id"`
	Name    string `json:"name" doc:"What an admin called it"`
	Account string `json:"account" doc:"Which account it is, as the service named it; empty when the service did not say"`
	State   string `json:"state" enum:"connected,needs_reconnect,settings_changed,unavailable" doc:"needs_reconnect: an admin must connect it again"`
}

// SharedConnectInput is what an admin's sign-in for a shared account makes,
// or renews.
type SharedConnectInput struct {
	Name       string   `json:"name,omitempty" maxLength:"60" doc:"What people see it as, one of its own per connector; needed for a new one"`
	Groups     []string `json:"groups,omitempty" maxItems:"100" doc:"For a new one: groups whose members may choose it, among those the connector is open to; * is everyone it is open to; empty is nobody"`
	Connection string   `json:"connection,omitempty" maxLength:"64" doc:"The id of a shared account to sign in to again. Only the same account is taken; another one is added as new"`
}

type sharedConnectInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body SharedConnectInput
}

// SharedKeyInput is a shared account an admin has a key for.
type SharedKeyInput struct {
	Name   string   `json:"name" maxLength:"60" doc:"What people see it as, one of its own per connector"`
	Groups []string `json:"groups" maxItems:"100" doc:"Groups whose members may choose it, among those the connector is open to; * is everyone it is open to; empty is nobody"`
	Key    string   `json:"key" maxLength:"4096" doc:"Write-only: the key the service gave"`
	Header string   `json:"header,omitempty" maxLength:"64" doc:"The header to send the key in, such as X-Api-Key; empty: Authorization: Bearer. Headers that carry sign-in, the host or the connection itself are refused"`
}

type sharedKeyInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body SharedKeyInput
}

// oneShared is the path of one shared account.
type oneShared struct {
	ID     string `path:"id" maxLength:"64"`
	Shared string `path:"shared" maxLength:"64"`
}

// SharedConfirmInput is what an admin looked at.
type SharedConfirmInput struct {
	Rev string `json:"rev" maxLength:"64" doc:"The shared account's rev as you saw it (409 when its sign-in or key was replaced since)"`
}

type sharedConfirmInput struct {
	ID     string `path:"id" maxLength:"64"`
	Shared string `path:"shared" maxLength:"64"`
	Body   SharedConfirmInput
}

// SharedGroupsInput is who may use a shared account.
type SharedGroupsInput struct {
	Groups []string `json:"groups" maxItems:"100" doc:"Groups whose members may choose it, among those the connector is open to; * is everyone it is open to; empty is nobody"`
}

type sharedGroupsInput struct {
	ID     string `path:"id" maxLength:"64"`
	Shared string `path:"shared" maxLength:"64"`
	Body   SharedGroupsInput
}

// SharedKeyRenewal is a new key of a shared account.
type SharedKeyRenewal struct {
	Key         string `json:"key" maxLength:"4096" doc:"Write-only: the new key"`
	SameAccount bool   `json:"sameAccount" doc:"You say that the key is of the same account: a key does not say whose it is, and what people chose and approved stays on it, once an admin confirms it again. For another account, add a new one (422 when false)"`
}

type sharedKeyRenewal struct {
	ID     string `path:"id" maxLength:"64"`
	Shared string `path:"shared" maxLength:"64"`
	Body   SharedKeyRenewal
}

// UseInput is which account a person's calls to a connector use.
type UseInput struct {
	Shared string `json:"shared" maxLength:"64" doc:"The id of a shared account; empty: your own"`
}

type useInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body UseInput
}

// registerShared adds the platform admins' routes for a connector's shared
// accounts: each connected once, for people in some groups to use as
// themselves, and each confirmed by an admin before anyone can.
func (a *API) registerShared(api huma.API, base string) {
	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminConnectSharedConnection", Method: http.MethodPost, Path: base + "/{id}/shared/connect",
		Summary:     "Start connecting a shared account of a connector (platform admins, browser session only)",
		Description: "Answers the vendor's sign-in address, as POST /api/connectors/{id}/connect does. Finishing the sign-in adds the account, which nobody can use before an admin confirms it; or, with connection, renews that one's sign-in when it is the same account.",
		Errors:      []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusBadGateway},
		Security:    authn.SessionOnly,
	}, func(ctx context.Context, in *sharedConnectInput) (*authorizeOutput, error) {
		if !a.on() {
			return nil, off()
		}
		c, err := a.sharedOn(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		what, err := a.sharedSignIn(ctx, c, in.Body)
		if err != nil {
			return nil, sharedFailed("read the shared accounts", err)
		}
		u, err := a.SignIn.StartShared(ctx, authn.Actor(ctx), c, authn.User(ctx).ID, what)
		if err != nil {
			return nil, signInFailed(err)
		}
		return &authorizeOutput{Body: AuthorizeURL{AuthorizeURL: u}}, nil
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminAddSharedKey", Method: http.MethodPost, Path: base + "/{id}/shared",
		Summary:     "Add a shared account of a connector by its key (platform admins, browser session only)",
		Description: "The key is stored encrypted and never returned or logged. Nobody can use the account before an admin confirms it.",
		Errors:      []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
		Security:    authn.SessionOnly,
	}, func(ctx context.Context, in *sharedKeyInput) (*connectorOutput, error) {
		return a.changeShared(ctx, in.ID, func(c connectors.Connector) error {
			_, err := a.Vault.AddSharedKey(ctx, authn.Actor(ctx), c, in.Body.Name, in.Body.Groups, in.Body.Key, in.Body.Header)
			return err
		})
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminConfirmSharedConnection", Method: http.MethodPost, Path: base + "/{id}/shared/{shared}/confirm",
		Summary:     "Confirm that a shared account is the right one, so people can use it (platform admins, browser session only)",
		Description: "Look at its account first: everyone in its groups can then read and do what that account can.",
		Errors:      []int{http.StatusNotFound, http.StatusConflict},
		Security:    authn.SessionOnly,
	}, func(ctx context.Context, in *sharedConfirmInput) (*connectorOutput, error) {
		return a.changeShared(ctx, in.ID, func(c connectors.Connector) error {
			return a.Vault.ConfirmShared(ctx, authn.Actor(ctx), c, in.Shared, in.Body.Rev)
		})
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminSetSharedGroups", Method: http.MethodPut, Path: base + "/{id}/shared/{shared}",
		Summary:  "Change who may use a shared account (platform admins, browser session only)",
		Errors:   []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
		Security: authn.SessionOnly,
	}, func(ctx context.Context, in *sharedGroupsInput) (*connectorOutput, error) {
		return a.changeShared(ctx, in.ID, func(c connectors.Connector) error {
			return a.Vault.SetSharedGroups(ctx, authn.Actor(ctx), c, in.Shared, in.Body.Groups)
		})
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminRenewSharedKey", Method: http.MethodPut, Path: base + "/{id}/shared/{shared}/key",
		Summary:     "Give a new key of the same shared account (platform admins, browser session only)",
		Description: "What people chose and approved stays on the account, so the key must be the same one's. Nobody can use it before an admin confirms the account again.",
		Errors:      []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
		Security:    authn.SessionOnly,
	}, func(ctx context.Context, in *sharedKeyRenewal) (*connectorOutput, error) {
		return a.changeShared(ctx, in.ID, func(c connectors.Connector) error {
			if !in.Body.SameAccount {
				return &connectors.FieldError{Field: "sameAccount", Code: reasons.MsgConnectorSharedSameAccount}
			}
			return a.Vault.RenewSharedKey(ctx, authn.Actor(ctx), c, in.Shared, in.Body.Key)
		})
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminDeleteSharedConnection", Method: http.MethodDelete, Path: base + "/{id}/shared/{shared}",
		Summary:     "Remove a shared account of a connector (platform admins, browser session only)",
		Description: "Revokes a signed-in account's tokens at the vendor when it allows it and no other connection would end with them, and deletes the credential whatever it answered. Says how the access at the vendor ended. Calls that used it stop at once, and use no other account until their person chooses one.",
		Errors:      []int{http.StatusNotFound, http.StatusConflict},
		Security:    authn.SessionOnly,
	}, func(ctx context.Context, in *oneShared) (*endedOutput, error) {
		c, err := a.sharedOn(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		ended, err := a.Vault.DeleteShared(ctx, authn.Actor(ctx), c, in.Shared)
		if err != nil {
			return nil, sharedFailed("remove a shared account", err)
		}
		return endedOf(ended), nil
	})
}

// sharedOn is the connector with id for an admin's change of its shared
// accounts, in their browser.
func (a *API) sharedOn(ctx context.Context, id string) (connectors.Connector, error) {
	if a.Registry == nil || a.Vault == nil {
		return connectors.Connector{}, off()
	}
	if err := authn.NoTokens(ctx); err != nil {
		return connectors.Connector{}, err
	}
	c, err := a.Registry.Get(ctx, id)
	if err != nil {
		return c, failed("read the connector", err, "")
	}
	return c, nil
}

// changeShared makes change to the shared accounts of the connector with id
// and answers the connector as it then is.
func (a *API) changeShared(ctx context.Context, id string, change func(connectors.Connector) error) (*connectorOutput, error) {
	c, err := a.sharedOn(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := change(c); err != nil {
		return nil, sharedFailed("change a shared account", err)
	}
	v, err := a.adminView(ctx, c)
	if err != nil {
		return nil, err
	}
	return &connectorOutput{Body: v}, nil
}

// sharedSignIn is what in asks a sign-in to c to make, checked before the
// admin is sent to the vendor.
func (a *API) sharedSignIn(ctx context.Context, c connectors.Connector, in SharedConnectInput) (store.SharedSignIn, error) {
	all, err := a.Vault.Shared(ctx, c)
	if err != nil {
		return store.SharedSignIn{}, err
	}
	if in.Connection != "" {
		for _, sh := range all {
			if sh.ID == in.Connection {
				return store.SharedSignIn{Connection: sh.ID}, nil
			}
		}
		return store.SharedSignIn{}, store.ErrNotFound
	}
	for _, err := range []error{connectors.CheckSharedName(in.Name), connectors.CheckSharedGroups(in.Groups)} {
		if err != nil {
			return store.SharedSignIn{}, err
		}
	}
	return store.SharedSignIn{Name: in.Name, Places: vault.PlacesOf(in.Groups)}, nil
}

// registerUse adds the route a person chooses the account their calls to a
// connector use with.
func (a *API) registerUse(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "chooseConnection", Method: http.MethodPut, Path: "/api/connectors/{id}/use",
		Summary:     "Choose the account your calls to a connector use: your own, or a shared one open to you (browser session only)",
		Description: "Your own until you choose. The choice stays until you change it: when the account you chose stops working or goes, calls stop rather than move to another. Pages that show you your own data, such as Home, always use your own.",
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
		if err := a.Vault.Choose(ctx, authn.Actor(ctx), c, a.caller(u), in.Body.Shared); err != nil {
			return nil, sharedFailed("choose an account", err)
		}
		return a.mine(ctx, c, u)
	})
}

// caller is p in their browser, as the vault asks who may use a shared
// account.
func (a *API) caller(p authz.Principal) connectors.Caller {
	return connectors.Caller{Principal: p, Roles: authz.RolesOf(p, a.Roles)}
}

// completeShared keeps g, an admin's sign-in for a shared account, if the
// person who finished it, u, is still a platform admin. One that is not kept
// is never revoked: that could end connections of the same account that work.
func (a *API) completeShared(ctx context.Context, u authz.Principal, g vault.Grant) (*completeOutput, error) {
	if d := authz.Decide(u, authz.RolesOf(u, a.Roles), authz.ActAdminConsole, authz.Object{}); !d.Allowed {
		discarded(g)
		return nil, problem.New(http.StatusForbidden, reasons.Msg(d.Code, d.Args...))
	}
	var err error
	if g.Shared.Connection != "" {
		err = a.Vault.RenewShared(ctx, authn.Actor(ctx), g.Connector, g.Shared.Connection, g.Tokens)
	} else {
		_, err = a.Vault.AddShared(ctx, authn.Actor(ctx), g.Connector, g.Shared.Name, vault.GroupsOf(g.Shared.Places), g.Tokens)
	}
	if err != nil {
		discarded(g)
		if errors.Is(err, store.ErrConflict) {
			return nil, signInFailed(connectors.ErrSignInExpired)
		}
		return nil, sharedFailed("store a shared account", err)
	}
	out, err := a.mine(ctx, g.Connector, u)
	if err == nil {
		out.Body.Shared = true
	}
	return out, err
}

// sharedView is s as an admin sees it.
func sharedView(s vault.SharedConnection) AdminShared {
	v := AdminShared{
		ID: s.ID, Rev: s.Rev, Name: s.Name, Account: s.Account, Confirmed: !s.Confirmed.IsZero(), Credential: s.Credential, Header: s.Header,
		Groups: nonNil(s.Groups), ConnectedBy: s.ConnectedBy, ConnectedAt: s.ConnectedAt,
	}
	var since time.Time
	v.State, since = stateOf(s.Connection, true)
	if !since.IsZero() {
		v.StateSince = &since
	}
	return v
}

// sharedFailed is the problem answer for err from the vault's shared
// connections.
func sharedFailed(what string, err error) error {
	var fe *connectors.FieldError
	switch {
	case errors.As(err, &fe):
		return problem.FieldError(fe.Field, fe.Code, fe.Args...)
	case errors.Is(err, store.ErrNotFound):
		return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgConnectorSharedNotFound))
	case errors.Is(err, store.ErrExists):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgConnectorSharedNameTaken))
	case errors.Is(err, vault.ErrOtherAccount):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgConnectorSharedOtherAccount))
	case errors.Is(err, store.ErrConflict):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgConnectorChanged))
	}
	return problem.Internal(what, err)
}
