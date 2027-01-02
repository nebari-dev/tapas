package store_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func sharedKey(c store.Connector, name string) store.SharedConnection {
	return store.SharedConnection{
		ConnectorConnection: store.ConnectorConnection{ConnectorID: c.ID, ConnectedBy: "alice", Resource: c.URL},
		Name:                name, Credential: store.CredentialKey, KeyHeader: "X-Api-Key", Binding: c.SignInBinding(),
		Places: []store.SharedPlace{{Kind: store.PlaceGroup, Name: "/org/ds"}},
	}
}

// A connector has any number of shared connections, each with its own id,
// name and places, apart from every person's own. A new credential of the
// same account keeps the id that approvals pin; another account cannot take
// it.
func TestSharedConnectionsAreKeptByIDAndApartFromPeoplesOwn(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := createConnector(t, s, "fake")
	conns := s.SharedConnections()
	sales, err := conns.Add(ctx, alice, sharedKey(c, "Sales"), sealedTokens("k1", ""))
	if err != nil {
		t.Fatal(err)
	}
	if !sales.ConfirmedAt.IsZero() || string(sales.AccessSealed) != "sealed:"+sales.ID+":k1" || sales.Subject != "" {
		t.Fatalf("Add = %+v", sales)
	}
	in := sharedKey(c, "Support")
	in.Credential, in.KeyHeader, in.AccountID, in.AccountName = store.CredentialOAuth, "", "iss#1", "support@example.com"
	in.Places = []store.SharedPlace{{Kind: store.PlaceEveryone}, {Kind: store.PlaceEveryone}}
	support, err := conns.Add(ctx, alice, in, sealedTokens("a1", "r1"))
	if err != nil || len(support.Places) != 1 {
		t.Fatalf("a second one = %+v, %v", support, err)
	}
	if _, err := conns.Add(ctx, alice, sharedKey(c, "sales"), sealedTokens("k", "")); !errors.Is(err, store.ErrExists) {
		t.Fatalf("a name taken but for its case = %v, want ErrExists", err)
	}

	if all, err := s.ConnectorConnections().ForConnector(ctx, c.ID); err != nil || len(all) != 0 {
		t.Fatalf("people's own connections = %+v, %v", all, err)
	}

	confirmed, err := conns.Confirm(ctx, alice, c.ID, support.ID, support.Rev)
	if err != nil || confirmed.ConfirmedAt.IsZero() || confirmed.ConfirmedBy != "alice" {
		t.Fatalf("Confirm = %+v, %v", confirmed, err)
	}
	if got, _ := conns.Get(ctx, c.ID, sales.ID); !got.ConfirmedAt.IsZero() {
		t.Fatal("confirming one confirmed the other")
	}

	in.ID = support.ID
	renewed, err := conns.Renew(ctx, alice, in, sealedTokens("a2", "r2"))
	if err != nil || renewed.ID != support.ID || renewed.Rev == support.Rev || renewed.ConfirmedAt.IsZero() || !strings.HasSuffix(string(renewed.AccessSealed), ":a2") {
		t.Fatalf("Renew = %+v, %v", renewed, err)
	}
	// A key does not say whose it is: it is confirmed again.
	if _, err := conns.Confirm(ctx, alice, c.ID, sales.ID, sales.Rev); err != nil {
		t.Fatal(err)
	}
	again := sharedKey(c, "Sales")
	again.ID = sales.ID
	if got, err := conns.Renew(ctx, alice, again, sealedTokens("k2", "")); err != nil || !got.ConfirmedAt.IsZero() || got.ConfirmedBy != "" {
		t.Fatalf("Renew of a key = %+v, %v; want it waiting to be confirmed", got, err)
	}
	// An admin who looked at the key before does not confirm the new one.
	if _, err := conns.Confirm(ctx, alice, c.ID, sales.ID, sales.Rev); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("Confirm of a replaced key = %v, want ErrConflict", err)
	}
	if got, err := conns.Get(ctx, c.ID, sales.ID); err != nil || !got.ConfirmedAt.IsZero() {
		t.Fatalf("after confirming the old key: %+v, %v", got, err)
	}
	in.AccountID = "iss#2"
	if _, err := conns.Renew(ctx, alice, in, sealedTokens("other", "")); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("another account under the same id = %v, want ErrConflict", err)
	}

	moved, err := conns.SetPlaces(ctx, alice, c.ID, sales.ID, []store.SharedPlace{{Kind: store.PlaceGroup, Name: "/org/ml"}})
	if err != nil || !slices.Equal(moved.Places, []store.SharedPlace{{Kind: store.PlaceGroup, Name: "/org/ml"}}) {
		t.Fatalf("SetPlaces = %+v, %v", moved, err)
	}
	if err := conns.Delete(ctx, alice, c.ID, sales.ID, "skipped"); err != nil {
		t.Fatal(err)
	}
	if err := conns.Delete(ctx, alice, c.ID, sales.ID, "skipped"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second Delete = %v", err)
	}
	events, err := s.Audit().List(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if d := string(e.Detail); strings.HasPrefix(e.Action, "connector.") && strings.Contains(e.Action, "share") &&
			(strings.Contains(d, "sealed") || !strings.Contains(d, sales.ID) && !strings.Contains(d, support.ID)) {
			t.Errorf("%s detail %s: want the connection's id and no credential", e.Action, d)
		}
	}
}

// A shared connection is stored only for the connector it was made for, and
// goes with everyone's when the connector moves or is removed.
func TestSharedConnectionsFollowTheConnector(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := createConnector(t, s, "fake")
	conns := s.SharedConnections()
	if _, err := conns.Add(ctx, alice, sharedKey(c, "Sales"), sealedTokens("k1", "")); err != nil {
		t.Fatal(err)
	}
	moved := c
	moved.URL = "https://mcp.example.org/moved"
	moved, err := s.Connectors().Move(ctx, alice, moved, []string{"url"})
	if err != nil {
		t.Fatal(err)
	}
	if all, err := conns.ForConnector(ctx, c.ID); err != nil || len(all) != 0 {
		t.Fatalf("after a move = %+v, %v", all, err)
	}
	if _, err := conns.Add(ctx, alice, sharedKey(c, "Sales"), sealedTokens("k1", "")); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("Add for the old address = %v, want ErrConflict", err)
	}
	if _, err := conns.Add(ctx, alice, sharedKey(moved, "Sales"), sealedTokens("k1", "")); err != nil {
		t.Fatal(err)
	}
	if err := s.Connectors().Delete(ctx, alice, c.ID); err != nil {
		t.Fatal(err)
	}
	if all, err := conns.ForConnector(ctx, c.ID); err != nil || len(all) != 0 {
		t.Fatalf("after removing the connector = %+v, %v", all, err)
	}
}

// A person's choice outlives the connection it names, so their calls do not
// move to another account by themselves, and goes with the person.
func TestTheChoiceOfAConnectionStaysUntilChanged(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := createConnector(t, s, "fake")
	conns := s.SharedConnections()
	sh, err := conns.Add(ctx, alice, sharedKey(c, "Sales"), sealedTokens("k1", ""))
	if err != nil {
		t.Fatal(err)
	}
	choice := func(want string) {
		t.Helper()
		if got, err := conns.Choice(ctx, c.ID, "bob"); err != nil || got != want {
			t.Fatalf("Choice = %q, %v, want %q", got, err, want)
		}
	}
	choice("")
	if err := conns.Choose(ctx, alice, c.ID, "bob", "no-such"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("choosing none there is = %v", err)
	}
	if err := conns.Choose(ctx, alice, c.ID, "bob", sh.ID); err != nil {
		t.Fatal(err)
	}
	if err := conns.Delete(ctx, alice, c.ID, sh.ID, "skipped"); err != nil {
		t.Fatal(err)
	}
	choice(sh.ID)
	if err := conns.Choose(ctx, alice, c.ID, "bob", ""); err != nil {
		t.Fatal(err)
	}
	choice("")
	if sh, err = conns.Add(ctx, alice, sharedKey(c, "Sales"), sealedTokens("k1", "")); err != nil {
		t.Fatal(err)
	}
	if err := conns.Choose(ctx, alice, c.ID, "bob", sh.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConnectorConnections().DeleteForSubject(ctx, alice, "bob"); err != nil {
		t.Fatal(err)
	}
	choice("")
}

// An admin's sign-in for a shared connection is kept where a version that
// does not know shared connections never finds it: it would store the
// account as the admin's own.
func TestASharedSignInIsNotAPersonsOwn(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := createConnector(t, s, "fake")
	conns := s.ConnectorConnections()
	now := time.Now()
	st := store.ConnectorOAuthState{
		StateHash: []byte("hash-s"), ConnectorID: c.ID, ConnectorBinding: c.SignInBinding(), Person: "alice",
		VerifierSealed: []byte("sealed"), RedirectURI: "https://tapas.example.org/cb", CreatedAt: now, ExpiresAt: now.Add(time.Minute),
		Shared: &store.SharedSignIn{Name: "Sales", Places: []store.SharedPlace{{Kind: store.PlaceGroup, Name: "/org/ds"}}},
	}
	if err := conns.StartOAuth(ctx, st); err != nil {
		t.Fatal(err)
	}
	// What the version before reads a sign-in with.
	storetest.Exec(t, s, `DELETE FROM connector_oauth_states`)
	got, err := conns.TakeOAuthState(ctx, st.StateHash)
	if err != nil || got.Shared == nil || got.Shared.Name != "Sales" || len(got.Shared.Places) != 1 || got.Person != "alice" {
		t.Fatalf("TakeOAuthState = %+v, %v", got, err)
	}
	if _, err := conns.TakeOAuthState(ctx, st.StateHash); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a second time = %v", err)
	}
	if err := conns.StartOAuth(ctx, st); err != nil {
		t.Fatal(err)
	}
	if n, err := conns.SweepOAuthStates(ctx, now.Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("sweep = %d, %v", n, err)
	}
}
