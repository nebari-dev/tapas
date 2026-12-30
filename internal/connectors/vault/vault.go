// Package vault keeps the tokens people's connected accounts gave Tapas:
// it seals them with the gateway's sessions key, bound to their row and
// column (as package registry seals the OAuth client secret), opens them
// for the broker, refreshes them before they expire, and revokes them on
// disconnect. Reaching the authorization server is left to an OAuth
// implementation (package oauth), so this package carries no MCP library.
package vault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/tink-crypto/tink-go/v2/tink"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// Tokens is what an authorization server granted. It never prints: %v and
// slog show [redacted].
type Tokens struct {
	Access, Refresh string
	// Expiry is when Access stops working; zero when the server gave none.
	Expiry time.Time
	// Scopes are what was granted, when the server said.
	Scopes []string
	// Account is the vendor account the person signed in with, as the
	// token endpoint named it in its answer to the code exchange; zero
	// when it named none. A refresh does not change it.
	Account Account
}

// Account is a vendor account: Slack's workspace (team) and user ids. Both
// are set or neither is.
type Account struct{ Team, User string }

const redacted = "[redacted]"

// LogValue keeps tokens out of logs.
func (Tokens) LogValue() slog.Value { return slog.StringValue(redacted) }

// Format keeps tokens out of anything printed with fmt.
func (Tokens) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// Grant is a finished sign-in: the connector and the tokens, ready for Put
// as the connection of the person who signed in.
type Grant struct {
	Connector connectors.Connector
	Tokens    Tokens
	// Revoke revokes a token with the OAuth client the tokens were issued
	// to, which still works when an admin replaced the client meanwhile;
	// nil when the server has no revocation endpoint.
	Revoke RevokeToken
	// Shared is a sign-in an admin started for the connector's shared
	// connection, for Groups (oauth.Service.StartShared).
	Shared bool
	Groups []string
}

// OAuth reaches a connector's authorization server.
type OAuth interface {
	// Refresh trades refresh for new tokens. Every refusal or failure of
	// the vendor is a *connectors.OAuthError: invalid_grant refuses the
	// person's grant, invalid_client or unauthorized_client the client it
	// was made with; any other code may pass.
	Refresh(ctx context.Context, c connectors.Connector, refresh string) (Tokens, error)
	// RevokerFor reads now what revoking c's tokens needs (its revocation
	// endpoint and OAuth client), so they can be revoked with the client
	// they were issued to after c changed or is gone. ErrNoRevocation when
	// the server has no endpoint.
	RevokerFor(ctx context.Context, c connectors.Connector) (RevokeToken, error)
}

// RevokeToken revokes token (RFC 7009); hint is refresh_token or
// access_token.
type RevokeToken func(ctx context.Context, token, hint string) error

// ErrNoRevocation is an authorization server without a revocation endpoint.
var ErrNoRevocation = errors.New("vault: the authorization server has no revocation endpoint")

// Timing of refreshes and revocation.
const (
	// RefreshBefore is how long before it expires an access token is
	// refreshed.
	RefreshBefore = time.Minute
	// ClaimFor is how long one replica holds the right to refresh.
	ClaimFor = 30 * time.Second
	// WaitFor is how long a caller waits for another replica's refresh.
	WaitFor = 10 * time.Second
	// RevokeTimeout bounds revocation, which is best effort.
	RevokeTimeout = 5 * time.Second
	// auditTimeout bounds one audit row written after a revoke.
	auditTimeout = 5 * time.Second
	// CheckEvery is how often a person may ask for a connection to be
	// checked, across replicas.
	CheckEvery = 30 * time.Second
)

// ErrCheckTooSoon is a check asked for within CheckEvery of the last one.
var ErrCheckTooSoon = errors.New("vault: the connection was checked a moment ago")

// Config wires a Vault. DB and Seal are required.
type Config struct {
	DB *store.Store
	// Seal is the gateway's sessions key; it must survive restarts.
	Seal tink.AEAD
	// OAuth refreshes and revokes; nil refreshes nothing (an expired token
	// needs connecting again) and revokes nothing.
	OAuth OAuth
	// Now is the clock; nil is the real one.
	Now func() time.Time
	// Poll is how often a waiting caller looks for another replica's
	// refresh; zero is 100ms.
	Poll time.Duration
}

// Vault is the connected accounts' tokens.
type Vault struct {
	c Config

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// New returns the vault over c. It panics without c.DB or c.Seal.
func New(c Config) *Vault {
	if c.DB == nil || c.Seal == nil {
		panic("vault.New: Config.DB and Config.Seal are required")
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Poll == 0 {
		c.Poll = 100 * time.Millisecond
	}
	return &Vault{c: c, locks: map[string]*sync.Mutex{}}
}

var _ connectors.TokenSource = (*Vault)(nil)

const table = "connector_connections"

func ad(id, column string) []byte { return connectors.SealContext(table, id, column) }

func (v *Vault) seal(id string, t Tokens) (access, refresh []byte, err error) {
	if access, err = v.c.Seal.Encrypt([]byte(t.Access), ad(id, "access_sealed")); err != nil {
		return nil, nil, err
	}
	if t.Refresh == "" {
		return access, nil, nil
	}
	refresh, err = v.c.Seal.Encrypt([]byte(t.Refresh), ad(id, "refresh_sealed"))
	return access, refresh, err
}

// open is the clear token in sealed, sealed for column of the row with id;
// "" for none.
func (v *Vault) open(id, column string, sealed []byte) (string, error) {
	if sealed == nil {
		return "", nil
	}
	b, err := v.c.Seal.Decrypt(sealed, ad(id, column))
	if err != nil {
		return "", errors.New("vault: a stored token does not open with this gateway's sessions key")
	}
	return string(b), nil
}

// Put stores t as the person subject's own connection to c, replacing any
// there was; with no subject nothing is stored. actor connected it. When
// c's address, endpoints or client are no longer the ones of
// c.SignInBinding (an admin moved it while the tokens were obtained)
// nothing is stored and the error is store.ErrConflict.
func (v *Vault) Put(ctx context.Context, actor model.Actor, c connectors.Connector, subject string, t Tokens) error {
	if t.Access == "" {
		return errors.New("vault: no access token to store")
	}
	_, err := v.c.DB.ConnectorConnections().Put(ctx, actor, store.ConnectorConnection{
		ConnectorID: c.ID, Subject: subject, ConnectedBy: actor.Person, Resource: c.URL, Scopes: t.Scopes, ExpiresAt: t.Expiry,
		AccountTeam: t.Account.Team, AccountUser: t.Account.User,
	}, c.SignInBinding, func(id string) ([]byte, []byte, error) { return v.seal(id, t) })
	return err
}

// Token is the access token of subject's connection to c, refreshed first
// when it expires within RefreshBefore. An error wrapping
// connectors.ErrNotConnected means there is no usable connection: none, one
// for another address, one that needs connecting again, or no subject.
func (v *Vault) Token(ctx context.Context, c connectors.Connector, subject string) (string, error) {
	return v.token(ctx, c, own(subject))
}

// token is the access token of w's connection to c, refreshed first when
// it expires within RefreshBefore.
func (v *Vault) token(ctx context.Context, c connectors.Connector, w which) (string, error) {
	row, err := v.usable(ctx, c, w)
	if err != nil {
		return "", err
	}
	if v.fresh(row) {
		return v.open(row.ID, "access_sealed", row.AccessSealed)
	}
	return v.refresh(ctx, c, row, "")
}

// Invalidate refreshes subject's connection to c because the connector
// refused bearer; nothing is done when the stored token is already
// another one.
func (v *Vault) Invalidate(ctx context.Context, c connectors.Connector, subject, bearer string) error {
	return v.invalidate(ctx, c, own(subject), bearer)
}

// invalidate refreshes w's connection to c because the connector refused
// bearer, as Invalidate.
func (v *Vault) invalidate(ctx context.Context, c connectors.Connector, w which, bearer string) error {
	row, err := v.usable(ctx, c, w)
	if err != nil {
		return err
	}
	_, err = v.refresh(ctx, c, row, bearer)
	return err
}

// Check tries subject's connection to c with the vendor now, whatever state
// it is in, and records how it went (as a refresh does), so its state is
// the vendor's latest answer. At most one check per connection per
// CheckEvery (ErrCheckTooSoon). Without a connection for c's address it is
// ErrNotConnected. A connection without a refresh token whose access token
// has not expired is left as it is: there is nothing to try it with. A
// refusal or failure of the vendor is recorded, not returned.
func (v *Vault) Check(ctx context.Context, c connectors.Connector, subject string) error {
	conns := v.c.DB.ConnectorConnections()
	row, err := conns.Get(ctx, c.ID, subject)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return connectors.ErrNotConnected
	case err != nil:
		return err
	case row.Resource != c.URL:
		return connectors.ErrNotConnected
	}
	now := v.c.Now()
	won, err := conns.ClaimCheck(ctx, row.ID, now, now.Add(-CheckEvery))
	if err != nil {
		return err
	}
	if !won {
		return ErrCheckTooSoon
	}
	if row.RefreshSealed == nil && v.fresh(row) {
		return nil
	}
	won, err = conns.ClaimRefresh(ctx, row.ID, row.Rev, now, now.Add(ClaimFor))
	if err != nil || !won {
		// Another replica is refreshing it now, and records how it went.
		return err
	}
	_, err = v.renew(ctx, c, row)
	if errors.Is(err, connectors.ErrNotConnected) || errors.Is(err, connectors.ErrUnavailable) || errors.Is(err, store.ErrConflict) {
		return nil
	}
	return err
}

// which names a connection to a connector: the person subject's own, or
// (shared) the connector's shared connection.
type which struct {
	subject string
	shared  bool
}

// own is the person subject's own connection.
func own(subject string) which { return which{subject: subject} }

// whichOf names row's connection.
func whichOf(row store.ConnectorConnection) which {
	return which{subject: row.Subject, shared: row.Shared}
}

// read is w's connection to c, or store.ErrNotFound.
func (v *Vault) read(ctx context.Context, c connectors.Connector, w which) (store.ConnectorConnection, error) {
	if w.shared {
		return v.c.DB.ConnectorConnections().Shared(ctx, c.ID)
	}
	return v.c.DB.ConnectorConnections().Get(ctx, c.ID, w.subject)
}

// usable is w's connection to c when it may be used: issued for c's
// address and not waiting to be connected again.
func (v *Vault) usable(ctx context.Context, c connectors.Connector, w which) (store.ConnectorConnection, error) {
	row, err := v.read(ctx, c, w)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return row, connectors.ErrNotConnected
	case err != nil:
		return row, err
	}
	// A token is only ever sent to the address it was issued for.
	switch {
	case row.Resource != c.URL:
		return row, connectors.ErrNotConnected
	case row.Status == store.ConnectionActive:
		return row, nil
	}
	return row, whyNotUsable(row)
}

// whyNotUsable is why row, which needs connecting again, cannot be used:
// ErrClientChanged when it was refused for its client, ErrNotConnected
// otherwise. A connector whose client is marked rejected changes neither:
// the mark is a warning for admins.
func whyNotUsable(row store.ConnectorConnection) error {
	if row.Problem == store.ProblemClientRejected {
		return connectors.ErrClientChanged
	}
	return connectors.ErrNotConnected
}

func (v *Vault) fresh(row store.ConnectorConnection) bool {
	return row.ExpiresAt.IsZero() || row.ExpiresAt.After(v.c.Now().Add(RefreshBefore))
}

// lock is the in-process lock of the connection with id, so callers on one
// replica refresh it once.
func (v *Vault) lock(id string) *sync.Mutex {
	v.mu.Lock()
	defer v.mu.Unlock()
	l, ok := v.locks[id]
	if !ok {
		l = &sync.Mutex{}
		v.locks[id] = l
	}
	return l
}

// refresh gets row's connection a new access token, unless the one stored
// is already fresh and not refused (refused is the bearer a connector
// refused, "" for none). One replica refreshes at a time (the database
// claim); the others wait for its result for up to WaitFor.
func (v *Vault) refresh(ctx context.Context, c connectors.Connector, row store.ConnectorConnection, refused string) (string, error) {
	l := v.lock(row.ID)
	l.Lock()
	defer l.Unlock()
	// The wait is bounded by the real clock, whatever Now says.
	deadline := time.Now().Add(WaitFor)
	for {
		cur, err := v.usable(ctx, c, whichOf(row))
		if err != nil {
			return "", err
		}
		access, err := v.open(cur.ID, "access_sealed", cur.AccessSealed)
		if err != nil {
			return "", err
		}
		if access != refused && v.fresh(cur) && (cur.Rev != row.Rev || refused != "") {
			return access, nil
		}
		now := v.c.Now()
		won, err := v.c.DB.ConnectorConnections().ClaimRefresh(ctx, cur.ID, cur.Rev, now, now.Add(ClaimFor))
		if err != nil {
			return "", err
		}
		if won {
			return v.renew(ctx, c, cur)
		}
		if !time.Now().Before(deadline) {
			return "", errors.New("vault: another replica is still refreshing the token")
		}
		row = cur
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(v.c.Poll):
		}
	}
}

// renew refreshes row's tokens, holding its claim. A refusal for good, or
// no refresh token, marks it needs_reauth.
func (v *Vault) renew(ctx context.Context, c connectors.Connector, row store.ConnectorConnection) (string, error) {
	conns := v.c.DB.ConnectorConnections()
	refresh, err := v.open(row.ID, "refresh_sealed", row.RefreshSealed)
	if err != nil {
		return "", v.release(ctx, row, err)
	}
	if refresh == "" || v.c.OAuth == nil {
		return "", v.needsReauth(ctx, c, row, store.ProblemNoRefreshToken)
	}
	t, err := v.c.OAuth.Refresh(ctx, c, refresh)
	switch {
	case connectors.IsInvalidGrant(err):
		return "", v.needsReauth(ctx, c, row, store.ProblemInvalidGrant)
	case connectors.IsClientRejected(err):
		return "", v.needsReauth(ctx, c, row, store.ProblemClientRejected)
	}
	var oe *connectors.OAuthError
	if errors.As(err, &oe) {
		return "", v.unavailable(ctx, row, err)
	}
	if err != nil {
		return "", v.release(ctx, row, err)
	}
	if t.Access == "" {
		return "", v.release(ctx, row, errors.New("vault: the refresh gave no access token"))
	}
	if t.Refresh == "" {
		t.Refresh = refresh
	}
	access, sealedRefresh, err := v.seal(row.ID, t)
	if err != nil {
		return "", v.release(ctx, row, err)
	}
	if _, err := conns.SetTokens(ctx, row.ID, row.Rev, access, sealedRefresh, t.Expiry); err != nil {
		// errors.Is(err, store.ErrConflict): the person connected again
		// meanwhile; that newer connection stays.
		return "", err
	}
	return t.Access, nil
}

// release gives up row's refresh claim after a failure that may pass, and
// returns err.
func (v *Vault) release(ctx context.Context, row store.ConnectorConnection, err error) error {
	if rerr := v.c.DB.ConnectorConnections().SetStatus(ctx, row.ID, row.Status); rerr != nil && !errors.Is(rerr, store.ErrNotFound) {
		slog.Error("release a connector token's refresh claim", "err", rerr)
	}
	return err
}

// unavailable records on row that the vendor failed its refresh in a way
// that may pass (err), releases the claim, and answers ErrUnavailable. A
// row that needs connecting again (a Check tries those too) keeps its
// status and problem: the vendor said nothing new about the grant.
func (v *Vault) unavailable(ctx context.Context, row store.ConnectorConnection, err error) error {
	if row.Status != store.ConnectionActive {
		return v.release(ctx, row, fmt.Errorf("%w: %w", connectors.ErrUnavailable, err))
	}
	serr := v.c.DB.ConnectorConnections().SetProblem(ctx, row.ID, row.Status, store.ProblemUnavailable, v.c.Now())
	if serr != nil && !errors.Is(serr, store.ErrNotFound) {
		slog.Error("record a connector refresh that failed", "err", serr)
	}
	return fmt.Errorf("%w: %w", connectors.ErrUnavailable, err)
}

// needsReauth marks row as needing connecting again, audits why (a code,
// never a token) and answers not connected.
func (v *Vault) needsReauth(ctx context.Context, c connectors.Connector, row store.ConnectorConnection, reason string) error {
	err := v.c.DB.ConnectorConnections().SetProblem(ctx, row.ID, store.ConnectionNeedsReauth, reason, v.c.Now())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	actor, via := store.ActorStrings(model.Actor{System: model.SystemGateway})
	detail, _ := json.Marshal(map[string]string{"reason": reason})
	if err := v.c.DB.Audit().Append(ctx, store.AuditEvent{
		Actor: actor, Via: via, Action: "connector.refresh_failed", ObjectKind: "connector", ObjectName: c.Slug,
		ObjectID: c.ID, ObjectOwner: row.Subject, Allowed: true, Detail: detail,
	}); err != nil {
		return err
	}
	if reason == store.ProblemClientRejected {
		row.Problem = reason
		return v.clientRejected(ctx, c, row)
	}
	return fmt.Errorf("%w: %s", connectors.ErrNotConnected, reason)
}

// clientRejected follows row being refused for its client: when every
// connection to c (two or more) now is, the vendor refuses c's client
// itself, which marks c's client rejected for admins (only a pasted client,
// only while c's rev is the one read; store.Connectors.ClientRejected). It
// answers what whyNotUsable does.
func (v *Vault) clientRejected(ctx context.Context, c connectors.Connector, row store.ConnectorConnection) error {
	all, err := v.c.DB.ConnectorConnections().ForConnector(ctx, c.ID)
	if err != nil {
		return err
	}
	every := len(all) >= 2
	for _, r := range all {
		every = every && r.Problem == store.ProblemClientRejected
	}
	if every {
		if err := v.c.DB.Connectors().ClientRejected(ctx, model.Actor{System: model.SystemGateway}, c.ID, c.Rev); err != nil {
			return err
		}
	}
	return whyNotUsable(row)
}

// Delete disconnects subject from c: it revokes the refresh token, then the
// access token, at the authorization server (best effort, RevokeTimeout),
// then deletes the connection whatever revocation said. How revocation went
// is on the audit row. Without a connection it is ErrNotConnected.
func (v *Vault) Delete(ctx context.Context, actor model.Actor, c connectors.Connector, subject string) error {
	row, err := v.c.DB.ConnectorConnections().Get(ctx, c.ID, subject)
	if errors.Is(err, store.ErrNotFound) {
		return connectors.ErrNotConnected
	}
	if err != nil {
		return err
	}
	rt, rtErr := v.revokerFor(ctx, c)
	outcome := v.revoke(ctx, c, row, rt, rtErr)
	err = v.c.DB.ConnectorConnections().Delete(ctx, actor, c.ID, subject, map[string]string{"revoke": outcome})
	if errors.Is(err, store.ErrNotFound) {
		return connectors.ErrNotConnected
	}
	return err
}

// Revoker reads every connection to c, its shared one included, as c is
// before a change that deletes them all (c removed, or its address,
// endpoints or client changed). The func it returns is run once that change
// is saved: it revokes each token read, as Delete does (best effort), and
// puts each person's disconnect, and the shared connection's removal, on
// the audit log with how revocation went. Each revoke and each audit row is
// bounded on its own and runs on after the request has ended. The rows are the change's to
// delete, in its own transaction.
func (v *Vault) Revoker(ctx context.Context, c connectors.Connector) (func(context.Context, model.Actor), error) {
	rows, err := v.c.DB.ConnectorConnections().ForConnector(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	switch shared, err := v.c.DB.ConnectorConnections().Shared(ctx, c.ID); {
	case err == nil:
		rows = append(rows, shared)
	case !errors.Is(err, store.ErrNotFound):
		return nil, err
	}
	var rt RevokeToken
	var rtErr error
	if len(rows) > 0 {
		rt, rtErr = v.revokerFor(ctx, c)
	}
	return func(ctx context.Context, actor model.Actor) {
		who, via := store.ActorStrings(actor)
		for _, row := range rows {
			detail, _ := json.Marshal(map[string]string{"revoke": v.revoke(ctx, c, row, rt, rtErr)})
			action := "connector.disconnect"
			if row.Shared {
				action = "connector.unshare"
			}
			actx, cancel := afterRequest(ctx, auditTimeout)
			err := v.c.DB.Audit().Append(actx, store.AuditEvent{
				Actor: who, Via: via, Action: action, ObjectKind: "connector", ObjectName: c.Slug,
				ObjectID: c.ID, ObjectOwner: row.Subject, Allowed: true, Detail: detail,
			})
			cancel()
			if err != nil {
				slog.Error("audit a connector disconnect", "connector", c.Slug, "err", err)
			}
		}
	}, nil
}

// revokerFor is what revokes c's tokens with c's OAuth client as it is now;
// nil without OAuth.
func (v *Vault) revokerFor(ctx context.Context, c connectors.Connector) (RevokeToken, error) {
	if v.c.OAuth == nil {
		return nil, nil
	}
	return v.c.OAuth.RevokerFor(ctx, c)
}

// revoke revokes row's tokens with rt (from revokerFor, which failed with
// rtErr) and says how it went: ok, failed, none (the server has no
// revocation endpoint) or skipped (no OAuth, a key the service gave, which
// is never sent to an authorization server, a token for another address,
// or one that does not open).
func (v *Vault) revoke(ctx context.Context, c connectors.Connector, row store.ConnectorConnection, rt RevokeToken, rtErr error) string {
	if rt == nil && rtErr == nil || row.Resource != c.URL || row.Credential == store.CredentialKey {
		return "skipped"
	}
	access, err := v.open(row.ID, "access_sealed", row.AccessSealed)
	if err != nil {
		return "skipped"
	}
	refresh, err := v.open(row.ID, "refresh_sealed", row.RefreshSealed)
	if err != nil {
		return "skipped"
	}
	return revokeTokens(ctx, c.Slug, rt, rtErr, refresh, access)
}

// revokeTokens revokes refresh, then access, with rt (which failed with
// rtErr), skipping an empty one, within RevokeTimeout and whether or not
// ctx has ended. It says how it went: ok, failed or none.
func revokeTokens(ctx context.Context, slug string, rt RevokeToken, rtErr error, refresh, access string) string {
	switch {
	case errors.Is(rtErr, ErrNoRevocation):
		return "none"
	case rtErr != nil:
		slog.Warn("revoke a connector token", "connector", slug, "err", rtErr)
		return "failed"
	}
	ctx, cancel := afterRequest(ctx, RevokeTimeout)
	defer cancel()
	outcome := "ok"
	for _, t := range []struct{ token, hint string }{{refresh, "refresh_token"}, {access, "access_token"}} {
		if t.token == "" {
			continue
		}
		err := rt(ctx, t.token, t.hint)
		switch {
		case errors.Is(err, ErrNoRevocation):
			return "none"
		case err != nil:
			slog.Warn("revoke a connector token", "connector", slug, "err", err)
			outcome = "failed"
		}
	}
	return outcome
}

// Connection is a connection as people and admins see it: never a token.
// Problem is why the last exchange with the vendor failed ("" while it
// works; a store.Problem constant) and ProblemAt when.
type Connection struct {
	ConnectorID, Subject, ConnectedBy, Status, Problem string
	ConnectedAt, ProblemAt                             time.Time
	// UseShared is the person's choice that their calls use the
	// connector's shared connection instead of this one.
	UseShared bool
}

func view(rows []store.ConnectorConnection, err error) ([]Connection, error) {
	if err != nil {
		return nil, err
	}
	out := make([]Connection, 0, len(rows))
	for _, r := range rows {
		out = append(out, Connection{
			ConnectorID: r.ConnectorID, Subject: r.Subject, ConnectedBy: r.ConnectedBy, Status: r.Status, ConnectedAt: r.CreatedAt,
			Problem: r.Problem, ProblemAt: r.ProblemAt, UseShared: r.UseShared,
		})
	}
	return out, nil
}

// ForSubject is subject's connections.
func (v *Vault) ForSubject(ctx context.Context, subject string) ([]Connection, error) {
	return view(v.c.DB.ConnectorConnections().ForSubject(ctx, subject))
}

// ForConnector is every connection to the connector with id.
func (v *Vault) ForConnector(ctx context.Context, id string) ([]Connection, error) {
	return view(v.c.DB.ConnectorConnections().ForConnector(ctx, id))
}

// RunStateJanitor deletes expired OAuth sign-ins every interval until ctx
// ends.
func RunStateJanitor(ctx context.Context, db *store.Store, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := db.ConnectorConnections().SweepOAuthStates(ctx, time.Now()); err != nil && ctx.Err() == nil {
				slog.Warn("sweep connector sign-ins", "err", err)
			}
		}
	}
}

// Discard revokes the tokens of a sign-in that is not kept as a connection
// (the person may no longer connect, or the connector changed during the
// exchange), with g.Revoke, so the refresh token does not stay live at the
// vendor. Best effort, as Delete; it runs on even when the request has
// ended, and logs how it went.
func (v *Vault) Discard(ctx context.Context, g Grant) {
	outcome := "none"
	if g.Revoke != nil {
		outcome = revokeTokens(ctx, g.Connector.Slug, g.Revoke, nil, g.Tokens.Refresh, g.Tokens.Access)
	}
	slog.Info("connector.sign_in_discarded", "connector", g.Connector.Slug, "revoke", outcome)
}

// afterRequest is ctx without its cancellation, bounded by d. Revocation
// and its audit rows run after the change that dropped the tokens, and
// nothing retries them, so the request ending (a closed tab) must not cut
// them short.
func afterRequest(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), d)
}
