package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// ConnectorConnection is one row of the token vault: the account a person
// (Subject) connected to a connector, or the connector's shared connection
// (Shared, Subject ""), one account an admin connected for SharedGroups.
// AccessSealed and RefreshSealed are the tokens as the gateway sealed them
// for this row's id (RefreshSealed nil: none); the clear tokens are never
// stored. Resource is the MCP address they were issued for. ExpiresAt is
// zero when the vendor gave no expiry. RefreshingUntil is the end of a
// refresh claim. Rev is new on every write of the tokens. Problem is why the
// last exchange with the vendor failed ("" while it works; one of the
// Problem constants) and ProblemAt when, zero with none. AccountTeam and
// AccountUser are the vendor account the connection was made with, as the
// vendor's token endpoint named it at the sign-in ("" when it named none);
// a refresh keeps them. Credential is how it was made (CredentialOAuth or
// CredentialKey) and KeyHeader the header a key is sent in ("" for
// Authorization: Bearer). UseShared is set on a person's own connection
// when they chose that their calls use the shared one.
type ConnectorConnection struct {
	ID, ConnectorID, Subject, ConnectedBy, Resource string
	AccountTeam, AccountUser                        string
	Shared, UseShared                               bool
	SharedGroups                                    []string
	Credential, KeyHeader                           string
	AccessSealed, RefreshSealed                     []byte
	Scopes                                          []string
	Status, Problem                                 string
	ExpiresAt, RefreshingUntil, ProblemAt           time.Time
	Rev                                             string
	CreatedAt, UpdatedAt                            time.Time
}

// The states of a ConnectorConnection.
const (
	ConnectionActive = "active"
	// ConnectionNeedsReauth: the vendor refused the refresh token (or there
	// is none); the person must connect again.
	ConnectionNeedsReauth = "needs_reauth"
)

// How a connection was made: a sign-in at the vendor (OAuth tokens), or a
// key the service gave, which is never refreshed. People's own connections
// are always OAuth.
const (
	CredentialOAuth = "oauth"
	CredentialKey   = "key"
)

// Why the last exchange with a connection's vendor failed.
const (
	// ProblemInvalidGrant and ProblemNoRefreshToken: the vendor refused the
	// person's grant, or there is none to refresh with (needs_reauth).
	ProblemInvalidGrant   = "invalid_grant"
	ProblemNoRefreshToken = "no_refresh_token"
	// ProblemClientRejected: a refresh was refused with invalid_client or
	// unauthorized_client, so the connection was made with client settings
	// the vendor no longer takes (needs_reauth).
	ProblemClientRejected = "client_rejected"
	// ProblemUnavailable: the vendor did not answer, or refused in a way
	// that may pass (still active).
	ProblemUnavailable = "unavailable"
)

// ConnectorOAuthState is an OAuth sign-in in progress. StateHash is the
// SHA-256 of the state only the browser holds; VerifierSealed the sealed
// PKCE verifier. Person started it, for their own connection or, when
// Shared, for the connector's shared connection for SharedGroups, and is
// the only one who may finish it. ConnectorBinding is the connector's
// SignInBinding when it started. Issuer is the
// authorization server that must name itself in the answer (RFC 9207), ""
// when it does not say it will.
type ConnectorOAuthState struct {
	StateHash                             []byte
	ConnectorID, ConnectorBinding, Person string
	VerifierSealed                        []byte
	RedirectURI, Issuer                   string
	CreatedAt, ExpiresAt                  time.Time
	Shared                                bool
	SharedGroups                          []string
}

// ConnectorConnections is the token vault's tables. Connecting and
// disconnecting are audited (connector.connect, connector.disconnect), as
// are the shared connection's changes (connector.share,
// connector.share_groups, connector.unshare) and a person's choice of it
// (connector.use);
// refresh claims, new tokens from a refresh, status changes and OAuth states
// are plumbing and are not.
type ConnectorConnections struct{ s *Store }

// ConnectorConnections returns the token vault's tables.
func (s *Store) ConnectorConnections() *ConnectorConnections { return &ConnectorConnections{s} }

// sealTokensFunc gets a new row's id and returns the access and refresh
// tokens sealed for it (refresh nil: none).
type sealTokensFunc func(id string) (access, refresh []byte, err error)

// connectionAudit is the audit row of a connect or disconnect: the
// connector's slug and id and whose connection it is.
func connectionAudit(action string, c Connector, subject string, detail any) *auditRow {
	return &auditRow{action: action, kind: connectorKind, name: c.Slug, id: c.ID, owner: subject, detail: detail}
}

// ErrNoSubject is a connection that is no person's own.
var ErrNoSubject = errors.New("store: a connector connection needs the person whose it is")

// Put stores c as the connection of c.Subject to c.ConnectorID, replacing
// any there was, under a new id and rev; seal gets the new id. A
// connection without a person (Subject "") is ErrNoSubject. It is
// active, with no refresh claim. A missing connector is ErrNotFound, one
// whose SignInBinding is no longer binding (the one the tokens were
// obtained under: its address, endpoints or client changed) ErrConflict,
// checked in the same transaction under the connector's row lock, so a
// concurrent Move either waits for it and removes the connection, or comes
// first and makes it fail. It is audited.
func (x *ConnectorConnections) Put(ctx context.Context, actor model.Actor, c ConnectorConnection, binding string, seal sealTokensFunc) (ConnectorConnection, error) {
	if c.Subject == "" {
		return ConnectorConnection{}, ErrNoSubject
	}
	c.ID, c.Rev, c.Status = newID(), newID(), ConnectionActive
	var err error
	if c.AccessSealed, c.RefreshSealed, err = seal(c.ID); err != nil {
		return ConnectorConnection{}, err
	}
	scopes, err := marshal(nonNil(c.Scopes), "[]")
	if err != nil {
		return ConnectorConnection{}, err
	}
	t := dbtime.From(now())
	var out ConnectorConnection
	err = x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		if _, err := q.LockConnector(ctx, c.ConnectorID); err != nil {
			return effect{}, err
		}
		conn, err := readConnector(q.GetConnector(ctx, c.ConnectorID))
		if err != nil {
			return effect{}, err
		}
		if conn.SignInBinding() != binding {
			return effect{}, ErrConflict
		}
		if err := q.UpsertConnectorConnection(ctx, sqlcgen.UpsertConnectorConnectionParams{
			ID: c.ID, ConnectorID: c.ConnectorID, Subject: c.Subject, ConnectedBy: c.ConnectedBy, Resource: c.Resource,
			AccessSealed: c.AccessSealed, RefreshSealed: c.RefreshSealed, Scopes: scopes, Status: c.Status,
			ExpiresAt: nullTime(c.ExpiresAt), Rev: c.Rev, CreatedAt: t, UpdatedAt: t,
			AccountTeam: c.AccountTeam, AccountUser: c.AccountUser,
		}); err != nil {
			return effect{}, err
		}
		out, err = readConnection(q.GetConnectorConnection(ctx, sqlcgen.GetConnectorConnectionParams{ConnectorID: c.ConnectorID, Subject: c.Subject}))
		return effect{audit: connectionAudit("connector.connect", conn, c.Subject, nil)}, err
	})
	return out, err
}

// Get returns the connection of subject to the connector with connectorID,
// or ErrNotFound (always for subject "").
func (x *ConnectorConnections) Get(ctx context.Context, connectorID, subject string) (ConnectorConnection, error) {
	return readConnection(x.s.q.GetConnectorConnection(ctx, sqlcgen.GetConnectorConnectionParams{ConnectorID: connectorID, Subject: subject}))
}

// ForSubject returns subject's connections.
func (x *ConnectorConnections) ForSubject(ctx context.Context, subject string) ([]ConnectorConnection, error) {
	return connectionList(x.s.q.ListConnectorConnectionsForSubject(ctx, subject))
}

// ForConnector returns every connection to the connector with connectorID.
func (x *ConnectorConnections) ForConnector(ctx context.Context, connectorID string) ([]ConnectorConnection, error) {
	return connectionList(x.s.q.ListConnectorConnectionsForConnector(ctx, connectorID))
}

// ForAccount returns the active connections to the connector with
// connectorID made with the vendor account team and user. A connection
// made without an account is never returned, nor is any for an empty team
// or user.
func (x *ConnectorConnections) ForAccount(ctx context.Context, connectorID, team, user string) ([]ConnectorConnection, error) {
	if team == "" || user == "" {
		return nil, nil
	}
	return connectionList(x.s.q.ListConnectorConnectionsForAccount(ctx, sqlcgen.ListConnectorConnectionsForAccountParams{
		ConnectorID: connectorID, AccountTeam: team, AccountUser: user, Status: ConnectionActive,
	}))
}

// ClaimRefresh claims the right to refresh the connection with id until
// until, when its rev is still rev and nobody else's claim holds at now.
// It reports whether this caller won.
func (x *ConnectorConnections) ClaimRefresh(ctx context.Context, id, rev string, now, until time.Time) (bool, error) {
	n, err := x.s.q.ClaimConnectorRefresh(ctx, sqlcgen.ClaimConnectorRefreshParams{
		RefreshingUntil: dbtime.From(until), ID: id, Rev: rev, RefreshingUntil_2: dbtime.From(now),
	})
	return n == 1, err
}

// SetTokens stores refreshed tokens (sealed for the row's id) on the
// connection with id when its rev is still rev (ErrConflict otherwise),
// under a new rev, active and with the claim released. expires zero is no
// expiry.
func (x *ConnectorConnections) SetTokens(ctx context.Context, id, rev string, access, refresh []byte, expires time.Time) (ConnectorConnection, error) {
	var out ConnectorConnection
	err := x.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.SetConnectorTokens(ctx, sqlcgen.SetConnectorTokensParams{
			AccessSealed: access, RefreshSealed: refresh, ExpiresAt: nullTime(expires), Status: ConnectionActive,
			Rev: newID(), UpdatedAt: dbtime.From(now()), ID: id, Rev_2: rev,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrConflict
		}
		out, err = readConnection(q.GetConnectorConnectionByID(ctx, id))
		return err
	})
	return out, err
}

// SetStatus sets the status of the connection with id and releases its
// refresh claim; ErrNotFound when there is no such row.
func (x *ConnectorConnections) SetStatus(ctx context.Context, id, status string) error {
	n, err := x.s.q.SetConnectorConnectionStatus(ctx, sqlcgen.SetConnectorConnectionStatusParams{Status: status, UpdatedAt: dbtime.From(now()), ID: id})
	if err == nil && n == 0 {
		err = ErrNotFound
	}
	return err
}

// SetProblem records on the connection with id that the vendor refused or
// failed (problem, one of the Problem constants, at at), leaves it in
// status, and releases its refresh claim; ErrNotFound when there is no such
// row.
func (x *ConnectorConnections) SetProblem(ctx context.Context, id, status, problem string, at time.Time) error {
	n, err := x.s.q.SetConnectorConnectionProblem(ctx, sqlcgen.SetConnectorConnectionProblemParams{
		Status: status, Problem: problem, ProblemAt: nullTime(at), UpdatedAt: dbtime.From(now()), ID: id,
	})
	if err == nil && n == 0 {
		err = ErrNotFound
	}
	return err
}

// ClaimCheck records a check of the connection with id at now when the last
// one was before since, and reports whether this caller won.
func (x *ConnectorConnections) ClaimCheck(ctx context.Context, id string, now, since time.Time) (bool, error) {
	n, err := x.s.q.ClaimConnectorCheck(ctx, sqlcgen.ClaimConnectorCheckParams{
		CheckedAt: dbtime.From(now), ID: id, CheckedAt_2: dbtime.From(since),
	})
	return n == 1, err
}

// Delete removes subject's connection to the connector with connectorID
// (ErrNotFound when there is none) and records it on the audit log with
// detail (names and outcomes only, never a token).
func (x *ConnectorConnections) Delete(ctx context.Context, actor model.Actor, connectorID, subject string, detail any) error {
	return x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		conn, err := readConnector(q.GetConnector(ctx, connectorID))
		if err != nil {
			return effect{}, err
		}
		n, err := q.DeleteConnectorConnection(ctx, sqlcgen.DeleteConnectorConnectionParams{ConnectorID: connectorID, Subject: subject})
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrNotFound
		}
		return effect{audit: connectionAudit("connector.disconnect", conn, subject, detail)}, nil
	})
}

// DeleteForSubject removes every connection of the person subject, without
// revoking them, and records how many on the audit log: for a person who is
// removed.
func (x *ConnectorConnections) DeleteForSubject(ctx context.Context, actor model.Actor, subject string) (int64, error) {
	var n int64
	err := x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		var err error
		if n, err = q.DeleteConnectorConnectionsForSubject(ctx, subject); err != nil || n == 0 {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: "connector.disconnect", kind: connectorKind, owner: subject, detail: map[string]int64{"connections": n}}}, nil
	})
	return n, err
}

// ErrNotShared is a shared connection that names a person or a kind of
// credential the vault does not know.
var ErrNotShared = errors.New("store: a shared connection names no person and is an OAuth sign-in or a key")

// PutShared stores c as the shared connection of the connector with
// c.ConnectorID, replacing any there was (and the credential it held), under
// a new id and rev; seal gets the new id. c names no person (Subject "")
// and its Credential is CredentialOAuth or CredentialKey (ErrNotShared
// otherwise); it records no vendor account. It is active, with no refresh
// claim and no problem. As Put, it is ErrConflict when the connector's
// SignInBinding is no longer binding, checked under its row lock. It is
// audited (connector.share) with the kind of credential, the header and the
// groups, never the credential.
func (x *ConnectorConnections) PutShared(ctx context.Context, actor model.Actor, c ConnectorConnection, binding string, seal sealTokensFunc) (ConnectorConnection, error) {
	if c.Subject != "" || c.Credential != CredentialOAuth && c.Credential != CredentialKey {
		return ConnectorConnection{}, ErrNotShared
	}
	c.ID, c.Rev, c.Status = newID(), newID(), ConnectionActive
	var err error
	if c.AccessSealed, c.RefreshSealed, err = seal(c.ID); err != nil {
		return ConnectorConnection{}, err
	}
	scopes, err := marshal(nonNil(c.Scopes), "[]")
	if err != nil {
		return ConnectorConnection{}, err
	}
	groups, err := marshal(nonNil(c.SharedGroups), "[]")
	if err != nil {
		return ConnectorConnection{}, err
	}
	t := dbtime.From(now())
	var out ConnectorConnection
	err = x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		if _, err := q.LockConnector(ctx, c.ConnectorID); err != nil {
			return effect{}, err
		}
		conn, err := readConnector(q.GetConnector(ctx, c.ConnectorID))
		if err != nil {
			return effect{}, err
		}
		if conn.SignInBinding() != binding {
			return effect{}, ErrConflict
		}
		if err := q.UpsertSharedConnectorConnection(ctx, sqlcgen.UpsertSharedConnectorConnectionParams{
			ID: c.ID, ConnectorID: c.ConnectorID, ConnectedBy: c.ConnectedBy, Resource: c.Resource,
			AccessSealed: c.AccessSealed, RefreshSealed: c.RefreshSealed, Scopes: scopes, Status: c.Status,
			ExpiresAt: nullTime(c.ExpiresAt), Rev: c.Rev, CreatedAt: t, UpdatedAt: t,
			SharedGroups: groups, Credential: c.Credential, KeyHeader: c.KeyHeader,
		}); err != nil {
			return effect{}, err
		}
		out, err = readConnection(q.GetSharedConnectorConnection(ctx, c.ConnectorID))
		detail := map[string]any{"credential": c.Credential, "header": c.KeyHeader, "groups": nonNil(c.SharedGroups)}
		return effect{audit: connectionAudit("connector.share", conn, "", detail)}, err
	})
	return out, err
}

// Shared returns the shared connection of the connector with connectorID,
// or ErrNotFound.
func (x *ConnectorConnections) Shared(ctx context.Context, connectorID string) (ConnectorConnection, error) {
	return readConnection(x.s.q.GetSharedConnectorConnection(ctx, connectorID))
}

// SetSharedGroups sets the groups whose members may use the shared
// connection of the connector with connectorID (ErrNotFound without one).
// It is audited (connector.share_groups) with the groups.
func (x *ConnectorConnections) SetSharedGroups(ctx context.Context, actor model.Actor, connectorID string, groups []string) (ConnectorConnection, error) {
	text, err := marshal(nonNil(groups), "[]")
	if err != nil {
		return ConnectorConnection{}, err
	}
	var out ConnectorConnection
	err = x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		conn, err := readConnector(q.GetConnector(ctx, connectorID))
		if err != nil {
			return effect{}, err
		}
		n, err := q.SetSharedConnectorGroups(ctx, sqlcgen.SetSharedConnectorGroupsParams{SharedGroups: text, UpdatedAt: dbtime.From(now()), ConnectorID: connectorID})
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrNotFound
		}
		out, err = readConnection(q.GetSharedConnectorConnection(ctx, connectorID))
		return effect{audit: connectionAudit("connector.share_groups", conn, "", map[string]any{"groups": nonNil(groups)})}, err
	})
	return out, err
}

// DeleteShared removes the shared connection of the connector with
// connectorID (ErrNotFound when there is none) and records it on the audit
// log (connector.unshare) with detail (names and outcomes only).
func (x *ConnectorConnections) DeleteShared(ctx context.Context, actor model.Actor, connectorID string, detail any) error {
	return x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		conn, err := readConnector(q.GetConnector(ctx, connectorID))
		if err != nil {
			return effect{}, err
		}
		n, err := q.DeleteSharedConnectorConnection(ctx, connectorID)
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrNotFound
		}
		return effect{audit: connectionAudit("connector.unshare", conn, "", detail)}, nil
	})
}

// SetUseShared records whether the person subject's calls to the connector
// with connectorID use its shared connection instead of their own, on their
// own connection (ErrNotFound without one). It is audited (connector.use).
func (x *ConnectorConnections) SetUseShared(ctx context.Context, actor model.Actor, connectorID, subject string, use bool) error {
	return x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		conn, err := readConnector(q.GetConnector(ctx, connectorID))
		if err != nil {
			return effect{}, err
		}
		n, err := q.SetConnectorConnectionUseShared(ctx, sqlcgen.SetConnectorConnectionUseSharedParams{
			UseShared: use, UpdatedAt: dbtime.From(now()), ConnectorID: connectorID, Subject: subject,
		})
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrNotFound
		}
		return effect{audit: connectionAudit("connector.use", conn, subject, map[string]bool{"shared": use})}, nil
	})
}

// StartOAuth stores a sign-in in progress.
func (x *ConnectorConnections) StartOAuth(ctx context.Context, st ConnectorOAuthState) error {
	groups, err := marshal(nonNil(st.SharedGroups), "[]")
	if err != nil {
		return err
	}
	return x.s.q.InsertConnectorOAuthState(ctx, sqlcgen.InsertConnectorOAuthStateParams{
		StateHash: st.StateHash, ConnectorID: st.ConnectorID, ConnectorBinding: st.ConnectorBinding, Person: st.Person,
		VerifierSealed: st.VerifierSealed, RedirectUri: st.RedirectURI, Issuer: st.Issuer,
		CreatedAt: dbtime.From(st.CreatedAt), ExpiresAt: dbtime.From(st.ExpiresAt),
		Shared: st.Shared, SharedGroups: groups,
	})
}

// TakeOAuthState removes and returns the sign-in whose state hashes to
// hash, or ErrNotFound: a state is used once. The caller checks who
// finishes it and its expiry.
func (x *ConnectorConnections) TakeOAuthState(ctx context.Context, hash []byte) (ConnectorOAuthState, error) {
	r, err := x.s.q.TakeConnectorOAuthState(ctx, hash)
	if errors.Is(err, sql.ErrNoRows) {
		return ConnectorOAuthState{}, ErrNotFound
	}
	if err != nil {
		return ConnectorOAuthState{}, err
	}
	st := ConnectorOAuthState{
		StateHash: r.StateHash, ConnectorID: r.ConnectorID, ConnectorBinding: r.ConnectorBinding, Person: r.Person,
		VerifierSealed: r.VerifierSealed, RedirectURI: r.RedirectUri, Issuer: r.Issuer,
		CreatedAt: r.CreatedAt.Time(), ExpiresAt: r.ExpiresAt.Time(), Shared: r.Shared, SharedGroups: []string{},
	}
	if err := unmarshal(r.SharedGroups, &st.SharedGroups); err != nil {
		return ConnectorOAuthState{}, err
	}
	return st, nil
}

// SweepOAuthStates removes the sign-ins that expired before t.
func (x *ConnectorConnections) SweepOAuthStates(ctx context.Context, t time.Time) (int64, error) {
	return x.s.q.SweepConnectorOAuthStates(ctx, dbtime.From(t))
}

func readConnection(r sqlcgen.ConnectorConnection, err error) (ConnectorConnection, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return ConnectorConnection{}, ErrNotFound
	}
	if err != nil {
		return ConnectorConnection{}, err
	}
	c := ConnectorConnection{
		ID: r.ID, ConnectorID: r.ConnectorID, Subject: r.Subject, ConnectedBy: r.ConnectedBy, Resource: r.Resource,
		AccountTeam: r.AccountTeam, AccountUser: r.AccountUser,
		AccessSealed: r.AccessSealed, RefreshSealed: r.RefreshSealed, Scopes: []string{}, Status: r.Status,
		Problem: r.Problem, ProblemAt: timeOf(r.ProblemAt),
		Shared: r.Shared, UseShared: r.UseShared, SharedGroups: []string{}, Credential: r.Credential, KeyHeader: r.KeyHeader,
		ExpiresAt: timeOf(r.ExpiresAt), RefreshingUntil: r.RefreshingUntil.Time(), Rev: r.Rev,
		CreatedAt: r.CreatedAt.Time(), UpdatedAt: r.UpdatedAt.Time(),
	}
	if err := unmarshal(r.Scopes, &c.Scopes); err != nil {
		return ConnectorConnection{}, err
	}
	if err := unmarshal(r.SharedGroups, &c.SharedGroups); err != nil {
		return ConnectorConnection{}, err
	}
	return c, nil
}

func connectionList(rows []sqlcgen.ConnectorConnection, err error) ([]ConnectorConnection, error) {
	if err != nil {
		return nil, err
	}
	out := make([]ConnectorConnection, 0, len(rows))
	for _, r := range rows {
		c, err := readConnection(r, nil)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}
