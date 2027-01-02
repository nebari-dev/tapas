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

// shareable is f's connector, on and usable by every member, so only a
// shared connection's own groups decide who may use it.
func (f *fixture) shareable() connectors.Connector {
	c := f.conn
	c.Enabled, c.AllowedGroups = true, []string{"*"}
	return c
}

// key is a confirmed shared connection to c with key, for /org/ds.
func (f *fixture) key(t *testing.T, c connectors.Connector, name, key, header string) vault.SharedConnection {
	t.Helper()
	sh, err := f.v.AddSharedKey(ctx, alice, c, name, []string{"/org/ds"}, key, header)
	if err != nil {
		t.Fatal(err)
	}
	f.confirm(t, c, sh.ID)
	return sh
}

// account is a confirmed shared connection to c signed in as id, for /org/ds.
func (f *fixture) account(t *testing.T, c connectors.Connector, name, id string, tok vault.Tokens) vault.SharedConnection {
	t.Helper()
	tok.Identity = vault.Identity{ID: id, Name: id + "@example.com"}
	sh, err := f.v.AddShared(ctx, alice, c, name, []string{"/org/ds"}, tok)
	if err != nil {
		t.Fatal(err)
	}
	f.confirm(t, c, sh.ID)
	return sh
}

func (f *fixture) confirm(t *testing.T, c connectors.Connector, id string) {
	t.Helper()
	row, err := f.db.SharedConnections().Get(ctx, c.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.v.ConfirmShared(ctx, alice, c, id, row.Rev); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) choose(t *testing.T, c connectors.Connector, caller connectors.Caller, id string) {
	t.Helper()
	if err := f.v.Choose(ctx, alice, c, caller, id); err != nil {
		t.Fatal(err)
	}
}

// wants checks what TokenVia answers caller: the bearer, or why there is
// none.
func (f *fixture) wants(t *testing.T, what string, c connectors.Connector, caller connectors.Caller, pick connectors.Pick, bearer, shared string, why error) {
	t.Helper()
	tok, used, err := f.v.TokenVia(ctx, c, caller, pick)
	if tok != bearer || why == nil && (err != nil || used.ID != shared) || why != nil && !errors.Is(err, why) {
		t.Errorf("%s: TokenVia = %q, %+v, %v; want %q of %q, %v", what, tok, used, err, bearer, shared, why)
	}
}

// A shared key is sealed at rest and given, with its header and the names
// of its account, only to someone in a group it is open to.
func TestASharedKeyIsSealedAndGivenOnlyToItsGroups(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	sh := f.key(t, c, "Sales", "key-sentinel-1", "X-Api-Key")
	row, err := f.db.SharedConnections().Get(ctx, c.ID, sh.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(row.AccessSealed, []byte("sentinel")) || row.RefreshSealed != nil {
		t.Fatal("the key is readable in the table")
	}
	it := connectors.PickPinned(sh.ID)
	tok, used, err := f.v.TokenVia(ctx, c, member("bob", "/org/ds"), it)
	if err != nil || tok != "key-sentinel-1" || used != (connectors.Connection{ID: sh.ID, Name: "Sales", Header: "X-Api-Key"}) {
		t.Fatalf("TokenVia(bob) = %q, %+v, %v", tok, used, err)
	}
	f.wants(t, "not in the groups", c, member("carol", "/org/ml"), it, "", "", connectors.ErrSharedGone)
	f.wants(t, "nobody signed in", c, member("", "/org/ds"), it, "", "", connectors.ErrNotConnected)
	closed := c
	closed.AllowedGroups = []string{"/org/ml"}
	f.wants(t, "a connector bob may not use", closed, member("bob", "/org/ds"), it, "", "", connectors.ErrSharedGone)
	moved := c
	moved.URL = "https://elsewhere.example.org/mcp"
	f.wants(t, "a moved connector", moved, member("bob", "/org/ds"), it, "", "", connectors.ErrSharedLapsed)
}

// Nobody may use or choose a shared connection, or see it, before an admin
// confirmed its account.
func TestASharedConnectionIsUsedOnlyOnceConfirmed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	bob := member("bob", "/org/ds")
	sh, err := f.v.AddShared(ctx, alice, c, "Sales", []string{"/org/ds"}, vault.Tokens{Access: "a1", Identity: vault.Identity{ID: "iss 1", Name: "sales@example.com"}})
	if err != nil || sh.Account != "sales@example.com" || !sh.Confirmed.IsZero() {
		t.Fatalf("AddShared = %+v, %v", sh, err)
	}
	f.wants(t, "before", c, bob, connectors.PickPinned(sh.ID), "", "", connectors.ErrSharedGone)
	if err := f.v.Choose(ctx, alice, c, bob, sh.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Choose before = %v", err)
	}
	if got, err := f.v.SharedFor(ctx, c, bob); err != nil || len(got) != 0 {
		t.Errorf("SharedFor before = %+v, %v", got, err)
	}
	if _, _, err := f.v.SharedToken(ctx, c); !errors.Is(err, connectors.ErrNotConnected) {
		t.Errorf("SharedToken before = %v", err)
	}
	f.confirm(t, c, sh.ID)
	f.wants(t, "after", c, bob, connectors.PickPinned(sh.ID), "a1", sh.ID, nil)
	if got, err := f.v.SharedFor(ctx, c, bob); err != nil || len(got) != 1 {
		t.Errorf("SharedFor after = %+v, %v", got, err)
	}
	if got, err := f.v.SharedFor(ctx, c, member("carol", "/org/ml")); err != nil || len(got) != 0 {
		t.Errorf("SharedFor carol = %+v, %v", got, err)
	}
}

// What an admin gives is checked before anything is stored.
func TestASharedKeyIsCheckedBeforeItIsStored(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	for _, tc := range []struct{ name, key, header, group, field string }{
		{"Sales", "k", "Authorization", "/org/ds", "header"},
		{"Sales", "k", "Host", "/org/ds", "header"},
		{"Sales", "line\r\nbreak", "", "/org/ds", "key"},
		{"Sales", "", "", "/org/ds", "key"},
		{"Sales", "k", "", "has space", "groups"},
		{"", "k", "", "/org/ds", "name"},
		{"two\nlines", "k", "", "/org/ds", "name"},
		{"back\u202ewards", "k", "", "/org/ds", "name"},
		{strings.Repeat("n", 61), "k", "", "/org/ds", "name"},
	} {
		_, err := f.v.AddSharedKey(ctx, alice, c, tc.name, []string{tc.group}, tc.key, tc.header)
		var fe *connectors.FieldError
		if !errors.As(err, &fe) || fe.Field != tc.field {
			t.Errorf("AddSharedKey(%+v) = %v, want a field error on %s", tc, err, tc.field)
		}
	}
	if all, err := f.v.Shared(ctx, c); err != nil || len(all) != 0 {
		t.Fatalf("a refused key was stored: %+v, %v", all, err)
	}
}

// Calls use the person's own account until they choose a shared one, also
// without an own account: none is ever taken for them, and the one they
// chose is not swapped for another when it stops working or goes.
func TestTheAccountIsThePersonsChoice(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	var chosen connectors.Pick
	bob, carol := member("bob", "/org/ds"), member("carol", "/org/ds")
	f.put(t, "bob", vault.Tokens{Access: "own-1", Refresh: "own-r", Expiry: time.Now().Add(time.Hour)})
	sales := f.key(t, c, "Sales", "sales-key", "")
	support := f.key(t, c, "Support", "support-key", "")
	f.wants(t, "bob, who has his own", c, bob, chosen, "own-1", "", nil)
	f.wants(t, "carol, who has none and chose none", c, carol, chosen, "", "", connectors.ErrNotConnected)

	f.choose(t, c, bob, sales.ID)
	f.choose(t, c, carol, support.ID)
	f.wants(t, "bob on Sales", c, bob, chosen, "sales-key", sales.ID, nil)
	f.wants(t, "carol on Support", c, carol, chosen, "support-key", support.ID, nil)
	f.wants(t, "bob out of the group", c, member("bob"), chosen, "", "", connectors.ErrSharedGone)
	f.wants(t, "a call pinned to bob's own", c, bob, connectors.PickOwn(), "own-1", "", nil)
	f.wants(t, "a call pinned to Support", c, bob, connectors.PickPinned(support.ID), "support-key", support.ID, nil)

	// Who takes only the person's own account never gets another.
	own := bob
	own.OwnOnly = true
	f.wants(t, "own only", c, own, chosen, "own-1", "", nil)
	f.wants(t, "own only, pinned to a shared one", c, own, connectors.PickPinned(sales.ID), "", "", connectors.ErrSharedGone)
	own = carol
	own.OwnOnly = true
	f.wants(t, "own only, with none", c, own, chosen, "", "", connectors.ErrNotConnected)

	// Disconnecting his own does not move a person to a shared one.
	f.choose(t, c, bob, "")
	if _, err := f.v.Delete(ctx, alice, c, "bob"); err != nil {
		t.Fatal(err)
	}
	f.wants(t, "bob after Disconnect", c, bob, chosen, "", "", connectors.ErrNotConnected)

	// The chosen account stops working, then goes: no other is used.
	f.put(t, "carol", vault.Tokens{Access: "own-2", Expiry: time.Now().Add(time.Hour)})
	row, err := f.db.SharedConnections().Get(ctx, c.ID, support.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.SharedConnections().SetStatus(ctx, row.ID, row.Rev, store.ConnectionNeedsReauth); err != nil {
		t.Fatal(err)
	}
	f.wants(t, "carol, Support lapsed", c, carol, chosen, "", "", connectors.ErrSharedLapsed)
	if _, err := f.v.DeleteShared(ctx, alice, c, support.ID); err != nil {
		t.Fatal(err)
	}
	f.wants(t, "carol, Support gone", c, carol, chosen, "", "", connectors.ErrSharedGone)
	if err := f.v.Choose(ctx, alice, c, member("dave"), sales.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("dave, in no group, chose Sales: %v", err)
	}
}

// A shared sign-in is refreshed as anyone's, and a token the connector
// refused is replaced on the shared connection, not on the caller's own.
func TestASharedSignInRefreshesItself(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	f.put(t, "bob", vault.Tokens{Access: "own-1", Refresh: "own-r", Expiry: time.Now().Add(time.Hour)})
	sh := f.account(t, c, "Team", "team", vault.Tokens{Access: "team-1", Refresh: "team-r", Expiry: time.Now().Add(30 * time.Second),
		Account: vault.Account{Team: "T1", User: "U1"}})
	carol, it := member("carol", "/org/ds"), connectors.PickPinned(sh.ID)
	tok, used, err := f.v.TokenVia(ctx, c, carol, it)
	if err != nil || tok != "access-1" || f.oauth.refreshCount() != 1 || f.oauth.refreshes[0] != "team-r" {
		t.Fatalf("TokenVia = %q, %+v, %v after refreshes %v", tok, used, err, f.oauth.refreshes)
	}
	if err := f.v.InvalidateVia(ctx, c, member("dave"), used, tok); !errors.Is(err, connectors.ErrSharedGone) {
		t.Fatalf("InvalidateVia by dave, in no group = %v", err)
	}
	if err := f.v.InvalidateVia(ctx, c, carol, used, tok); err != nil {
		t.Fatal(err)
	}
	f.wants(t, "after the token was refused", c, carol, it, "access-2", sh.ID, nil)
	if got, err := f.v.Token(ctx, c, "bob"); err != nil || got != "own-1" {
		t.Fatalf("bob's own token = %q, %v; want it untouched", got, err)
	}
	// A shared account is no person: a vendor account never maps to it.
	if rows, err := f.db.ConnectorConnections().ForAccount(ctx, c.ID, "T1", "U1"); err != nil || len(rows) != 0 {
		t.Fatalf("ForAccount = %+v, %v", rows, err)
	}
	// A sign-in with another client or server goes nowhere.
	moved := c
	moved.SignInBinding = "another"
	f.wants(t, "another authorization server", moved, carol, it, "", "", connectors.ErrSharedLapsed)
}

// A key the connector refuses is marked as needing a new one; it is never
// refreshed. A new key keeps the connection, but does not say whose it is:
// nobody can use it before an admin confirms the account again.
func TestARefusedSharedKeyNeedsReplacing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	sh := f.key(t, c, "Sales", "team-key", "X-Api-Key")
	bob := member("bob", "/org/ds")
	f.choose(t, c, bob, sh.ID)
	if err := f.v.InvalidateVia(ctx, c, bob, connectors.Connection{ID: sh.ID}, "team-key"); !errors.Is(err, connectors.ErrSharedLapsed) {
		t.Fatalf("InvalidateVia of a key = %v, want ErrSharedLapsed", err)
	}
	if f.oauth.refreshCount() != 0 {
		t.Fatal("a key was refreshed")
	}
	if all, err := f.v.Shared(ctx, c); err != nil || all[0].Status != store.ConnectionNeedsReauth {
		t.Fatalf("Shared = %+v, %v; want needs_reauth", all, err)
	}
	if err := f.v.RenewSharedKey(ctx, alice, c, sh.ID, "team-key-2"); err != nil {
		t.Fatal(err)
	}
	f.wants(t, "a new key nobody confirmed", c, bob, connectors.Pick{}, "", "", connectors.ErrSharedGone)
	f.confirm(t, c, sh.ID)
	tok, used, err := f.v.TokenVia(ctx, c, bob, connectors.Pick{})
	if err != nil || tok != "team-key-2" || used.ID != sh.ID || used.Header != "X-Api-Key" {
		t.Fatalf("after replacing the key TokenVia = %q, %+v, %v", tok, used, err)
	}
}

// A new sign-in takes a shared connection over only when the service names
// the same account at both: another one, or one it does not name, would
// put another account behind what people chose and approved.
func TestANewSignInKeepsTheAccount(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	sales := f.account(t, c, "Sales", "sales", vault.Tokens{Access: "a1", Refresh: "r1"})
	nameless, err := f.v.AddShared(ctx, alice, c, "Nameless", []string{"/org/ds"}, vault.Tokens{Access: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	same := vault.Tokens{Access: "a2", Refresh: "r2", Identity: vault.Identity{ID: "sales", Name: "sales@example.com"}}
	if err := f.v.RenewShared(ctx, alice, c, sales.ID, same); err != nil {
		t.Fatal(err)
	}
	f.wants(t, "the same account", c, member("bob", "/org/ds"), connectors.PickPinned(sales.ID), "a2", sales.ID, nil)
	for what, tc := range map[string]struct {
		id  string
		tok vault.Tokens
	}{
		"another account":       {sales.ID, vault.Tokens{Access: "x", Identity: vault.Identity{ID: "support"}}},
		"an unnamed account":    {sales.ID, vault.Tokens{Access: "x"}},
		"one unnamed from both": {nameless.ID, vault.Tokens{Access: "x"}},
	} {
		if err := f.v.RenewShared(ctx, alice, c, tc.id, tc.tok); !errors.Is(err, vault.ErrOtherAccount) {
			t.Errorf("%s = %v, want ErrOtherAccount", what, err)
		}
	}
	if err := f.v.RenewSharedKey(ctx, alice, c, sales.ID, "key"); !errors.Is(err, vault.ErrOtherAccount) {
		t.Errorf("a key for a sign-in = %v, want ErrOtherAccount", err)
	}
	f.wants(t, "afterwards", c, member("bob", "/org/ds"), connectors.PickPinned(sales.ID), "a2", sales.ID, nil)
}

// The groups change on their own, at once for everyone's next call.
func TestSharedGroupsChange(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	sh := f.key(t, c, "Sales", "team-key", "")
	it := connectors.PickPinned(sh.ID)
	if err := f.v.SetSharedGroups(ctx, alice, c, "no-such", []string{"/org/ml"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SetSharedGroups of none = %v", err)
	}
	if err := f.v.SetSharedGroups(ctx, alice, c, sh.ID, []string{"/org/ml"}); err != nil {
		t.Fatal(err)
	}
	f.wants(t, "bob, whose group was taken off", c, member("bob", "/org/ds"), it, "", "", connectors.ErrSharedGone)
	f.wants(t, "carol, whose group was added", c, member("carol", "/org/ml"), it, "team-key", sh.ID, nil)
	if err := f.v.SetSharedGroups(ctx, alice, c, sh.ID, []string{"*"}); err != nil {
		t.Fatal(err)
	}
	f.wants(t, "anyone, once open to everyone", c, member("dave"), it, "team-key", sh.ID, nil)
	var fe *connectors.FieldError
	if err := f.v.SetSharedGroups(ctx, alice, c, sh.ID, []string{""}); !errors.As(err, &fe) {
		t.Fatalf("SetSharedGroups with an empty group = %v", err)
	}
	// A kind of place a later version adds opens nothing here.
	storetest.Exec(t, f.db, `UPDATE shared_connection_places SET kind = 'channel'`)
	f.wants(t, "a place of another kind", c, member("dave"), it, "", "", connectors.ErrSharedGone)
}

// Removing a shared connection revokes a sign-in's tokens at the vendor,
// puts how that went on the audit log, and ends everyone's use of it.
func TestDeleteSharedRevokes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	if _, err := f.v.DeleteShared(ctx, alice, c, "no-such"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteShared of none = %v", err)
	}
	sh := f.account(t, c, "Sales", "sales", vault.Tokens{Access: "a1", Refresh: "r1", Expiry: time.Now().Add(time.Hour)})
	if _, err := f.v.DeleteShared(ctx, alice, c, sh.ID); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.oauth.revoked, ","); got != "refresh_token:r1,access_token:a1" {
		t.Fatalf("revoked %q", got)
	}
	f.wants(t, "after removal", c, member("bob", "/org/ds"), connectors.PickPinned(sh.ID), "", "", connectors.ErrSharedGone)
	events, err := f.db.Audit().List(ctx, 1)
	if err != nil || events[0].Action != "connector.unshare" || !strings.Contains(string(events[0].Detail), `"revoke":"ok"`) || !strings.Contains(string(events[0].Detail), sh.ID) {
		t.Fatalf("audit = %+v, %v", events, err)
	}
	// A key has nothing to revoke at the vendor.
	if _, err := f.v.DeleteShared(ctx, alice, c, f.key(t, c, "Key", "team-key", "").ID); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.oauth.revoked, ","); strings.Contains(got, "team-key") {
		t.Fatalf("a key was sent to the revocation endpoint: %q", got)
	}
}

// A change that removes every connection to a connector revokes the shared
// sign-ins too, once it is saved.
func TestRevokerRevokesTheSharedSignIns(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	f.account(t, c, "Sales", "sales", vault.Tokens{Access: "a1", Refresh: "r1", Expiry: time.Now().Add(time.Hour)})
	f.account(t, c, "Support", "support", vault.Tokens{Access: "a2", Refresh: "r2", Expiry: time.Now().Add(time.Hour)})
	revoke, err := f.v.Revoker(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, f.db, `DELETE FROM shared_connections`)
	revoke(ctx, alice)
	if got := strings.Join(f.oauth.revoked, ","); got != "refresh_token:r1,access_token:a1,refresh_token:r2,access_token:a2" {
		t.Fatalf("revoked %q", got)
	}
	events, err := f.db.Audit().List(ctx, 1)
	if err != nil || events[0].Action != "connector.unshare" {
		t.Fatalf("audit = %+v, %v", events, err)
	}
}

// An old refresh that fails after an admin signed in again says nothing of
// the new sign-in: it stays usable, without a problem, and the call that
// waited gets its token.
func TestAnOldRefreshLeavesANewSignInAlone(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]func(*fakeOAuth){
		"refused for good":  func(o *fakeOAuth) { o.refuse = true },
		"may pass":          func(o *fakeOAuth) { o.failRefresh = &connectors.OAuthError{Code: connectors.CodeUnreachable} },
		"refreshed in vain": func(*fakeOAuth) {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			c := f.shareable()
			sh := f.account(t, c, "Team", "team", vault.Tokens{Access: "old", Refresh: "old-r", Expiry: time.Now().Add(time.Second)})
			fail(f.oauth)
			f.oauth.gate, f.oauth.entered = make(chan struct{}), make(chan struct{}, 1)
			type answer struct {
				tok string
				err error
			}
			got := make(chan answer, 1)
			go func() {
				tok, _, err := f.v.TokenVia(ctx, c, member("bob", "/org/ds"), connectors.PickPinned(sh.ID))
				got <- answer{tok, err}
			}()
			<-f.oauth.entered
			if err := f.v.RenewShared(ctx, alice, c, sh.ID, vault.Tokens{
				Access: "new", Refresh: "new-r", Expiry: time.Now().Add(time.Hour), Identity: vault.Identity{ID: "team"},
			}); err != nil {
				t.Fatal(err)
			}
			close(f.oauth.gate)
			if a := <-got; a.err != nil || a.tok != "new" {
				t.Errorf("the call that waited got %q, %v; want the new sign-in's token", a.tok, a.err)
			}
			all, err := f.v.Shared(ctx, c)
			if err != nil || all[0].Status != store.ConnectionActive || all[0].Problem != "" {
				t.Errorf("after the old refresh: %+v, %v; want the new sign-in active", all, err)
			}
			events, err := f.db.Audit().List(ctx, 1)
			if err != nil || events[0].Action == "connector.refresh_failed" {
				t.Errorf("audit = %+v, %v; want no failed refresh of the new sign-in", events[0], err)
			}
		})
	}
}
