package vault_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// member is someone signed in, in groups, calling for themselves.
func member(id string, groups ...string) connectors.Caller {
	return connectors.Caller{Principal: authz.Principal{ID: id, Groups: groups}, Roles: []authz.Role{authz.RoleMember}}
}

// shareable is f's connector, on and usable by every member, so only the
// shared connection's own groups decide who may use it.
func (f *fixture) shareable() connectors.Connector {
	c := f.conn
	c.Enabled, c.AllowedGroups = true, []string{"*"}
	return c
}

// tokenVia is what TokenVia answers caller for c, failing the test on an
// error that is not ErrNotConnected.
func (f *fixture) tokenVia(t *testing.T, c connectors.Connector, caller connectors.Caller) (string, connectors.Via, bool) {
	t.Helper()
	tok, via, err := f.v.TokenVia(ctx, c, caller)
	if errors.Is(err, connectors.ErrNotConnected) {
		return "", via, false
	}
	if err != nil {
		t.Fatalf("TokenVia(%s) = %v", caller.Principal.ID, err)
	}
	return tok, via, true
}

// A shared key is sealed at rest and given, with the header the admin
// named, only to someone in one of the groups it is shared with.
func TestASharedKeyIsSealedAndGivenOnlyToItsGroups(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	if err := f.v.PutSharedKey(ctx, alice, c, []string{"/org/ds"}, "key-sentinel-1", "X-Api-Key"); err != nil {
		t.Fatal(err)
	}
	row, err := f.db.ConnectorConnections().Shared(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(row.AccessSealed, []byte("sentinel")) || row.RefreshSealed != nil {
		t.Fatal("the key is readable in the table")
	}
	tok, via, ok := f.tokenVia(t, c, member("bob", "/org/ds"))
	if !ok || tok != "key-sentinel-1" || !via.Shared || via.Header != "X-Api-Key" {
		t.Fatalf("TokenVia(bob) = %q, %+v, %v", tok, via, ok)
	}
	for _, caller := range []connectors.Caller{
		member("carol", "/org/ml"), // not in the groups
		member("", "/org/ds"),      // nobody signed in
	} {
		if tok, _, ok := f.tokenVia(t, c, caller); ok {
			t.Errorf("TokenVia(%q) = %q, want not connected", caller.Principal.ID, tok)
		}
	}
	// A connector the person may not use gives them nothing, shared or not.
	closed := c
	closed.AllowedGroups = []string{"/org/ml"}
	if tok, _, ok := f.tokenVia(t, closed, member("bob", "/org/ds")); ok {
		t.Fatalf("TokenVia on a connector bob may not use = %q", tok)
	}
	// Leaving the group ends access at the next call.
	if tok, _, ok := f.tokenVia(t, c, member("bob")); ok {
		t.Fatalf("TokenVia after bob left the group = %q", tok)
	}
	// A key is only ever sent to the address it was given for.
	moved := c
	moved.URL = "https://elsewhere.example.org/mcp"
	if tok, _, ok := f.tokenVia(t, moved, member("bob", "/org/ds")); ok {
		t.Fatalf("TokenVia for a moved connector = %q", tok)
	}
}

// A shared key and its header are checked before anything is stored.
func TestASharedKeyIsCheckedBeforeItIsStored(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	for _, tc := range []struct{ key, header, field string }{
		{"k", "Authorization", "header"},
		{"k", "Host", "header"},
		{"line\r\nbreak", "", "key"},
		{"", "", "key"},
	} {
		err := f.v.PutSharedKey(ctx, alice, c, []string{"/org/ds"}, tc.key, tc.header)
		var fe *connectors.FieldError
		if !errors.As(err, &fe) || fe.Field != tc.field {
			t.Errorf("PutSharedKey(%q, %q) = %v, want a field error on %s", tc.key, tc.header, err, tc.field)
		}
	}
	err := f.v.PutSharedKey(ctx, alice, c, []string{"has space"}, "k", "")
	var fe *connectors.FieldError
	if !errors.As(err, &fe) || fe.Field != "groups" {
		t.Fatalf("PutSharedKey with a bad group = %v", err)
	}
	if _, err := f.db.ConnectorConnections().Shared(ctx, c.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a refused key was stored: %v", err)
	}
}

// Someone with their own connection keeps using it until they choose the
// shared one; and whichever they chose, a connection that stopped working
// is not swapped for the other.
func TestOwnOrSharedIsThePersonsChoice(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	f.put(t, "bob", vault.Tokens{Access: "own-1", Refresh: "own-r", Expiry: time.Now().Add(time.Hour)})
	bob := member("bob", "/org/ds")
	if tok, via, ok := f.tokenVia(t, c, bob); !ok || tok != "own-1" || via.Shared {
		t.Fatalf("before any shared connection TokenVia = %q, %+v, %v", tok, via, ok)
	}
	if err := f.v.PutSharedKey(ctx, alice, c, []string{"/org/ds"}, "team-key", ""); err != nil {
		t.Fatal(err)
	}
	if tok, via, ok := f.tokenVia(t, c, bob); !ok || tok != "own-1" || via.Shared {
		t.Fatalf("a shared connection appeared and bob's calls moved to it: %q, %+v, %v", tok, via, ok)
	}
	if err := f.v.SetUseShared(ctx, alice, c, "bob", true); err != nil {
		t.Fatal(err)
	}
	if tok, via, ok := f.tokenVia(t, c, bob); !ok || tok != "team-key" || !via.Shared || via.Header != "" {
		t.Fatalf("after choosing the shared one TokenVia = %q, %+v, %v", tok, via, ok)
	}
	// Out of the groups, only bob's own connection is his to use.
	if tok, via, ok := f.tokenVia(t, c, member("bob")); !ok || tok != "own-1" || via.Shared {
		t.Fatalf("out of the groups TokenVia = %q, %+v, %v", tok, via, ok)
	}

	// The shared key stops working: bob chose it, so he is not connected,
	// and his own account is not used in its place.
	row, err := f.db.ConnectorConnections().Shared(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.ConnectorConnections().SetStatus(ctx, row.ID, store.ConnectionNeedsReauth); err != nil {
		t.Fatal(err)
	}
	if tok, _, ok := f.tokenVia(t, c, bob); ok {
		t.Fatalf("with the shared key refused TokenVia = %q, want not connected", tok)
	}

	// Back on his own, which stops working: the shared one is not used.
	if err := f.v.PutSharedKey(ctx, alice, c, []string{"/org/ds"}, "team-key-2", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.v.SetUseShared(ctx, alice, c, "bob", false); err != nil {
		t.Fatal(err)
	}
	own, err := f.db.ConnectorConnections().Get(ctx, c.ID, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.ConnectorConnections().SetStatus(ctx, own.ID, store.ConnectionNeedsReauth); err != nil {
		t.Fatal(err)
	}
	if tok, _, ok := f.tokenVia(t, c, bob); ok {
		t.Fatalf("with his own connection refused TokenVia = %q, want not connected", tok)
	}

	// Without a connection of their own, there is nothing to choose.
	if err := f.v.SetUseShared(ctx, alice, c, "carol", true); !errors.Is(err, connectors.ErrNotConnected) {
		t.Fatalf("SetUseShared without a connection = %v, want ErrNotConnected", err)
	}
	if tok, via, ok := f.tokenVia(t, c, member("carol", "/org/ds")); !ok || tok != "team-key-2" || !via.Shared {
		t.Fatalf("carol, with only the shared one, TokenVia = %q, %+v, %v", tok, via, ok)
	}
}

// A shared sign-in is refreshed as anyone's, and a token the connector
// refused is replaced on the shared connection, not on the caller's own.
func TestASharedSignInRefreshesItself(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	f.put(t, "bob", vault.Tokens{Access: "own-1", Refresh: "own-r", Expiry: time.Now().Add(time.Hour)})
	if err := f.v.PutShared(ctx, alice, c, []string{"/org/ds"}, vault.Tokens{Access: "team-1", Refresh: "team-r", Expiry: time.Now().Add(30 * time.Second),
		Account: vault.Account{Team: "T1", User: "U1"}}); err != nil {
		t.Fatal(err)
	}
	carol := member("carol", "/org/ds")
	tok, via, ok := f.tokenVia(t, c, carol)
	if !ok || tok != "access-1" || !via.Shared || f.oauth.refreshCount() != 1 || f.oauth.refreshes[0] != "team-r" {
		t.Fatalf("TokenVia = %q, %+v, %v after refreshes %v", tok, via, ok, f.oauth.refreshes)
	}
	if err := f.v.InvalidateVia(ctx, c, carol, via, tok); err != nil {
		t.Fatal(err)
	}
	if tok, _, _ := f.tokenVia(t, c, carol); tok != "access-2" {
		t.Fatalf("after the shared token was refused TokenVia = %q, want access-2", tok)
	}
	if got, err := f.v.Token(ctx, c, "bob"); err != nil || got != "own-1" {
		t.Fatalf("bob's own token = %q, %v; want it untouched", got, err)
	}
	// A shared account is no person: a vendor account never maps to it.
	if rows, err := f.db.ConnectorConnections().ForAccount(ctx, c.ID, "T1", "U1"); err != nil || len(rows) != 0 {
		t.Fatalf("ForAccount = %+v, %v", rows, err)
	}
	sh, err := f.v.Shared(ctx, c)
	if err != nil || sh.Credential != store.CredentialOAuth || sh.ConnectedBy != "alice" || len(sh.Groups) != 1 || sh.Status != store.ConnectionActive {
		t.Fatalf("Shared = %+v, %v", sh, err)
	}
}

// A key the connector refuses is marked as needing a new one; it is never
// refreshed.
func TestARefusedSharedKeyNeedsReplacing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	if err := f.v.PutSharedKey(ctx, alice, c, []string{"/org/ds"}, "team-key", ""); err != nil {
		t.Fatal(err)
	}
	bob := member("bob", "/org/ds")
	_, via, _ := f.tokenVia(t, c, bob)
	if err := f.v.InvalidateVia(ctx, c, bob, via, "team-key"); !errors.Is(err, connectors.ErrNotConnected) {
		t.Fatalf("InvalidateVia of a key = %v, want ErrNotConnected", err)
	}
	if f.oauth.refreshCount() != 0 {
		t.Fatal("a key was refreshed")
	}
	if sh, err := f.v.Shared(ctx, c); err != nil || sh.Status != store.ConnectionNeedsReauth {
		t.Fatalf("Shared = %+v, %v; want needs_reauth", sh, err)
	}
	// Replacing it puts everyone back, and keeps what uses it working.
	if err := f.v.PutSharedKey(ctx, alice, c, []string{"/org/ds"}, "team-key-2", ""); err != nil {
		t.Fatal(err)
	}
	if tok, via, ok := f.tokenVia(t, c, bob); !ok || tok != "team-key-2" || !via.Shared {
		t.Fatalf("after replacing the key TokenVia = %q, %+v, %v", tok, via, ok)
	}
}

// The groups change on their own, at once for everyone's next call.
func TestSharedGroupsChange(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	if err := f.v.SetSharedGroups(ctx, alice, c, []string{"/org/ml"}); !errors.Is(err, connectors.ErrNotConnected) {
		t.Fatalf("SetSharedGroups without a shared connection = %v, want ErrNotConnected", err)
	}
	if err := f.v.PutSharedKey(ctx, alice, c, []string{"/org/ds"}, "team-key", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.v.SetSharedGroups(ctx, alice, c, []string{"/org/ml"}); err != nil {
		t.Fatal(err)
	}
	if tok, _, ok := f.tokenVia(t, c, member("bob", "/org/ds")); ok {
		t.Fatalf("bob, whose group was taken off, TokenVia = %q", tok)
	}
	if _, _, ok := f.tokenVia(t, c, member("carol", "/org/ml")); !ok {
		t.Fatal("carol, whose group was added, is not connected")
	}
	var fe *connectors.FieldError
	if err := f.v.SetSharedGroups(ctx, alice, c, []string{""}); !errors.As(err, &fe) {
		t.Fatalf("SetSharedGroups with an empty group = %v", err)
	}
}

// Removing the shared connection revokes a sign-in's tokens at the vendor,
// puts how that went on the audit log, and ends everyone's use of it.
func TestDeleteSharedRevokes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	if err := f.v.DeleteShared(ctx, alice, c); !errors.Is(err, connectors.ErrNotConnected) {
		t.Fatalf("DeleteShared of none = %v, want ErrNotConnected", err)
	}
	if err := f.v.PutShared(ctx, alice, c, []string{"/org/ds"}, vault.Tokens{Access: "a1", Refresh: "r1", Expiry: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := f.v.DeleteShared(ctx, alice, c); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.oauth.revoked, ","); got != "refresh_token:r1,access_token:a1" {
		t.Fatalf("revoked %q", got)
	}
	if tok, _, ok := f.tokenVia(t, c, member("bob", "/org/ds")); ok {
		t.Fatalf("after removal TokenVia = %q", tok)
	}
	events, err := f.db.Audit().List(ctx, 1)
	if err != nil || events[0].Action != "connector.unshare" || !strings.Contains(string(events[0].Detail), `"revoke":"ok"`) {
		t.Fatalf("audit = %+v, %v", events, err)
	}
	// A key has nothing to revoke at the vendor.
	if err := f.v.PutSharedKey(ctx, alice, c, []string{"/org/ds"}, "team-key", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.v.DeleteShared(ctx, alice, c); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.oauth.revoked, ","); strings.Contains(got, "team-key") {
		t.Fatalf("a key was sent to the revocation endpoint: %q", got)
	}
}

// A change that removes every connection to a connector revokes the shared
// sign-in too, once it is saved.
func TestRevokerRevokesTheSharedSignIn(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	if err := f.v.PutShared(ctx, alice, c, []string{"/org/ds"}, vault.Tokens{Access: "a1", Refresh: "r1", Expiry: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	revoke, err := f.v.Revoker(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, f.db, `DELETE FROM connector_connections`)
	revoke(ctx, alice)
	if got := strings.Join(f.oauth.revoked, ","); got != "refresh_token:r1,access_token:a1" {
		t.Fatalf("revoked %q", got)
	}
	events, err := f.db.Audit().List(ctx, 1)
	if err != nil || events[0].Action != "connector.unshare" {
		t.Fatalf("audit = %+v, %v", events, err)
	}
}

// A row with no person that is not marked shared (left from before) is
// still never used, shared or not.
func TestAStrayRowIsNotTheSharedConnection(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	f.put(t, "alice", vault.Tokens{Access: "stray-sentinel", Expiry: time.Now().Add(time.Hour)})
	storetest.Exec(t, f.db, `UPDATE connector_connections SET subject = '' WHERE subject = 'alice'`)
	if tok, _, ok := f.tokenVia(t, c, member("bob", "/org/ds")); ok {
		t.Fatalf("TokenVia = %q from a stray row", tok)
	}
}

// An admin's snapshot of a connector's tools may use its shared connection,
// whoever it is shared with: the bearer and the header it goes in.
func TestSharedTokenIsForTheAdminsSnapshot(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	if _, _, err := f.v.SharedToken(ctx, c); !errors.Is(err, connectors.ErrNotConnected) {
		t.Fatalf("without one: %v", err)
	}
	if err := f.v.PutSharedKey(ctx, alice, c, []string{"/org/ds"}, "key-1", "X-Api-Key"); err != nil {
		t.Fatal(err)
	}
	tok, via, err := f.v.SharedToken(ctx, c)
	if err != nil || tok != "key-1" || !via.Shared || via.Header != "X-Api-Key" {
		t.Fatalf("SharedToken = %q %+v %v", tok, via, err)
	}
}
