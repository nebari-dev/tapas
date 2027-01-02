package vault

import (
	"context"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// A connector's shared connections are accounts an admin connected once
// each, for the people in the places each is open to, next to people's own
// connections: a sign-in at the vendor (refreshed and revoked as anyone's)
// or a key the service gave (sent as it is, never refreshed and never sent
// to an authorization server). Each is sealed as people's tokens are, bound
// to its own row, and never returned. Nobody uses one without having chosen
// it, nor before an admin confirmed which account it is.

// SharedConnection is a shared connection as admins and people see it:
// never its credential. Its Subject is empty. ID names its account, Name is
// the admin's name for it and Account what the service called the account
// ("" when it did not say). Credential is store.CredentialOAuth or
// store.CredentialKey, Header the header a key is sent in ("" for
// Authorization: Bearer), Groups whose members may use it ("*" for everyone
// who may use the connector), and Confirmed when an admin said the account
// is the right one (zero before that). Rev is another one once the
// credential is.
type SharedConnection struct {
	Connection
	ID, Rev            string
	Name, Account      string
	Credential, Header string
	Groups             []string
	Confirmed          time.Time
}

// ErrOtherAccount is a new sign-in for a shared connection that is not, or
// not surely, the same account: it would put another account behind what
// people chose and approved. It is added as a shared connection of its own.
var ErrOtherAccount = errors.New("vault: the sign-in is not the account this shared connection is for")

const sharedTable = "shared_connections"

// AddShared stores the tokens of an admin's sign-in, t, as a new shared
// connection to c called name, for groups, which nobody may use before it
// is confirmed (ConfirmShared). As Put, it is store.ErrConflict when c's
// address, endpoints or client are no longer the ones of c.SignInBinding;
// store.ErrExists when c has one of that name. The account is kept as the
// service named it, never as a person's.
func (v *Vault) AddShared(ctx context.Context, actor model.Actor, c connectors.Connector, name string, groups []string, t Tokens) (SharedConnection, error) {
	if t.Access == "" {
		return SharedConnection{}, errors.New("vault: no access token to store")
	}
	return v.addShared(ctx, actor, c, groups, store.SharedConnection{
		ConnectorConnection: store.ConnectorConnection{Scopes: t.Scopes, ExpiresAt: t.Expiry},
		Name:                name, AccountID: t.Identity.ID, AccountName: t.Identity.Name, Credential: store.CredentialOAuth,
	}, t)
}

// AddSharedKey is AddShared for key, which the service gave, sent in header
// ("" for Authorization: Bearer). A name, groups, a key or a header that may
// not be used are a *connectors.FieldError; nothing is stored then.
func (v *Vault) AddSharedKey(ctx context.Context, actor model.Actor, c connectors.Connector, name string, groups []string, key, header string) (SharedConnection, error) {
	if err := errors.Join(connectors.CheckKey(key), connectors.CheckKeyHeader(header)); err != nil {
		return SharedConnection{}, err
	}
	return v.addShared(ctx, actor, c, groups, store.SharedConnection{
		Name: name, Credential: store.CredentialKey, KeyHeader: header,
	}, Tokens{Access: key})
}

func (v *Vault) addShared(ctx context.Context, actor model.Actor, c connectors.Connector, groups []string, row store.SharedConnection, t Tokens) (SharedConnection, error) {
	if err := errors.Join(connectors.CheckSharedName(row.Name), connectors.CheckSharedGroups(groups)); err != nil {
		return SharedConnection{}, err
	}
	row.ConnectorID, row.ConnectedBy, row.Resource, row.Binding, row.Places = c.ID, actor.Person, c.URL, c.SignInBinding, PlacesOf(groups)
	got, err := v.c.DB.SharedConnections().Add(ctx, actor, row, v.sealShared(t))
	return sharedOf(c, got), err
}

func (v *Vault) sealShared(t Tokens) func(string) ([]byte, []byte, error) {
	return func(id string) ([]byte, []byte, error) { return v.sealIn(sharedTable, id, t) }
}

// RenewShared stores the tokens of a new sign-in, t, in c's shared
// connection id, which keeps its id and everything about it. It is
// ErrOtherAccount unless the service named the account at both sign-ins and
// it is the same; store.ErrNotFound when there is no such connection, and
// store.ErrConflict as in AddShared.
func (v *Vault) RenewShared(ctx context.Context, actor model.Actor, c connectors.Connector, id string, t Tokens) error {
	if t.Access == "" {
		return errors.New("vault: no access token to store")
	}
	row, err := v.c.DB.SharedConnections().Get(ctx, c.ID, id)
	if err != nil {
		return err
	}
	if t.Identity.ID == "" || t.Identity.ID != row.AccountID || row.Credential != store.CredentialOAuth {
		return ErrOtherAccount
	}
	row.Scopes, row.ExpiresAt = t.Scopes, t.Expiry
	return v.renewShared(ctx, actor, c, row, t)
}

// RenewSharedKey replaces the key of c's shared connection id with key. A
// key does not say whose it is: nobody may use the connection before an
// admin confirms its account again (ConfirmShared), as for a new one.
func (v *Vault) RenewSharedKey(ctx context.Context, actor model.Actor, c connectors.Connector, id, key string) error {
	if err := connectors.CheckKey(key); err != nil {
		return err
	}
	row, err := v.c.DB.SharedConnections().Get(ctx, c.ID, id)
	if err != nil {
		return err
	}
	if row.Credential != store.CredentialKey {
		return ErrOtherAccount
	}
	return v.renewShared(ctx, actor, c, row, Tokens{Access: key})
}

func (v *Vault) renewShared(ctx context.Context, actor model.Actor, c connectors.Connector, row store.SharedConnection, t Tokens) error {
	row.ConnectorID, row.ConnectedBy, row.Resource, row.Binding = c.ID, actor.Person, c.URL, c.SignInBinding
	_, err := v.c.DB.SharedConnections().Renew(ctx, actor, row, v.sealShared(t))
	return err
}

// ConfirmShared records that actor looked at the account of c's shared
// connection id as it was at rev and lets people choose it.
// store.ErrNotFound without one, store.ErrConflict when its credential was
// replaced since.
func (v *Vault) ConfirmShared(ctx context.Context, actor model.Actor, c connectors.Connector, id, rev string) error {
	_, err := v.c.DB.SharedConnections().Confirm(ctx, actor, c.ID, id, rev)
	return err
}

// SetSharedGroups sets the groups whose members may use c's shared
// connection id; store.ErrNotFound without one, a *connectors.FieldError
// for groups that may not be set.
func (v *Vault) SetSharedGroups(ctx context.Context, actor model.Actor, c connectors.Connector, id string, groups []string) error {
	if err := connectors.CheckSharedGroups(groups); err != nil {
		return err
	}
	_, err := v.c.DB.SharedConnections().SetPlaces(ctx, actor, c.ID, id, PlacesOf(groups))
	return err
}

// DeleteShared removes c's shared connection id: a sign-in's tokens are
// revoked first, as Delete does (best effort); a key has nothing to revoke.
// How revocation went is on the audit row. store.ErrNotFound without one.
func (v *Vault) DeleteShared(ctx context.Context, actor model.Actor, c connectors.Connector, id string) (Ended, error) {
	row, err := v.c.DB.SharedConnections().Get(ctx, c.ID, id)
	if err != nil {
		return Ended{}, err
	}
	out := v.end(ctx, c, heldShared(row))
	return out, v.c.DB.SharedConnections().Delete(ctx, actor, c.ID, id, out.Revoke)
}

// Shared lists c's shared connections by name, those waiting to be
// confirmed included: for admins. SharedFor is a person's list.
func (v *Vault) Shared(ctx context.Context, c connectors.Connector) ([]SharedConnection, error) {
	rows, err := v.c.DB.SharedConnections().ForConnector(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	out := make([]SharedConnection, 0, len(rows))
	for _, row := range rows {
		out = append(out, sharedOf(c, row))
	}
	return out, nil
}

// SharedFor lists the shared connections of c that p, with roles, may use,
// by name.
func (v *Vault) SharedFor(ctx context.Context, c connectors.Connector, caller connectors.Caller) ([]SharedConnection, error) {
	all, err := v.Shared(ctx, c)
	if err != nil {
		return nil, err
	}
	out := make([]SharedConnection, 0, len(all))
	for _, sh := range all {
		if sh.openTo(c, caller) {
			out = append(out, sh)
		}
	}
	return out, nil
}

// openTo reports whether caller may use sh: an admin confirmed it, and
// connectors.MayUseShared. It is asked on every call.
func (sh SharedConnection) openTo(c connectors.Connector, caller connectors.Caller) bool {
	return !sh.Confirmed.IsZero() && connectors.MayUseShared(caller.Principal, caller.Roles, c, sh.Groups)
}

// Choose makes caller's calls to c use the shared connection id, or their
// own account for "", until they choose again. A shared connection they may
// not use is store.ErrNotFound.
func (v *Vault) Choose(ctx context.Context, actor model.Actor, c connectors.Connector, caller connectors.Caller, id string) error {
	if id != "" {
		if _, err := v.sharedFor(ctx, c, caller, id); errors.Is(err, connectors.ErrSharedGone) {
			return store.ErrNotFound
		} else if err != nil {
			return err
		}
	}
	return v.c.DB.SharedConnections().Choose(ctx, actor, c.ID, caller.Principal.ID, id)
}

// Choice is the id of the shared connection subject's calls to c use, which
// they may no longer be allowed or may be gone; "" for their own account.
func (v *Vault) Choice(ctx context.Context, c connectors.Connector, subject string) (string, error) {
	return v.c.DB.SharedConnections().Choice(ctx, c.ID, subject)
}

// TokenVia is the bearer of the connection of c caller's call uses, and
// which one it is: the one pick names, else the one caller chose, else
// their own account. A shared one is used only while caller may use it
// (connectors.MayUseShared, asked on every call), and never for a caller
// that takes the person's own account alone (Caller.OwnOnly). A connection
// that cannot be used is never swapped for another: the answer is then
// connectors.ErrNotConnected, or an error wrapping it that says why.
func (v *Vault) TokenVia(ctx context.Context, c connectors.Connector, caller connectors.Caller, pick connectors.Pick) (string, connectors.Connection, error) {
	w, used, err := v.picked(ctx, c, caller, pick)
	if err != nil {
		return "", used, err
	}
	tok, err := v.token(ctx, c, w)
	return tok, used, err
}

// picked is the connection TokenVia uses. A shared connection's name is
// there only for who may use it.
func (v *Vault) picked(ctx context.Context, c connectors.Connector, caller connectors.Caller, pick connectors.Pick) (which, connectors.Connection, error) {
	subject := caller.Principal.ID
	if subject == "" {
		return which{}, connectors.Connection{}, connectors.ErrNotConnected
	}
	id, named := pick.Pinned()
	switch {
	case caller.OwnOnly && id != "":
		return which{}, connectors.Connection{}, connectors.ErrSharedGone
	case !named && !caller.OwnOnly:
		var err error
		if id, err = v.Choice(ctx, c, subject); err != nil {
			return which{}, connectors.Connection{}, err
		}
	}
	if id == "" {
		return own(subject), connectors.Connection{}, nil
	}
	sh, err := v.sharedFor(ctx, c, caller, id)
	if err != nil {
		return which{}, connectors.Connection{}, err
	}
	return which{shared: id}, sh.used(), nil
}

// sharedFor is c's shared connection id when caller may use it, else
// connectors.ErrSharedGone.
func (v *Vault) sharedFor(ctx context.Context, c connectors.Connector, caller connectors.Caller, id string) (SharedConnection, error) {
	row, err := v.c.DB.SharedConnections().Get(ctx, c.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		return SharedConnection{}, connectors.ErrSharedGone
	}
	if err != nil {
		return SharedConnection{}, err
	}
	if sh := sharedOf(c, row); sh.openTo(c, caller) {
		return sh, nil
	}
	return SharedConnection{}, connectors.ErrSharedGone
}

func (sh SharedConnection) used() connectors.Connection {
	return connectors.Connection{ID: sh.ID, Name: sh.Name, Account: sh.Account, Header: sh.Header}
}

// SharedToken is the bearer of a confirmed shared connection of c that
// works, whoever it is open to, and which it is: for an admin's snapshot of
// c's tools, never for a call. connectors.ErrNotConnected without one.
func (v *Vault) SharedToken(ctx context.Context, c connectors.Connector) (string, connectors.Connection, error) {
	all, err := v.Shared(ctx, c)
	if err != nil {
		return "", connectors.Connection{}, err
	}
	err = connectors.ErrNotConnected
	for _, sh := range all {
		if sh.Confirmed.IsZero() {
			continue
		}
		var tok string
		if tok, err = v.token(ctx, c, which{shared: sh.ID}); err == nil {
			return tok, sh.used(), nil
		}
	}
	return "", connectors.Connection{}, err
}

// InvalidateVia replaces the bearer the connector refused, refused, on the
// connection it came from (used): caller's own, or a shared connection,
// which is only touched while caller may still use it. A refused key is not
// refreshed: it is marked as needing a new one (needs_reauth).
func (v *Vault) InvalidateVia(ctx context.Context, c connectors.Connector, caller connectors.Caller, used connectors.Connection, refused string) error {
	w, _, err := v.picked(ctx, c, caller, connectors.PickPinned(used.ID))
	if err != nil {
		return err
	}
	return v.invalidate(ctx, c, w, refused)
}

// which names a connection to a connector: the person subject's own, or the
// shared connection with the id shared.
type which struct{ subject, shared string }

// own is the person subject's own connection.
func own(subject string) which { return which{subject: subject} }

// held is a connection as stored: a person's own, or a shared one with
// shared set.
type held struct {
	store.ConnectorConnection
	shared *store.SharedConnection
}

func heldShared(row store.SharedConnection) held {
	return held{ConnectorConnection: row.ConnectorConnection, shared: &row}
}

func (h held) which() which {
	if h.shared != nil {
		return which{shared: h.ID}
	}
	return own(h.Subject)
}

// table is the one h's tokens are sealed for.
func (h held) table() string {
	if h.shared != nil {
		return sharedTable
	}
	return table
}

// isKey is a shared connection with a key the service gave.
func (h held) isKey() bool { return h.shared != nil && h.shared.Credential == store.CredentialKey }

// accountID is the id of the account h signed in to, "" when the service did
// not say.
func (h held) accountID() string {
	if h.shared != nil {
		return h.shared.AccountID
	}
	return Account{Team: h.AccountTeam, User: h.AccountUser}.ID()
}

// movedFrom is a shared sign-in made at an authorization server or with a
// client c no longer has: its tokens go nowhere else.
func (h held) movedFrom(c connectors.Connector) bool {
	return h.shared != nil && !h.isKey() && h.shared.Binding != c.SignInBinding
}

// audited is detail with h's id when it is a shared connection.
func (h held) audited(detail map[string]string) map[string]string {
	if h.shared != nil {
		detail["connectionId"] = h.ID
	}
	return detail
}

// tokenRows is what refreshing a connection writes, on the table it is in.
type tokenRows interface {
	ClaimRefresh(ctx context.Context, id, rev string, now, until time.Time) (bool, error)
	SetTokens(ctx context.Context, id, rev string, access, refresh []byte, expires time.Time) (store.ConnectorConnection, error)
	SetStatus(ctx context.Context, id, rev, status string) error
	SetProblem(ctx context.Context, id, rev, status, problem string, at time.Time) error
}

func (v *Vault) rows(h held) tokenRows {
	if h.shared != nil {
		return v.c.DB.SharedConnections()
	}
	return v.c.DB.ConnectorConnections()
}

// usableShared is usable for the shared connection id of c.
func (v *Vault) usableShared(ctx context.Context, c connectors.Connector, id string) (held, error) {
	row, err := v.c.DB.SharedConnections().Get(ctx, c.ID, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && row.ConfirmedAt.IsZero() {
		return held{}, connectors.ErrSharedGone
	}
	if err != nil {
		return held{}, err
	}
	h := heldShared(row)
	if h.status(c) != store.ConnectionActive {
		return h, connectors.ErrSharedLapsed
	}
	return h, nil
}

// status is a shared connection's status for c as it is now: one made for
// another address, server or client needs an admin to connect it again.
func (h held) status(c connectors.Connector) string {
	if h.Resource != c.URL || h.movedFrom(c) {
		return store.ConnectionNeedsReauth
	}
	return h.Status
}

// every is every connection to the connector with id: each person's own, then
// the shared ones.
func (v *Vault) every(ctx context.Context, id string) ([]held, error) {
	mine, err := v.c.DB.ConnectorConnections().ForConnector(ctx, id)
	if err != nil {
		return nil, err
	}
	shared, err := v.c.DB.SharedConnections().ForConnector(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]held, 0, len(mine)+len(shared))
	for _, row := range mine {
		out = append(out, held{ConnectorConnection: row})
	}
	for _, row := range shared {
		out = append(out, heldShared(row))
	}
	return out, nil
}

// signIns is every, without the keys: what was made with the connector's
// OAuth client.
func (v *Vault) signIns(ctx context.Context, id string) ([]held, error) {
	all, err := v.every(ctx, id)
	out := all[:0]
	for _, h := range all {
		if !h.isKey() {
			out = append(out, h)
		}
	}
	return out, err
}

// everyone is the group that stands for everyone who may use a connector.
const everyone = "*"

// PlacesOf is where a shared connection for groups may be used.
func PlacesOf(groups []string) []store.SharedPlace {
	out := make([]store.SharedPlace, 0, len(groups))
	for _, g := range groups {
		if g == everyone {
			out = append(out, store.SharedPlace{Kind: store.PlaceEveryone})
		} else {
			out = append(out, store.SharedPlace{Kind: store.PlaceGroup, Name: g})
		}
	}
	return out
}

// GroupsOf is the groups places names; a place of a kind this version does
// not know is left out, so it opens nothing.
func GroupsOf(places []store.SharedPlace) []string {
	out := []string{}
	for _, p := range places {
		switch p.Kind {
		case store.PlaceEveryone:
			out = append(out, everyone)
		case store.PlaceGroup:
			out = append(out, p.Name)
		}
	}
	return out
}

func sharedOf(c connectors.Connector, row store.SharedConnection) SharedConnection {
	return SharedConnection{
		Connection: Connection{
			ConnectorID: row.ConnectorID, ConnectedBy: row.ConnectedBy, Status: heldShared(row).status(c), Problem: row.Problem,
			ConnectedAt: row.CreatedAt, ProblemAt: row.ProblemAt,
		},
		ID: row.ID, Rev: row.Rev, Name: row.Name, Account: row.AccountName, Credential: row.Credential, Header: row.KeyHeader,
		Groups: GroupsOf(row.Places), Confirmed: row.ConfirmedAt,
	}
}
