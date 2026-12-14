package vault_test

import (
	"errors"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/oauth"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/httpx"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// vendor is a vault whose refreshes go to a fake authorization server
// through the real OAuth client, with a connector registered there.
type vendor struct {
	as   *connectorstest.AuthServer
	db   *store.Store
	reg  *registry.Registry
	svc  *oauth.Service
	v    *vault.Vault
	conn connectors.Connector
	now  time.Time
}

func newVendor(t *testing.T) *vendor {
	t.Helper()
	f := &vendor{as: connectorstest.NewAuthServer(t), db: storetest.New(t), now: time.Now()}
	mcp := connectorstest.NewOAuthConnector(t, f.as)
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	loopback := []string{"127.0.0.1"}
	f.reg = registry.New(registry.Config{DB: f.db, Seal: key, InternalHosts: loopback})
	saved, err := f.reg.Create(ctx, alice, registry.Input{
		Slug: "fake", Name: "Fake", URL: mcp.URL, Enabled: true, AllowedGroups: []string{"*"},
		ClientID: connectorstest.ClientID, ClientSecret: connectorstest.ClientSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.conn = saved.Connector
	f.svc = oauth.New(oauth.Config{
		DB: f.db, Seal: key, Clients: f.reg, HTTP: httpx.Guard{}.Client(), InternalHosts: loopback,
		PublicURL: "https://tapas.example.org", Now: func() time.Time { return f.now },
	})
	f.v = vault.New(vault.Config{DB: f.db, Seal: key, OAuth: f.svc, Now: func() time.Time { return f.now }})
	return f
}

// connect signs person in at the vendor and stores the connection. The
// access token it gets expires within vault.RefreshBefore, so every use
// refreshes it.
func (f *vendor) connect(t *testing.T, person string) {
	t.Helper()
	if err := f.tryConnect(t, person); err != nil {
		t.Fatal(err)
	}
}

// tryConnect is connect that answers how the sign-in went.
func (f *vendor) tryConnect(t *testing.T, person string) error {
	t.Helper()
	f.as.SetLifetime(30 * time.Second)
	u, err := f.svc.Start(ctx, model.Actor{Person: person}, f.get(t), person)
	if err != nil {
		return err
	}
	back, err := f.as.Authorize(u)
	if err != nil {
		return err
	}
	g, err := f.svc.Complete(ctx, person, "fake", back.Get("state"), back.Get("code"), back.Get("iss"))
	if err != nil {
		return err
	}
	return f.v.Put(ctx, model.Actor{Person: person}, g.Connector, person, g.Tokens)
}

// rejected reports whether the connector's client is marked refused for
// admins (oauth.clientStatus).
func (f *vendor) rejected(t *testing.T) bool {
	t.Helper()
	return f.get(t).OAuth.ClientStatus == connectors.ClientRejected
}

// get is the connector as it is stored now.
func (f *vendor) get(t *testing.T) connectors.Connector {
	t.Helper()
	c, err := f.reg.Get(ctx, f.conn.ID)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// connection is how person's connection looks to them.
func (f *vendor) connection(t *testing.T, person string) vault.Connection {
	t.Helper()
	all, err := f.v.ForSubject(ctx, person)
	if err != nil || len(all) != 1 {
		t.Fatalf("ForSubject(%s) = %+v, %v", person, all, err)
	}
	return all[0]
}

// A refresh the vendor refuses with invalid_client (the client the
// connection was made with is no longer accepted) leaves the connection
// needing to be made again, and says so, instead of staying connected.
func TestARefreshRefusedForTheClientNeedsConnectingAgain(t *testing.T) {
	t.Parallel()
	f := newVendor(t)
	f.connect(t, "alice")
	f.as.SetClientSecret("secret-2")
	_, err := f.v.Token(ctx, f.get(t), "alice")
	if !errors.Is(err, connectors.ErrClientChanged) || !errors.Is(err, connectors.ErrNotConnected) {
		t.Fatalf("Token after the vendor stopped accepting the client = %v, want ErrClientChanged", err)
	}
	got := f.connection(t, "alice")
	if got.Status != store.ConnectionNeedsReauth || got.Problem != store.ProblemClientRejected || !got.ProblemAt.Equal(f.now.Truncate(time.Millisecond)) {
		t.Fatalf("connection = %+v", got)
	}
	if _, err := f.v.Token(ctx, f.get(t), "alice"); !errors.Is(err, connectors.ErrClientChanged) {
		t.Fatalf("Token on the next use = %v, want ErrClientChanged", err)
	}
}

// A refresh the vendor does not answer leaves the connection connected but
// says when it last failed; the next refresh that works clears that.
func TestARefreshTheVendorDoesNotAnswerIsNotWorkingForNow(t *testing.T) {
	t.Parallel()
	f := newVendor(t)
	f.connect(t, "alice")
	f.as.FailToken(true)
	_, err := f.v.Token(ctx, f.get(t), "alice")
	if !errors.Is(err, connectors.ErrUnavailable) || errors.Is(err, connectors.ErrNotConnected) {
		t.Fatalf("Token while the vendor answers 503 = %v, want ErrUnavailable", err)
	}
	got := f.connection(t, "alice")
	if got.Status != store.ConnectionActive || got.Problem != store.ProblemUnavailable || !got.ProblemAt.Equal(f.now.Truncate(time.Millisecond)) {
		t.Fatalf("connection while the vendor fails = %+v", got)
	}
	f.as.FailToken(false)
	if _, err := f.v.Token(ctx, f.get(t), "alice"); err != nil {
		t.Fatalf("Token once the vendor answers = %v", err)
	}
	if got := f.connection(t, "alice"); got.Problem != "" || !got.ProblemAt.IsZero() {
		t.Fatalf("connection after a refresh that worked = %+v", got)
	}
}

// When every connection to a connector is refused for the client, the
// client itself is what the vendor refuses: the pasted client is marked
// rejected for admins. The mark is a warning only: each connection still
// answers that it was made with settings that changed, so its person can
// connect again.
func TestEveryConnectionRefusedForTheClientMarksThePastedClient(t *testing.T) {
	t.Parallel()
	f := newVendor(t)
	f.connect(t, "alice")
	f.connect(t, "bob")
	f.as.SetClientSecret("secret-2")
	if _, err := f.v.Token(ctx, f.get(t), "alice"); !errors.Is(err, connectors.ErrClientChanged) {
		t.Fatalf("Token for alice = %v, want ErrClientChanged", err)
	}
	if f.rejected(t) {
		t.Fatal("one connection refused marked the connector")
	}
	if _, err := f.v.Token(ctx, f.get(t), "bob"); !errors.Is(err, connectors.ErrClientChanged) {
		t.Fatalf("Token for bob = %v, want ErrClientChanged", err)
	}
	if !f.rejected(t) {
		t.Fatal("every connection refused for the client left the connector unmarked")
	}
	if _, err := f.v.Token(ctx, f.get(t), "alice"); !errors.Is(err, connectors.ErrClientChanged) {
		t.Fatalf("Token for alice once the connector is marked = %v, want ErrClientChanged", err)
	}
}

// The mark blocks no sign-in: once the vendor takes the client again,
// people connect as before, and the mark stays until an admin saves the
// client again.
func TestAMarkedClientStillLetsPeopleConnect(t *testing.T) {
	t.Parallel()
	f := newVendor(t)
	f.as.SetClientSecret("secret-2")
	var oe *connectors.OAuthError
	if err := f.tryConnect(t, "carol"); !errors.As(err, &oe) || oe.Code != "invalid_client" {
		t.Fatalf("a sign-in with a refused client = %v, want invalid_client", err)
	}
	if !f.rejected(t) {
		t.Fatal("a sign-in refused for the client left the connector unmarked")
	}
	f.as.SetClientSecret(connectorstest.ClientSecret)
	f.connect(t, "alice")
	if _, err := f.v.Token(ctx, f.get(t), "alice"); err != nil {
		t.Fatalf("Token on a connector marked rejected = %v", err)
	}
	if !f.rejected(t) {
		t.Fatal("a sign-in that worked cleared the mark; only an admin's save does")
	}
}

// A Check while the vendor answers a server error says nothing new about
// the person's grant: a connection that needs connecting again stays so,
// with the problem it had, instead of turning back into connected.
func TestACheckTheVendorDoesNotAnswerKeepsANeedsReauthConnection(t *testing.T) {
	t.Parallel()
	f := newVendor(t)
	f.connect(t, "alice")
	f.as.RefuseRefresh(true)
	if _, err := f.v.Token(ctx, f.get(t), "alice"); !errors.Is(err, connectors.ErrNotConnected) {
		t.Fatalf("Token after the vendor refused the grant = %v, want ErrNotConnected", err)
	}
	if got := f.connection(t, "alice"); got.Status != store.ConnectionNeedsReauth {
		t.Fatalf("connection after the refused refresh = %+v", got)
	}
	f.as.RefuseRefresh(false)
	f.as.FailToken(true)
	if err := f.v.Check(ctx, f.get(t), "alice"); err != nil {
		t.Fatalf("Check while the vendor answers 503 = %v", err)
	}
	if got := f.connection(t, "alice"); got.Status != store.ConnectionNeedsReauth || got.Problem != store.ProblemInvalidGrant {
		t.Fatalf("connection after a Check the vendor did not answer = %+v, want %q with problem %q", got, store.ConnectionNeedsReauth, store.ProblemInvalidGrant)
	}
	if _, err := f.v.Token(ctx, f.get(t), "alice"); !errors.Is(err, connectors.ErrNotConnected) {
		t.Fatalf("Token after that Check = %v, want ErrNotConnected", err)
	}
}

// A Check that fails before it reaches the vendor (here the refresh token
// cannot be opened) leaves a connection that needs connecting again as it
// was too.
func TestACheckThatFailsKeepsANeedsReauthConnection(t *testing.T) {
	t.Parallel()
	f := newVendor(t)
	f.connect(t, "alice")
	f.as.RefuseRefresh(true)
	if _, err := f.v.Token(ctx, f.get(t), "alice"); !errors.Is(err, connectors.ErrNotConnected) {
		t.Fatalf("Token after the vendor refused the grant = %v, want ErrNotConnected", err)
	}
	other, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	wrongKey := vault.New(vault.Config{DB: f.db, Seal: other, OAuth: f.svc, Now: func() time.Time { return f.now }})
	if err := wrongKey.Check(ctx, f.get(t), "alice"); err == nil {
		t.Fatal("Check with a refresh token it cannot open succeeded")
	}
	if got := f.connection(t, "alice"); got.Status != store.ConnectionNeedsReauth || got.Problem != store.ProblemInvalidGrant {
		t.Fatalf("connection after a Check that failed = %+v, want %q with problem %q", got, store.ConnectionNeedsReauth, store.ProblemInvalidGrant)
	}
}
