package vault

import (
	"context"
	"errors"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// A connector's shared connection is one account an admin connected once
// for some groups, next to people's own connections: a sign-in at the
// vendor (refreshed and revoked as anyone's) or a key the service gave
// (sent as it is, never refreshed and never sent to an authorization
// server). It is sealed as people's tokens are, bound to its own row, and
// never returned.

// SharedConnection is a connector's shared connection as admins and people
// see it: never its credential. Its Subject is empty. Credential is
// store.CredentialOAuth or store.CredentialKey, Header the header a key is
// sent in ("" for Authorization: Bearer), Groups whose members may use it.
type SharedConnection struct {
	Connection
	Credential, Header string
	Groups             []string
}

// PutShared stores the tokens of an admin's sign-in, t, as c's shared
// connection for groups, replacing any credential it held. actor connected
// it. As Put, it is store.ErrConflict when c's address, endpoints or client
// are no longer the ones of c.SignInBinding. The vendor account the sign-in
// named is not kept: a shared account is no person.
func (v *Vault) PutShared(ctx context.Context, actor model.Actor, c connectors.Connector, groups []string, t Tokens) error {
	if t.Access == "" {
		return errors.New("vault: no access token to store")
	}
	if err := connectors.CheckSharedGroups(groups); err != nil {
		return err
	}
	return v.putShared(ctx, actor, c, store.ConnectorConnection{
		Credential: store.CredentialOAuth, Scopes: t.Scopes, ExpiresAt: t.Expiry, SharedGroups: groups,
	}, t)
}

// PutSharedKey stores key, which the service gave, as c's shared connection
// for groups, sent in header ("" for Authorization: Bearer), replacing any
// credential it held. A key, a header or groups that may not be used are a
// *connectors.FieldError (connectors.CheckKey, CheckKeyHeader,
// CheckSharedGroups); nothing is stored then.
func (v *Vault) PutSharedKey(ctx context.Context, actor model.Actor, c connectors.Connector, groups []string, key, header string) error {
	for _, err := range []error{connectors.CheckKey(key), connectors.CheckKeyHeader(header), connectors.CheckSharedGroups(groups)} {
		if err != nil {
			return err
		}
	}
	return v.putShared(ctx, actor, c, store.ConnectorConnection{
		Credential: store.CredentialKey, KeyHeader: header, SharedGroups: groups,
	}, Tokens{Access: key})
}

func (v *Vault) putShared(ctx context.Context, actor model.Actor, c connectors.Connector, row store.ConnectorConnection, t Tokens) error {
	row.ConnectorID, row.ConnectedBy, row.Resource = c.ID, actor.Person, c.URL
	_, err := v.c.DB.ConnectorConnections().PutShared(ctx, actor, row, c.SignInBinding,
		func(id string) ([]byte, []byte, error) { return v.seal(id, t) })
	return err
}

// Shared is c's shared connection; connectors.ErrNotConnected without one.
func (v *Vault) Shared(ctx context.Context, c connectors.Connector) (SharedConnection, error) {
	row, err := v.c.DB.ConnectorConnections().Shared(ctx, c.ID)
	if errors.Is(err, store.ErrNotFound) {
		return SharedConnection{}, connectors.ErrNotConnected
	}
	if err != nil {
		return SharedConnection{}, err
	}
	return SharedConnection{
		Connection: Connection{
			ConnectorID: row.ConnectorID, ConnectedBy: row.ConnectedBy, Status: row.Status, Problem: row.Problem,
			ConnectedAt: row.CreatedAt, ProblemAt: row.ProblemAt,
		},
		Credential: row.Credential, Header: row.KeyHeader, Groups: row.SharedGroups,
	}, nil
}

// SetSharedGroups sets the groups whose members may use c's shared
// connection; connectors.ErrNotConnected without one, a
// *connectors.FieldError for groups that may not be set.
func (v *Vault) SetSharedGroups(ctx context.Context, actor model.Actor, c connectors.Connector, groups []string) error {
	if err := connectors.CheckSharedGroups(groups); err != nil {
		return err
	}
	_, err := v.c.DB.ConnectorConnections().SetSharedGroups(ctx, actor, c.ID, groups)
	if errors.Is(err, store.ErrNotFound) {
		return connectors.ErrNotConnected
	}
	return err
}

// DeleteShared removes c's shared connection: a sign-in's tokens are
// revoked first, as Delete does (best effort); a key has nothing to revoke.
// How revocation went is on the audit row. Without one it is
// connectors.ErrNotConnected.
func (v *Vault) DeleteShared(ctx context.Context, actor model.Actor, c connectors.Connector) error {
	conns := v.c.DB.ConnectorConnections()
	row, err := conns.Shared(ctx, c.ID)
	if errors.Is(err, store.ErrNotFound) {
		return connectors.ErrNotConnected
	}
	if err != nil {
		return err
	}
	outcome := "skipped"
	if row.Credential != store.CredentialKey {
		rt, rtErr := v.revokerFor(ctx, c)
		outcome = v.revoke(ctx, c, row, rt, rtErr)
	}
	err = conns.DeleteShared(ctx, actor, c.ID, map[string]string{"revoke": outcome})
	if errors.Is(err, store.ErrNotFound) {
		return connectors.ErrNotConnected
	}
	return err
}

// SetUseShared records whether subject's calls to c use its shared
// connection instead of their own (use), on their own connection;
// connectors.ErrNotConnected when they have none: with only the shared
// one, their calls already use it.
func (v *Vault) SetUseShared(ctx context.Context, actor model.Actor, c connectors.Connector, subject string, use bool) error {
	err := v.c.DB.ConnectorConnections().SetUseShared(ctx, actor, c.ID, subject, use)
	if errors.Is(err, store.ErrNotFound) {
		return connectors.ErrNotConnected
	}
	return err
}

// TokenVia is the bearer of the connection caller's calls to c use, and
// which one it is. It is the connector's shared connection when caller may
// use it (connectors.MayUseShared, asked on every call) and either has no
// connection of their own or chose the shared one; otherwise their own. A
// connection that does not work is never swapped for the other: the answer
// is then connectors.ErrNotConnected (or why it is not usable), as for one
// that does not exist.
func (v *Vault) TokenVia(ctx context.Context, c connectors.Connector, caller connectors.Caller) (string, connectors.Via, error) {
	subject := caller.Principal.ID
	if subject == "" {
		return "", connectors.Via{}, connectors.ErrNotConnected
	}
	w, via, err := v.pick(ctx, c, caller)
	if err != nil {
		return "", connectors.Via{}, err
	}
	tok, err := v.token(ctx, c, w)
	return tok, via, err
}

// pick is the connection caller's calls to c use, as TokenVia says.
func (v *Vault) pick(ctx context.Context, c connectors.Connector, caller connectors.Caller) (which, connectors.Via, error) {
	conns := v.c.DB.ConnectorConnections()
	shared, err := conns.Shared(ctx, c.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return own(caller.Principal.ID), connectors.Via{}, nil
	case err != nil:
		return which{}, connectors.Via{}, err
	case !connectors.MayUseShared(caller.Principal, caller.Roles, c, shared.SharedGroups):
		return own(caller.Principal.ID), connectors.Via{}, nil
	}
	mine, err := conns.Get(ctx, c.ID, caller.Principal.ID)
	switch {
	case err == nil && !mine.UseShared:
		return own(caller.Principal.ID), connectors.Via{}, nil
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return which{}, connectors.Via{}, err
	}
	return whichOf(shared), viaOf(shared), nil
}

// viaOf names the shared connection row and the header its credential
// goes in.
func viaOf(row store.ConnectorConnection) connectors.Via {
	via := connectors.Via{Shared: true}
	if row.Credential == store.CredentialKey {
		via.Header = row.KeyHeader
	}
	return via
}

// SharedToken is the bearer of c's shared connection, whoever it is shared
// with, and the header it goes in: for an admin's snapshot of c's tools,
// never for a call. connectors.ErrNotConnected without one.
func (v *Vault) SharedToken(ctx context.Context, c connectors.Connector) (string, connectors.Via, error) {
	row, err := v.c.DB.ConnectorConnections().Shared(ctx, c.ID)
	if errors.Is(err, store.ErrNotFound) {
		return "", connectors.Via{}, connectors.ErrNotConnected
	}
	if err != nil {
		return "", connectors.Via{}, err
	}
	tok, err := v.token(ctx, c, whichOf(row))
	return tok, viaOf(row), err
}

// InvalidateVia replaces the bearer the connector refused, refused, on the
// connection it came from (via): caller's own, or c's shared connection,
// which is only touched while caller may still use it. A refused key is not
// refreshed: it is marked as needing a new one (needs_reauth).
func (v *Vault) InvalidateVia(ctx context.Context, c connectors.Connector, caller connectors.Caller, via connectors.Via, refused string) error {
	if !via.Shared {
		return v.Invalidate(ctx, c, caller.Principal.ID, refused)
	}
	w, now, err := v.pick(ctx, c, caller)
	if err != nil {
		return err
	}
	if !now.Shared {
		return connectors.ErrNotConnected
	}
	return v.invalidate(ctx, c, w, refused)
}
