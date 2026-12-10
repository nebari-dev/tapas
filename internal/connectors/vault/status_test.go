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
	if f.conn, err = f.reg.Create(ctx, alice, registry.Input{
		Slug: "fake", Name: "Fake", URL: mcp.URL, Enabled: true, AllowedGroups: []string{"*"},
		ClientID: connectorstest.ClientID, ClientSecret: connectorstest.ClientSecret,
	}); err != nil {
		t.Fatal(err)
	}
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
	f.as.SetLifetime(30 * time.Second)
	u, err := f.svc.Start(ctx, model.Actor{Person: person}, f.get(t), person)
	if err != nil {
		t.Fatal(err)
	}
	back, err := f.as.Authorize(u)
	if err != nil {
		t.Fatal(err)
	}
	g, err := f.svc.Complete(ctx, person, "fake", back.Get("state"), back.Get("code"), back.Get("iss"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.v.Put(ctx, model.Actor{Person: person}, g.Connector, person, g.Tokens); err != nil {
		t.Fatal(err)
	}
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
