package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// SharedConnection is one account at a connector's service that an admin
// connected for other people (00080_shared_connections.sql). Its Subject is
// "". ID names the account: a new credential of the same account keeps it,
// another account is another connection. Name is the admin's for it;
// AccountID and AccountName are what the service said of the account at the
// sign-in, "" when it said nothing. Credential is CredentialOAuth or
// CredentialKey, KeyHeader the header a key is sent in ("" for
// Authorization: Bearer) and Binding the connector's SignInBinding the
// credential was made under. Nobody may use it while ConfirmedAt is zero.
type SharedConnection struct {
	ConnectorConnection
	Name, AccountID, AccountName   string
	Credential, KeyHeader, Binding string
	ConfirmedBy                    string
	ConfirmedAt                    time.Time
	Places                         []SharedPlace
}

// How a shared connection was made: a sign-in at the vendor (OAuth tokens),
// or a key the service gave, which is never refreshed.
const (
	CredentialOAuth = "oauth"
	CredentialKey   = "key"
)

// SharedPlace is somewhere a shared connection may be used: a Kind and,
// for a group, its name.
type SharedPlace struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
}

// The kinds of a SharedPlace. A kind that is none of these grants nothing.
const (
	PlaceEveryone = "everyone"
	PlaceGroup    = "group"
)

// SharedSignIn is what an admin's sign-in makes: a shared connection called
// Name, usable in Places; or, with Connection set, a new credential for the
// shared connection with that id.
type SharedSignIn struct {
	Name       string
	Places     []SharedPlace
	Connection string
}

// SharedConnections is the shared connections' tables. Every change is
// audited on the connector, naming the connection by its id, never its
// credential; refreshes are plumbing and are not.
type SharedConnections struct{ s *Store }

// SharedConnections returns the shared connections' tables.
func (s *Store) SharedConnections() *SharedConnections { return &SharedConnections{s} }

// Add stores c as a new shared connection to c.ConnectorID, not yet
// confirmed; seal gets its id. A connector whose SignInBinding is no longer
// c.Binding is ErrConflict, as in ConnectorConnections.Put, and a name
// another of its shared connections has, letter case aside, is ErrExists.
func (x *SharedConnections) Add(ctx context.Context, actor model.Actor, c SharedConnection, seal sealTokensFunc) (SharedConnection, error) {
	c.ID, c.Rev, c.Status = newID(), newID(), ConnectionActive
	access, refresh, scopes, err := sealedFor(c, seal)
	if err != nil {
		return SharedConnection{}, err
	}
	t := dbtime.From(now())
	return x.change(ctx, actor, "connector.share", c.ConnectorID, c.ID, func(q *sqlcgen.Queries, conn Connector) (any, error) {
		if conn.SignInBinding() != c.Binding {
			return nil, ErrConflict
		}
		all, err := sharedOf(ctx, q, conn.ID)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(all, func(o SharedConnection) bool { return strings.EqualFold(o.Name, c.Name) }) {
			return nil, ErrExists
		}
		if err := q.InsertSharedConnection(ctx, sqlcgen.InsertSharedConnectionParams{
			ID: c.ID, ConnectorID: c.ConnectorID, Name: c.Name, AccountID: c.AccountID, AccountName: c.AccountName,
			Credential: c.Credential, KeyHeader: c.KeyHeader, Binding: c.Binding, ConnectedBy: c.ConnectedBy,
			Resource: c.Resource, AccessSealed: access, RefreshSealed: refresh, Scopes: scopes, Status: c.Status,
			ExpiresAt: nullTime(c.ExpiresAt), Rev: c.Rev, CreatedAt: t, UpdatedAt: t,
		}); err != nil {
			return nil, err
		}
		return map[string]any{"name": c.Name, "account": c.AccountName, "credential": c.Credential, "header": c.KeyHeader, "places": nonNil(c.Places)},
			setPlaces(ctx, q, c.ID, c.Places)
	})
}

// Renew replaces the credential of the shared connection c.ID of
// c.ConnectorID with c's, for the same account: the connection keeps its
// id, its name and its places, and that it was confirmed unless it is a key,
// which does not say whose it is. It is ErrConflict for
// another kind of credential, for another account (c.AccountID), and as in
// Add; ErrNotFound when there is no such connection.
func (x *SharedConnections) Renew(ctx context.Context, actor model.Actor, c SharedConnection, seal sealTokensFunc) (SharedConnection, error) {
	access, refresh, scopes, err := sealedFor(c, seal)
	if err != nil {
		return SharedConnection{}, err
	}
	return x.change(ctx, actor, "connector.share_renew", c.ConnectorID, c.ID, func(q *sqlcgen.Queries, conn Connector) (any, error) {
		if conn.SignInBinding() != c.Binding {
			return nil, ErrConflict
		}
		if _, err := oneShared(ctx, q, conn.ID, c.ID); err != nil {
			return nil, err
		}
		n, err := q.RenewSharedConnection(ctx, sqlcgen.RenewSharedConnectionParams{
			ConnectedBy: c.ConnectedBy, Binding: c.Binding, KeyHeader: c.KeyHeader, Resource: c.Resource,
			AccessSealed: access, RefreshSealed: refresh, Scopes: scopes, Status: ConnectionActive,
			ExpiresAt: nullTime(c.ExpiresAt), Rev: newID(), UpdatedAt: dbtime.From(now()),
			ID: c.ID, ConnectorID: conn.ID, Credential: c.Credential, AccountID: c.AccountID,
		})
		if err == nil && n == 0 {
			err = ErrConflict
		}
		return map[string]any{"credential": c.Credential, "header": c.KeyHeader}, err
	})
}

// Confirm records that actor looked at the account of the shared connection
// id as it was at rev and lets people use it; one already confirmed stays as
// it was. It is ErrConflict when its rev is another: its credential was
// replaced since.
func (x *SharedConnections) Confirm(ctx context.Context, actor model.Actor, connectorID, id, rev string) (SharedConnection, error) {
	return x.change(ctx, actor, "connector.share_confirm", connectorID, id, func(q *sqlcgen.Queries, _ Connector) (any, error) {
		c, err := oneShared(ctx, q, connectorID, id)
		if err != nil {
			return nil, err
		}
		if c.Rev != rev {
			return nil, ErrConflict
		}
		t := now()
		_, err = q.ConfirmSharedConnection(ctx, sqlcgen.ConfirmSharedConnectionParams{
			ConfirmedBy: actor.Person, ConfirmedAt: nullTime(t), UpdatedAt: dbtime.From(t), ID: id, ConnectorID: connectorID,
		})
		return map[string]any{"name": c.Name, "account": c.AccountName}, err
	})
}

// SetPlaces sets where the shared connection id may be used.
func (x *SharedConnections) SetPlaces(ctx context.Context, actor model.Actor, connectorID, id string, places []SharedPlace) (SharedConnection, error) {
	return x.change(ctx, actor, "connector.share_places", connectorID, id, func(q *sqlcgen.Queries, _ Connector) (any, error) {
		if _, err := oneShared(ctx, q, connectorID, id); err != nil {
			return nil, err
		}
		return map[string]any{"places": nonNil(places)}, setPlaces(ctx, q, id, places)
	})
}

// change runs do on the connector with connectorID under its row lock,
// audits action with what do answers and the connection's id, and returns
// the shared connection id as it then is.
func (x *SharedConnections) change(ctx context.Context, actor model.Actor, action, connectorID, id string,
	do func(q *sqlcgen.Queries, conn Connector) (any, error)) (SharedConnection, error) {
	var out SharedConnection
	err := x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		if _, err := q.LockConnector(ctx, connectorID); err != nil {
			return effect{}, err
		}
		conn, err := readConnector(q.GetConnector(ctx, connectorID))
		if err != nil {
			return effect{}, err
		}
		detail, err := do(q, conn)
		if err != nil {
			return effect{}, err
		}
		out, err = oneShared(ctx, q, connectorID, id)
		return effect{audit: connectionAudit(action, conn, "", sharedDetail(id, detail))}, err
	})
	return out, err
}

// sharedDetail is detail (a map, or nil) naming the shared connection id.
func sharedDetail(id string, detail any) map[string]any {
	out := map[string]any{"connectionId": id}
	if m, ok := detail.(map[string]any); ok {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// Delete removes the shared connection id of the connector with connectorID
// (ErrNotFound when there is none) and records it (connector.unshare) with
// how revoking its credential went.
func (x *SharedConnections) Delete(ctx context.Context, actor model.Actor, connectorID, id, revoke string) error {
	return x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		conn, err := readConnector(q.GetConnector(ctx, connectorID))
		if err != nil {
			return effect{}, err
		}
		n, err := q.DeleteSharedConnection(ctx, sqlcgen.DeleteSharedConnectionParams{ID: id, ConnectorID: connectorID})
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrNotFound
		}
		return effect{audit: connectionAudit("connector.unshare", conn, "", sharedDetail(id, map[string]any{"revoke": revoke}))}, nil
	})
}

// ForConnector returns the shared connections of the connector with
// connectorID by name, those not confirmed included.
func (x *SharedConnections) ForConnector(ctx context.Context, connectorID string) ([]SharedConnection, error) {
	return sharedOf(ctx, x.s.q, connectorID)
}

// Get returns the shared connection id of the connector with connectorID,
// or ErrNotFound.
func (x *SharedConnections) Get(ctx context.Context, connectorID, id string) (SharedConnection, error) {
	return oneShared(ctx, x.s.q, connectorID, id)
}

// Choice is the id of the shared connection subject chose for their calls
// to the connector with connectorID, which may be gone since; "" is their
// own account.
func (x *SharedConnections) Choice(ctx context.Context, connectorID, subject string) (string, error) {
	id, err := x.s.q.GetConnectionChoice(ctx, sqlcgen.GetConnectionChoiceParams{ConnectorID: connectorID, Subject: subject})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// Choose records that subject's calls to the connector with connectorID go
// through its shared connection id, or their own account for "". Who may
// choose it is the caller's to check. It is audited (connector.use).
func (x *SharedConnections) Choose(ctx context.Context, actor model.Actor, connectorID, subject, id string) error {
	if subject == "" {
		return ErrNoSubject
	}
	return x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		conn, err := readConnector(q.GetConnector(ctx, connectorID))
		if err != nil {
			return effect{}, err
		}
		if id == "" {
			err = q.DeleteConnectionChoice(ctx, sqlcgen.DeleteConnectionChoiceParams{ConnectorID: connectorID, Subject: subject})
		} else if _, err = oneShared(ctx, q, connectorID, id); err == nil {
			err = q.SetConnectionChoice(ctx, sqlcgen.SetConnectionChoiceParams{ConnectorID: connectorID, Subject: subject, ConnectionID: id, UpdatedAt: dbtime.From(now())})
		}
		return effect{audit: connectionAudit("connector.use", conn, subject, sharedDetail(id, nil))}, err
	})
}

// ClaimRefresh is ConnectorConnections.ClaimRefresh for a shared connection.
func (x *SharedConnections) ClaimRefresh(ctx context.Context, id, rev string, now, until time.Time) (bool, error) {
	n, err := x.s.q.ClaimSharedConnectionRefresh(ctx, sqlcgen.ClaimSharedConnectionRefreshParams{
		RefreshingUntil: dbtime.From(until), ID: id, Rev: rev, RefreshingUntil_2: dbtime.From(now),
	})
	return n == 1, err
}

// SetTokens is ConnectorConnections.SetTokens for a shared connection; it
// answers its id alone.
func (x *SharedConnections) SetTokens(ctx context.Context, id, rev string, access, refresh []byte, expires time.Time) (ConnectorConnection, error) {
	n, err := x.s.q.SetSharedConnectionTokens(ctx, sqlcgen.SetSharedConnectionTokensParams{
		AccessSealed: access, RefreshSealed: refresh, ExpiresAt: nullTime(expires), Status: ConnectionActive,
		Rev: newID(), UpdatedAt: dbtime.From(now()), ID: id, Rev_2: rev,
	})
	if err == nil && n == 0 {
		err = ErrConflict
	}
	return ConnectorConnection{ID: id}, err
}

// SetStatus is ConnectorConnections.SetStatus for a shared connection.
func (x *SharedConnections) SetStatus(ctx context.Context, id, rev, status string) error {
	n, err := x.s.q.SetSharedConnectionStatus(ctx, sqlcgen.SetSharedConnectionStatusParams{Status: status, UpdatedAt: dbtime.From(now()), ID: id, Rev: rev})
	if err == nil && n == 0 {
		err = ErrConflict
	}
	return err
}

// SetProblem is ConnectorConnections.SetProblem for a shared connection.
func (x *SharedConnections) SetProblem(ctx context.Context, id, rev, status, problem string, at time.Time) error {
	n, err := x.s.q.SetSharedConnectionProblem(ctx, sqlcgen.SetSharedConnectionProblemParams{
		Status: status, Problem: problem, ProblemAt: nullTime(at), UpdatedAt: dbtime.From(now()), ID: id, Rev: rev,
	})
	if err == nil && n == 0 {
		err = ErrConflict
	}
	return err
}

// sealedFor is c's tokens sealed for its id, and its scopes as stored.
func sealedFor(c SharedConnection, seal sealTokensFunc) (access, refresh []byte, scopes string, err error) {
	if access, refresh, err = seal(c.ID); err != nil {
		return nil, nil, "", err
	}
	scopes, err = marshal(nonNil(c.Scopes), "[]")
	return access, refresh, scopes, err
}

// setPlaces makes places the ones of the shared connection id.
func setPlaces(ctx context.Context, q *sqlcgen.Queries, id string, places []SharedPlace) error {
	if err := q.DeleteSharedConnectionPlaces(ctx, id); err != nil {
		return err
	}
	seen := map[SharedPlace]bool{}
	for _, p := range places {
		if seen[p] {
			continue
		}
		seen[p] = true
		if err := q.InsertSharedConnectionPlace(ctx, sqlcgen.InsertSharedConnectionPlaceParams{ConnectionID: id, Kind: p.Kind, Place: p.Name}); err != nil {
			return err
		}
	}
	return nil
}

func oneShared(ctx context.Context, q *sqlcgen.Queries, connectorID, id string) (SharedConnection, error) {
	all, err := sharedOf(ctx, q, connectorID)
	if err != nil {
		return SharedConnection{}, err
	}
	i := slices.IndexFunc(all, func(c SharedConnection) bool { return c.ID == id })
	if i < 0 {
		return SharedConnection{}, ErrNotFound
	}
	return all[i], nil
}

func sharedOf(ctx context.Context, q *sqlcgen.Queries, connectorID string) ([]SharedConnection, error) {
	rows, err := q.ListSharedConnections(ctx, connectorID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	places, err := q.ListSharedConnectionPlaces(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	out := make([]SharedConnection, 0, len(rows))
	for _, r := range rows {
		c := SharedConnection{
			ConnectorConnection: ConnectorConnection{
				ID: r.ID, ConnectorID: r.ConnectorID, ConnectedBy: r.ConnectedBy, Resource: r.Resource,
				AccessSealed: r.AccessSealed, RefreshSealed: r.RefreshSealed, Scopes: []string{}, Status: r.Status,
				Problem: r.Problem, ProblemAt: timeOf(r.ProblemAt), ExpiresAt: timeOf(r.ExpiresAt),
				RefreshingUntil: r.RefreshingUntil.Time(), Rev: r.Rev, CreatedAt: r.CreatedAt.Time(), UpdatedAt: r.UpdatedAt.Time(),
			},
			Name: r.Name, AccountID: r.AccountID, AccountName: r.AccountName, Credential: r.Credential, KeyHeader: r.KeyHeader,
			Binding: r.Binding, ConfirmedBy: r.ConfirmedBy, ConfirmedAt: timeOf(r.ConfirmedAt), Places: []SharedPlace{},
		}
		if err := unmarshal(r.Scopes, &c.Scopes); err != nil {
			return nil, err
		}
		for _, p := range places {
			if p.ConnectionID == r.ID {
				c.Places = append(c.Places, SharedPlace{Kind: p.Kind, Name: p.Place})
			}
		}
		out = append(out, c)
	}
	return out, nil
}
