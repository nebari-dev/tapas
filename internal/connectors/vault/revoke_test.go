package vault_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// accessURL is where the fake service lets a person end access themselves.
const accessURL = "https://service.example.org/access"

// another is a second connector, of the same service.
func (f *fixture) another(t *testing.T) connectors.Connector {
	t.Helper()
	row, err := f.db.Connectors().Create(ctx, alice, store.Connector{
		Slug: "other", Name: "Other", URL: "https://mcp.example.org/other", Enabled: true,
	}, func(string) ([]byte, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	return connectors.Connector{
		ID: row.ID, Slug: row.Slug, Name: row.Name, URL: row.URL, Rev: row.Rev, SignInBinding: row.SignInBinding(),
		Enabled: true, AllowedGroups: []string{"*"},
	}
}

// signedIn are tokens of the account id ("" when the service did not say).
func signedIn(name, id string) vault.Tokens {
	t := vault.Tokens{Access: name + "-a", Refresh: name + "-r", Expiry: time.Now().Add(time.Hour)}
	if id != "" {
		t.Account, t.Identity = vault.Account{Team: "iss", User: id}, vault.Identity{ID: "iss " + id}
	}
	return t
}

// Where revoking one token ends all the service gave for its account, a
// connection is revoked only when no other one can be of the same account:
// it would stop too. Otherwise its tokens are deleted here alone, and the
// audit log and the person hear that the access stays at the service.
func TestRevokingSparesOtherConnectionsOfTheAccount(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		mine string // the account removed
		// other stores another connection, if any.
		other   func(t *testing.T, f *fixture, c, d connectors.Connector)
		outcome string
	}{
		"alone":                    {"u1", nil, "ok"},
		"alone, account not known": {"", nil, "ok"},
		"another person's, of another account": {"u1", func(t *testing.T, f *fixture, c, _ connectors.Connector) {
			f.putOn(t, c, "bob", signedIn("bob", "u2"))
		}, "ok"},
		"her own on another connector": {"u1", func(t *testing.T, f *fixture, _, d connectors.Connector) {
			f.putOn(t, d, "alice", signedIn("other", "u1"))
		}, "kept"},
		"shared on another connector": {"u1", func(t *testing.T, f *fixture, _, d connectors.Connector) {
			f.shareOn(t, d, signedIn("other", "u1"))
		}, "kept"},
		"another whose account is not known": {"u1", func(t *testing.T, f *fixture, _, d connectors.Connector) {
			f.putOn(t, d, "bob", signedIn("bob", ""))
		}, "kept"},
		"another, her account not known": {"", func(t *testing.T, f *fixture, _, d connectors.Connector) {
			f.putOn(t, d, "bob", signedIn("bob", "u2"))
		}, "kept"},
		"a key, which no sign-in made": {"u1", func(t *testing.T, f *fixture, _, d connectors.Connector) {
			if _, err := f.v.AddSharedKey(ctx, alice, d, "Key", []string{"*"}, "key", ""); err != nil {
				t.Fatal(err)
			}
		}, "ok"},
	} {
		for kind, remove := range map[string]func(t *testing.T, f *fixture, c connectors.Connector) func() (vault.Ended, error){
			"own": func(t *testing.T, f *fixture, c connectors.Connector) func() (vault.Ended, error) {
				f.putOn(t, c, "alice", signedIn("mine", tc.mine))
				return func() (vault.Ended, error) { return f.v.Delete(ctx, alice, c, "alice") }
			},
			"shared": func(t *testing.T, f *fixture, c connectors.Connector) func() (vault.Ended, error) {
				id := f.shareOn(t, c, signedIn("mine", tc.mine))
				return func() (vault.Ended, error) { return f.v.DeleteShared(ctx, alice, c, id) }
			},
		} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				c, d := f.shareable(), f.another(t)
				f.oauth.reaches = []string{c.ID, d.ID}
				do := remove(t, f, c)
				if tc.other != nil {
					tc.other(t, f, c, d)
				}
				got, err := do()
				if err != nil || got != (vault.Ended{Revoke: tc.outcome, AccessURL: accessURL}) {
					t.Errorf("removed = %+v, %v; want %s", got, err, tc.outcome)
				}
				// One token ends them all: the second is no longer known there.
				want := ""
				if tc.outcome == "ok" {
					want = "refresh_token:mine-r"
				}
				if sent := strings.Join(f.oauth.revoked, ","); sent != want {
					t.Errorf("revoked %q, want %q", sent, want)
				}
				events, err := f.db.Audit().List(ctx, 1)
				if err != nil || !strings.Contains(string(events[0].Detail), `"revoke":"`+tc.outcome+`"`) {
					t.Errorf("audit %s %s, %v", events[0].Action, events[0].Detail, err)
				}
			})
		}
	}
}

// Where a revoked token ends alone, other connections do not matter.
func TestRevokingEndsOneConnectionWhereTheServiceCan(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.shareable()
	f.putOn(t, c, "alice", signedIn("mine", "u1"))
	f.putOn(t, f.another(t), "alice", signedIn("other", "u1"))
	if got, err := f.v.Delete(ctx, alice, c, "alice"); err != nil || got.Revoke != "ok" {
		t.Fatalf("Delete = %+v, %v", got, err)
	}
	if sent := strings.Join(f.oauth.revoked, ","); sent != "refresh_token:mine-r,access_token:mine-a" {
		t.Fatalf("revoked %q", sent)
	}
}

// Removing or moving a connector spares the connections that stay: the
// ones that go with it do not count, those to other connectors do.
func TestRevokerSparesTheConnectionsThatStay(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c, d := f.shareable(), f.another(t)
	f.oauth.reaches = []string{c.ID, d.ID}
	f.putOn(t, c, "alice", signedIn("alice", "u1"))
	f.putOn(t, c, "bob", signedIn("bob", "u2"))
	f.putOn(t, c, "carol", signedIn("carol", "u3"))
	f.putOn(t, d, "alice", signedIn("other", "u1"))
	revoke, err := f.v.Revoker(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, f.db, `DELETE FROM connector_connections WHERE connector_id = '`+c.ID+`'`)
	// The moved connector takes sign-ins again before the revokes ran.
	f.putOn(t, c, "bob", signedIn("bob-2", "u2"))
	ended, cancel := context.WithCancel(ctx)
	cancel()
	revoke(ended, alice)
	if sent := strings.Join(f.oauth.revoked, ","); sent != "refresh_token:carol-r" {
		t.Fatalf("revoked %q, want carol's alone", sent)
	}
	events, err := f.db.Audit().List(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range events {
		got[e.ObjectOwner] = string(e.Detail)
	}
	if !strings.Contains(got["alice"], `"kept"`) || !strings.Contains(got["bob"], `"kept"`) || !strings.Contains(got["carol"], `"ok"`) {
		t.Fatalf("audited %v", got)
	}
}

func (f *fixture) putOn(t *testing.T, c connectors.Connector, subject string, tok vault.Tokens) {
	t.Helper()
	if err := f.v.Put(ctx, alice, c, subject, tok); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) shareOn(t *testing.T, c connectors.Connector, tok vault.Tokens) string {
	t.Helper()
	sh, err := f.v.AddShared(ctx, alice, c, "Team", []string{"*"}, tok)
	if err != nil {
		t.Fatal(err)
	}
	return sh.ID
}
