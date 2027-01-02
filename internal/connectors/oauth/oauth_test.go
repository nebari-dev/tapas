package oauth_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tink-crypto/tink-go/v2/tink"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/catalog"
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

var (
	ctx   = context.Background()
	alice = model.Actor{Person: "alice"}
)

const (
	publicURL = "https://tapas.example.org"
	// redirectURI is the fixture connector's own redirect address.
	redirectURI = publicURL + "/settings/connections/callback/fake"
)

// loopback is the internal host the fakes listen on.
var loopback = []string{"127.0.0.1"}

type fixture struct {
	as   *connectorstest.AuthServer
	mcp  *connectorstest.Connector
	reg  *registry.Registry
	db   *store.Store
	svc  *oauth.Service
	key  tink.AEAD
	now  time.Time
	conn connectors.Connector
	// name is the brand the Service registers clients under.
	name string
}

// setup starts the fakes and a connector pointing at them. in changes the
// connector before it is created.
func setup(t *testing.T, o connectorstest.AuthServerOptions, in func(*registry.Input)) *fixture {
	t.Helper()
	f := &fixture{as: connectorstest.NewAuthServerWith(t, o), db: storetest.New(t), now: time.Now(), name: "Acme Lab"}
	f.mcp = connectorstest.NewOAuthConnector(t, f.as)
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	f.reg = registry.New(registry.Config{DB: f.db, Seal: key, InternalHosts: loopback})
	input := registry.Input{
		Slug: "fake", Name: "Fake", URL: f.mcp.URL, Enabled: true,
		ClientID: connectorstest.ClientID, ClientSecret: connectorstest.ClientSecret, Scopes: []string{"read", "write"},
		AllowedGroups: []string{"*"},
	}
	if in != nil {
		in(&input)
	}
	if f.conn, err = connOf(f.reg.Create(ctx, alice, input)); err != nil {
		t.Fatal(err)
	}
	f.key = key
	f.svc = f.replica()
	return f
}

// replica is a Service over the fixture's database and registry with its
// own (empty) cache, as another gateway replica has.
func (f *fixture) replica() *oauth.Service {
	return oauth.New(oauth.Config{
		DB: f.db, Seal: f.key, Clients: f.reg, HTTP: httpx.Guard{}.Client(), InternalHosts: loopback,
		PublicURL: publicURL, ClientName: f.name, Now: func() time.Time { return f.now },
	})
}

// signIn starts a sign-in for person and follows it at the fake vendor.
func (f *fixture) signIn(t *testing.T, person string) (authorize url.Values, back url.Values) {
	t.Helper()
	conn, err := f.reg.Get(ctx, f.conn.ID)
	if err != nil {
		t.Fatal(err)
	}
	u, err := f.svc.Start(ctx, model.Actor{Person: person}, conn, person)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	back, err = f.as.Authorize(u)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	return parsed.Query(), back
}

// completion is the sign-in the vendor sent the person back with, and the
// connector whose callback page it reached.
type completion struct{ slug, state, code, iss string }

func completionOf(back url.Values) completion {
	return completion{"fake", back.Get("state"), back.Get("code"), back.Get("iss")}
}

func (f *fixture) complete(person string, c completion) (vault.Grant, error) {
	return f.svc.Complete(ctx, person, c.slug, c.state, c.code, c.iss)
}

func TestCodeFlowWithDiscoveryAndAPastedClient(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	q, back := f.signIn(t, "alice")
	for k, want := range map[string]string{
		"response_type": "code", "client_id": connectorstest.ClientID, "redirect_uri": redirectURI,
		"code_challenge_method": "S256", "scope": "read write", "resource": f.mcp.URL,
	} {
		if q.Get(k) != want {
			t.Errorf("authorize %s = %q, want %q", k, q.Get(k), want)
		}
	}
	if raw, err := base64Len(q.Get("state")); err != nil || raw != 32 {
		t.Errorf("state %q is not 32 random bytes", q.Get("state"))
	}
	g, err := f.complete("alice", completionOf(back))
	if err != nil {
		t.Fatal(err)
	}
	if g.Connector.ID != f.conn.ID || g.Tokens.Refresh == "" || g.Tokens.Expiry.IsZero() {
		t.Fatalf("Complete = %+v", g.Connector.ID)
	}
	if !f.as.Valid(g.Tokens.Access, f.mcp.URL) {
		t.Fatal("the access token is not one the vendor issued for the connector")
	}
	if f.as.Registrations() != 0 {
		t.Fatal("registered a client although one was pasted")
	}
	if g.Tokens.Account != (vault.Account{}) {
		t.Fatalf("Account = %+v from an answer that names none", g.Tokens.Account)
	}
}

// The account a token endpoint names in its answer to the code exchange is
// kept: Slack's oauth.v2.access (authed_user.id) and oauth.v2.user.access
// (user_id), with the workspace in team.id. Half an account is none.
func TestTheAccountTheTokenEndpointNamesIsKept(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		answer map[string]any
		want   vault.Account
	}{
		{"authed_user", map[string]any{"team": map[string]any{"id": "T0001", "name": "Example"}, "authed_user": map[string]any{"id": "U0001"}}, vault.Account{Team: "T0001", User: "U0001"}},
		{"user_id", map[string]any{"team": map[string]any{"id": "T0001"}, "user_id": "U0001"}, vault.Account{Team: "T0001", User: "U0001"}},
		{"no team", map[string]any{"authed_user": map[string]any{"id": "U0001"}}, vault.Account{}},
		{"no user", map[string]any{"team": map[string]any{"id": "T0001"}}, vault.Account{}},
		{"not strings", map[string]any{"team": map[string]any{"id": 1}, "user_id": []string{"U0001"}}, vault.Account{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t, connectorstest.AuthServerOptions{CodeAnswer: tc.answer}, nil)
			_, back := f.signIn(t, "alice")
			g, err := f.complete("alice", completionOf(back))
			if err != nil {
				t.Fatal(err)
			}
			if g.Tokens.Account != tc.want {
				t.Fatalf("Account = %+v, want %+v", g.Tokens.Account, tc.want)
			}
		})
	}
}

// Without the hint in WWW-Authenticate, the metadata is found at its
// well-known path.
func TestDiscoveryWithoutTheMetadataHint(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	f.mcp.HideMetadataHint(true)
	_, back := f.signIn(t, "alice")
	if _, err := f.complete("alice", completionOf(back)); err != nil {
		t.Fatal(err)
	}
}

// Slack's shape: the 401 names metadata at the root well-known path, whose
// resource is the server's origin without the MCP path. The origin covers
// the MCP address, so the sign-in works, and the resource the metadata
// names is the one asked for at every step, refreshes on another replica
// included.
func TestDiscoveryOfMetadataNamingTheServersOrigin(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	origin := f.mcp.Origin()
	f.mcp.PublishMetadata("/.well-known/oauth-protected-resource/mcp", "")
	f.mcp.PublishMetadata(connectorstest.RootMetadataPath, origin)
	f.mcp.HintMetadata(connectorstest.RootMetadataPath)
	q, back := f.signIn(t, "alice")
	if q.Get("resource") != origin {
		t.Fatalf("authorize resource = %q, want %q", q.Get("resource"), origin)
	}
	g, err := f.complete("alice", completionOf(back))
	if err != nil {
		t.Fatal(err)
	}
	if !f.as.Valid(g.Tokens.Access, origin) {
		t.Fatal("the access token was not issued for the resource the metadata names")
	}
	conn, err := f.reg.Get(ctx, f.conn.ID)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := f.replica().Refresh(ctx, conn, g.Tokens.Refresh)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if !f.as.Valid(tok.Access, origin) {
		t.Fatal("the refreshed access token was not issued for the resource the metadata names")
	}
}

// When metadata for the exact MCP address is found too, it wins over
// metadata for a path above it.
func TestDiscoveryPrefersMetadataForTheExactAddress(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	f.mcp.PublishMetadata(connectorstest.RootMetadataPath, f.mcp.Origin())
	f.mcp.HintMetadata(connectorstest.RootMetadataPath)
	q, _ := f.signIn(t, "alice")
	if q.Get("resource") != f.mcp.URL {
		t.Fatalf("authorize resource = %q, want the MCP address %q", q.Get("resource"), f.mcp.URL)
	}
}

// Metadata whose resource does not cover the MCP address is not used:
// another host, port or scheme, a path that is not whole segments above
// the MCP path, a longer path, or a resource with a query or fragment.
func TestDiscoveryRefusesMetadataForAnotherResource(t *testing.T) {
	t.Parallel()
	for name, resource := range map[string]func(origin *url.URL) string{
		"another host":           func(o *url.URL) string { return "http://mcp.example.org:" + o.Port() },
		"another port":           func(o *url.URL) string { return "http://" + o.Hostname() + ":1" },
		"another scheme":         func(o *url.URL) string { return "https://" + o.Host },
		"part of a path segment": func(o *url.URL) string { return o.String() + "/m" },
		"a longer path":          func(o *url.URL) string { return o.String() + "/mcp/more" },
		"a query":                func(o *url.URL) string { return o.String() + "?tenant=a" },
		"a fragment":             func(o *url.URL) string { return o.String() + "#a" },
		"user info":              func(o *url.URL) string { return "http://alice@" + o.Host },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t, connectorstest.AuthServerOptions{}, nil)
			origin, err := url.Parse(f.mcp.Origin())
			if err != nil {
				t.Fatal(err)
			}
			f.mcp.PublishMetadata("/.well-known/oauth-protected-resource/mcp", "")
			f.mcp.PublishMetadata(connectorstest.RootMetadataPath, resource(origin))
			f.mcp.HintMetadata(connectorstest.RootMetadataPath)
			var oe *connectors.OAuthError
			if _, err := f.svc.Start(ctx, alice, f.conn, "alice"); !errors.As(err, &oe) || oe.Code != connectors.CodeDiscovery {
				t.Fatalf("Start = %v, want a discovery error", err)
			}
		})
	}
}

// A resource other than the MCP address is trusted only from the document
// at its own well-known address, which only the owner of the origin
// serves: a document elsewhere on the host, such as one a tenant behind a
// shared gateway hints at, cannot widen the audience to the whole host.
func TestDiscoveryRefusesTheOriginNamedAwayFromItsWellKnownAddress(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	f.mcp.PublishMetadata("/.well-known/oauth-protected-resource/mcp", "")
	f.mcp.PublishMetadata(connectorstest.RootMetadataPath+"/tenant", f.mcp.Origin())
	f.mcp.HintMetadata(connectorstest.RootMetadataPath + "/tenant")
	var oe *connectors.OAuthError
	if _, err := f.svc.Start(ctx, alice, f.conn, "alice"); !errors.As(err, &oe) || oe.Code != connectors.CodeDiscovery {
		t.Fatalf("Start = %v, want a discovery error", err)
	}
}

// A connector address with a query (tenants told apart by it) only takes
// metadata naming that address exactly.
func TestDiscoveryOfAnAddressWithAQueryNeedsAnExactResource(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, func(in *registry.Input) { in.URL += "?tenant=a" })
	f.mcp.PublishMetadata("/.well-known/oauth-protected-resource/mcp", "")
	f.mcp.PublishMetadata(connectorstest.RootMetadataPath, f.mcp.Origin())
	f.mcp.HintMetadata(connectorstest.RootMetadataPath)
	var oe *connectors.OAuthError
	if _, err := f.svc.Start(ctx, alice, f.conn, "alice"); !errors.As(err, &oe) || oe.Code != connectors.CodeDiscovery {
		t.Fatalf("Start = %v, want a discovery error", err)
	}
}

// When a place that may hold metadata for the exact address fails, a
// resource above it is not used in its stead.
func TestDiscoveryDoesNotFallBackToTheOriginWhenAnotherPlaceFails(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	f.mcp.BreakMetadata("/.well-known/oauth-protected-resource/mcp")
	f.mcp.PublishMetadata(connectorstest.RootMetadataPath, f.mcp.Origin())
	f.mcp.HintMetadata(connectorstest.RootMetadataPath)
	var oe *connectors.OAuthError
	if _, err := f.svc.Start(ctx, alice, f.conn, "alice"); !errors.As(err, &oe) || oe.Code != connectors.CodeDiscovery {
		t.Fatalf("Start = %v, want a discovery error", err)
	}
}

// Once pinned, a resource the metadata names differently counts as the
// server moving, as another issuer does: the pinned one is never changed
// silently.
func TestAChangedResourceIsAMove(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	f.mcp.PublishMetadata("/.well-known/oauth-protected-resource/mcp", "")
	f.mcp.PublishMetadata(connectorstest.RootMetadataPath, f.mcp.Origin())
	f.mcp.HintMetadata(connectorstest.RootMetadataPath)
	f.signIn(t, "alice")
	f.mcp.PublishMetadata("/.well-known/oauth-protected-resource/mcp", f.mcp.URL)
	if _, err := f.replica().Start(ctx, alice, f.get(t), "alice"); !errors.Is(err, connectors.ErrServerMoved) {
		t.Fatalf("Start after the resource changed = %v, want ErrServerMoved", err)
	}
}

// A server pinned before the resource was kept with it was found with
// metadata naming the connector's address, which is still asked for.
func TestAServerPinnedWithoutAResourceAsksForTheConnectorsAddress(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	conn, err := f.reg.Pin(ctx, alice, f.conn, connectors.AuthServer{
		Issuer: f.as.URL, AuthorizeURL: f.as.URL + "/authorize", TokenURL: f.as.URL + "/token",
		RevokeURL: f.as.URL + "/revoke", IssParameter: true, TokenAuthMethods: []string{"client_secret_basic"},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.conn = conn
	q, back := f.signIn(t, "alice")
	if q.Get("resource") != f.mcp.URL {
		t.Fatalf("authorize resource = %q, want %q", q.Get("resource"), f.mcp.URL)
	}
	g, err := f.complete("alice", completionOf(back))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.replica().Refresh(ctx, f.get(t), g.Tokens.Refresh); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
}

// With no pasted client, Tapas registers one once and keeps it on the
// connector.
func TestDynamicRegistration(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, func(in *registry.Input) { in.ClientID, in.ClientSecret = "", "" })
	q, back := f.signIn(t, "alice")
	if _, err := f.complete("alice", completionOf(back)); err != nil {
		t.Fatal(err)
	}
	conn, err := f.reg.Get(ctx, f.conn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if conn.OAuth.Registration != connectors.RegistrationDynamic || conn.OAuth.ClientID != q.Get("client_id") || !conn.OAuth.SecretStored {
		t.Fatalf("connector OAuth = %+v, authorize client_id %q", conn.OAuth, q.Get("client_id"))
	}
	_, back = f.signIn(t, "bob")
	if _, err := f.complete("bob", completionOf(back)); err != nil {
		t.Fatal(err)
	}
	if n := f.as.Registrations(); n != 1 {
		t.Fatalf("%d registrations, want 1", n)
	}
}

// The vendor shows the registered client's name on its consent screen, so
// the client is registered under the install's brand. A client already
// registered is kept when the brand changes: no new registration, and the
// people connected through it stay connected.
func TestDynamicRegistrationNamesTheBrandAndKeepsTheClient(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, func(in *registry.Input) { in.ClientID, in.ClientSecret = "", "" })
	q, back := f.signIn(t, "alice")
	g, err := f.complete("alice", completionOf(back))
	if err != nil {
		t.Fatal(err)
	}
	if got := f.as.RegisteredNames(); len(got) != 1 || got[0] != "Acme Lab" {
		t.Fatalf("registered as %q, want Acme Lab", got)
	}
	f.name = "Acme Cloud"
	f.svc = f.replica()
	q2, back := f.signIn(t, "bob")
	if _, err := f.complete("bob", completionOf(back)); err != nil {
		t.Fatal(err)
	}
	if n := f.as.Registrations(); n != 1 || q2.Get("client_id") != q.Get("client_id") {
		t.Fatalf("%d registrations, client %q then %q: a renamed brand must keep the client", n, q.Get("client_id"), q2.Get("client_id"))
	}
	if _, err := f.svc.Refresh(ctx, f.get(t), g.Tokens.Refresh); err != nil {
		t.Fatalf("alice's connection after the rename: %v", err)
	}
}

// A server that registers every client as public (no secret, auth method
// none, whatever was asked; Greenhouse does) still signs people in and
// refreshes: the client id goes in the body, with PKCE.
func TestDynamicRegistrationOfAPublicClient(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{PublicClients: true}, func(in *registry.Input) { in.ClientID, in.ClientSecret = "", "" })
	_, back := f.signIn(t, "alice")
	g, err := f.complete("alice", completionOf(back))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := f.reg.Get(ctx, f.conn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if conn.OAuth.Registration != connectors.RegistrationDynamic || conn.OAuth.SecretStored {
		t.Fatalf("connector OAuth = %+v, want a dynamic client with no secret", conn.OAuth)
	}
	tok, err := f.svc.Refresh(ctx, conn, g.Tokens.Refresh)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if !f.as.Valid(tok.Access, f.mcp.URL) {
		t.Fatal("the refreshed access token is not one the vendor issued")
	}
	if err := f.svc.Revoke(ctx, conn, tok.Refresh, "refresh_token"); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if r := f.as.Revocations(); len(r) != 1 || r[0].Token != tok.Refresh {
		t.Fatalf("revocations %+v", r)
	}
}

func TestNoClientAndNoRegistrationNeedsAClient(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{NoRegistration: true}, func(in *registry.Input) { in.ClientID, in.ClientSecret = "", "" })
	if _, err := f.svc.Start(ctx, alice, f.conn, "alice"); !errors.Is(err, connectors.ErrNeedsClient) {
		t.Fatalf("Start = %v, want ErrNeedsClient", err)
	}
}

// Static endpoints on the row win over discovery, and send no resource.
func TestStaticEndpoints(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	in := registry.Input{
		Name: "Fake", URL: f.mcp.URL, Enabled: true,
		ClientID: connectorstest.ClientID, ClientSecret: connectorstest.ClientSecret, AllowedGroups: []string{"*"},
		AuthorizeURL: f.as.URL + "/authorize", TokenURL: f.as.URL + "/token", RevokeURL: f.as.URL + "/revoke", Rev: f.conn.Rev,
	}
	var err error
	if f.conn, err = connOf(f.reg.Update(ctx, alice, f.conn.ID, in)); err != nil {
		t.Fatal(err)
	}
	f.mcp.HideMetadataHint(true)
	q, back := f.signIn(t, "alice")
	if q.Has("resource") {
		t.Fatalf("static endpoints sent resource %q", q.Get("resource"))
	}
	g, err := f.complete("alice", completionOf(back))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Revoke(ctx, f.conn, g.Tokens.Refresh, "refresh_token"); err != nil {
		t.Fatal(err)
	}
	if r := f.as.Revocations(); len(r) != 1 || r[0].Token != g.Tokens.Refresh || r[0].Hint != "refresh_token" {
		t.Fatalf("revocations = %+v", r)
	}
}

// A catalogue entry's extra authorize parameters go with each sign-in:
// Google's ask for offline access, without which it issues no refresh
// token. They stay on the connector when the admin changes it.
func TestACatalogueEntrysAuthorizeParamsAreSent(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, func(in *registry.Input) { in.CatalogID = "google-gmail" })
	conn, err := f.reg.Update(ctx, alice, f.conn.ID, registry.Input{
		Name: "Fake", URL: f.mcp.URL, Enabled: true, ClientID: connectorstest.ClientID, ClientSecret: connectorstest.ClientSecret,
		AllowedGroups: []string{"*"}, AuthorizeURL: f.as.URL + "/authorize", TokenURL: f.as.URL + "/token", Rev: f.conn.Rev,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.conn = conn.Connector
	q, back := f.signIn(t, "alice")
	if q.Get("access_type") != "offline" || q.Get("prompt") != "consent" {
		t.Fatalf("authorize query %v lacks offline access", q)
	}
	if q.Get("client_id") != connectorstest.ClientID || q.Get("redirect_uri") != redirectURI {
		t.Fatalf("authorize query %v", q)
	}
	if _, err := f.complete("alice", completionOf(back)); err != nil {
		t.Fatal(err)
	}
}

// A connector made without a catalogue entry sends no extra parameter.
func TestACustomConnectorSendsNoExtraAuthorizeParams(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	q, _ := f.signIn(t, "alice")
	if q.Has("access_type") || q.Has("prompt") {
		t.Fatalf("authorize query %v", q)
	}
}

func TestStaticEndpointsWithoutAClientNeedAClient(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	conn, err := f.reg.Update(ctx, alice, f.conn.ID, registry.Input{
		Name: "Fake", URL: f.mcp.URL, Enabled: true, AllowedGroups: []string{"*"},
		AuthorizeURL: f.as.URL + "/authorize", TokenURL: f.as.URL + "/token", Rev: f.conn.Rev,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Start(ctx, alice, conn.Connector, "alice"); !errors.Is(err, connectors.ErrNeedsClient) {
		t.Fatalf("Start = %v, want ErrNeedsClient", err)
	}
}

// Only the person who started a sign-in finishes it; a refused attempt
// spends the state.
func TestWrongPersonIsRefusedAndTheStateIsSpent(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	_, back := f.signIn(t, "alice")
	if _, err := f.complete("bob", completionOf(back)); !errors.Is(err, connectors.ErrSignInExpired) {
		t.Fatalf("bob completes alice's sign-in: %v, want ErrSignInExpired", err)
	}
	if _, err := f.complete("alice", completionOf(back)); !errors.Is(err, connectors.ErrSignInExpired) {
		t.Fatalf("alice after bob tried: %v, want ErrSignInExpired", err)
	}
	if f.as.Exchanges() != 0 {
		t.Fatal("a refused sign-in reached the token endpoint")
	}
}

// salesTeam is a shared connection an admin signs in for.
var salesTeam = store.SharedSignIn{Name: "Sales", Places: []store.SharedPlace{{Kind: store.PlaceGroup, Name: "team"}}}

// A sign-in an admin starts for a shared connection finishes as one, as
// chosen at the start; a person's own sign-in is
// never one.
func TestASharedSignInFinishesAsTheSharedConnection(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	conn, err := f.reg.Get(ctx, f.conn.ID)
	if err != nil {
		t.Fatal(err)
	}
	u, err := f.svc.StartShared(ctx, model.Actor{Person: "admin"}, conn, "admin", salesTeam)
	if err != nil {
		t.Fatal(err)
	}
	back, err := f.as.Authorize(u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.complete("alice", completionOf(back)); !errors.Is(err, connectors.ErrSignInExpired) {
		t.Fatalf("alice completes the admin's shared sign-in: %v", err)
	}
	u, _ = f.svc.StartShared(ctx, model.Actor{Person: "admin"}, conn, "admin", salesTeam)
	back, _ = f.as.Authorize(u)
	g, err := f.complete("admin", completionOf(back))
	if err != nil || g.Shared == nil || g.Shared.Name != "Sales" || len(g.Shared.Places) != 1 {
		t.Fatalf("Complete = %+v, %v", g, err)
	}
	_, back = f.signIn(t, "admin")
	if g, err := f.complete("admin", completionOf(back)); err != nil || g.Shared != nil || g.Tokens.Identity != (vault.Identity{}) {
		t.Fatalf("own sign-in = shared %v, %v", g.Shared, err)
	}
}

// idToken is an ID token of claims, signed by nobody: it comes from the
// token endpoint itself.
func idToken(claims map[string]any) string {
	b, _ := json.Marshal(claims)
	return "e30." + base64.RawURLEncoding.EncodeToString(b) + ".c2ln"
}

// A shared sign-in keeps which account the service says it is, by an ID
// token for this client or as Slack names it, and nothing when it does not
// say or says it for somebody else.
func TestASharedSignInNamesItsAccount(t *testing.T) {
	t.Parallel()
	soon := time.Now().Add(time.Hour).Unix()
	claims := func(change map[string]any) map[string]any {
		c := map[string]any{"iss": "https://id.example.com", "sub": "42", "aud": connectorstest.ClientID, "exp": soon, "email": "sales@example.com", "email_verified": true}
		for k, v := range change {
			c[k] = v
		}
		return map[string]any{"id_token": idToken(c)}
	}
	for _, tc := range []struct {
		name   string
		answer map[string]any
		want   vault.Identity
	}{
		{"an email", claims(nil), vault.Identity{ID: "id.example.com 42", Name: "sales@example.com"}},
		{"several audiences", claims(map[string]any{"aud": []string{"other", connectorstest.ClientID}}), vault.Identity{ID: "id.example.com 42", Name: "sales@example.com"}},
		{"an email nobody checked", claims(map[string]any{"email_verified": false, "preferred_username": "sales"}), vault.Identity{ID: "id.example.com 42", Name: "sales"}},
		{"no name", claims(map[string]any{"email": ""}), vault.Identity{ID: "id.example.com 42"}},
		{"unseen characters", claims(map[string]any{"email": "sales\u202e\n@example.com"}), vault.Identity{ID: "id.example.com 42", Name: "sales@example.com"}},
		{"another client's", claims(map[string]any{"aud": "other"}), vault.Identity{}},
		{"expired", claims(map[string]any{"exp": soon - 7200}), vault.Identity{}},
		{"no subject", claims(map[string]any{"sub": ""}), vault.Identity{}},
		{"not a token", map[string]any{"id_token": "x"}, vault.Identity{}},
		{"slack", map[string]any{"team": map[string]any{"id": "T1", "name": "Example"}, "authed_user": map[string]any{"id": "U1"}}, vault.Identity{ID: "T1 U1", Name: "Example, user U1"}},
		{"nothing", nil, vault.Identity{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t, connectorstest.AuthServerOptions{CodeAnswer: tc.answer}, nil)
			f.withStaticEndpoints(t)
			u, err := f.svc.StartShared(ctx, model.Actor{Person: "admin"}, f.conn, "admin", salesTeam)
			if err != nil {
				t.Fatal(err)
			}
			back, err := f.as.Authorize(u)
			if err != nil {
				t.Fatal(err)
			}
			g, err := f.complete("admin", completionOf(back))
			if err != nil || g.Tokens.Identity != tc.want {
				t.Fatalf("Identity = %+v, %v, want %+v", g.Tokens.Identity, err, tc.want)
			}
		})
	}
}

// Google names the account only when asked. Tapas asks for its name at a
// shared sign-in alone, for its id at a person's own too, and asks only
// Google: another server may refuse the scopes.
func TestASharedSignInAsksGoogleWhichAccountItIs(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, func(in *registry.Input) { in.CatalogID = "google-gmail" })
	e, _ := catalog.Get("google-gmail")
	google, err := connOf(f.reg.Update(ctx, alice, f.conn.ID, registry.Input{
		Name: "Gmail", URL: f.mcp.URL, Enabled: true, ClientID: connectorstest.ClientID, ClientSecret: connectorstest.ClientSecret, Scopes: []string{"mail"},
		AllowedGroups: []string{"*"}, AuthorizeURL: e.OAuth.AuthorizeURL, TokenURL: e.OAuth.TokenURL, Rev: f.conn.Rev,
	}))
	if err != nil {
		t.Fatal(err)
	}
	other := google
	other.OAuth.AuthorizeURL = f.as.URL + "/authorize"
	shared := func(c connectors.Connector) (string, error) {
		return f.svc.StartShared(ctx, model.Actor{Person: "admin"}, c, "admin", salesTeam)
	}
	own := func(c connectors.Connector) (string, error) {
		return f.svc.Start(ctx, model.Actor{Person: "admin"}, c, "admin")
	}
	for _, tc := range []struct {
		name  string
		start func(connectors.Connector) (string, error)
		conn  connectors.Connector
		want  string
	}{{"shared", shared, google, "mail openid email"}, {"her own", own, google, "mail openid"}, {"another server", shared, other, "mail"}} {
		raw, err := tc.start(tc.conn)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(raw)
		if err != nil || u.Query().Get("scope") != tc.want {
			t.Errorf("%s: scope %q, %v, want %q", tc.name, u.Query().Get("scope"), err, tc.want)
		}
	}
}

// A person's own sign-in keeps the id of the account where the service gives
// it, the same one a shared sign-in to it has, and not what it is called.
func TestAnOwnSignInKeepsTheAccountsID(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{CodeAnswer: map[string]any{"id_token": idToken(map[string]any{
		"iss": "https://id.example.com", "sub": "42", "aud": connectorstest.ClientID, "exp": time.Now().Add(time.Hour).Unix(), "email": "alice@example.com",
	})}}, nil)
	f.withStaticEndpoints(t)
	_, back := f.signIn(t, "alice")
	g, err := f.complete("alice", completionOf(back))
	if err != nil || g.Tokens.Account.ID() != "id.example.com 42" || g.Tokens.Identity != (vault.Identity{}) {
		t.Fatalf("Account = %+v, Identity = %+v, %v", g.Tokens.Account, g.Tokens.Identity, err)
	}
}

// Revoking a token at Google ends all Google gave for the account, so the
// connectors that revoke there are named, made from the catalogue or not;
// where a token ends alone none is.
func TestTheRevokerKnowsWhatElseItEnds(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	f.signIn(t, "alice") // pins its server, which revokes one token at a time
	alone, err := f.svc.RevokerFor(ctx, f.get(t))
	if err != nil || alone.Revoke == nil || alone.Reaches != nil || alone.AccessURL != "" {
		t.Fatalf("RevokerFor = %+v, %v", alone, err)
	}
	e, _ := catalog.Get("google-gmail")
	var ids []string
	for _, slug := range []string{"mail", "files"} {
		c, err := connOf(f.reg.Create(ctx, alice, registry.Input{
			Slug: slug, Name: slug, URL: f.mcp.URL, AllowedGroups: []string{"*"}, ClientID: "client-" + slug, ClientSecret: "secret",
			AuthorizeURL: e.OAuth.AuthorizeURL, TokenURL: e.OAuth.TokenURL, RevokeURL: e.OAuth.RevokeURL,
		}))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, c.ID)
	}
	c, err := f.reg.Get(ctx, ids[0])
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.svc.RevokerFor(ctx, c)
	if err != nil || r.Reaches == nil || r.AccessURL != e.OAuth.AccessURL {
		t.Fatalf("RevokerFor = %+v, %v", r, err)
	}
	got, err := r.Reaches(ctx)
	slices.Sort(got)
	slices.Sort(ids)
	if err != nil || !slices.Equal(got, ids) {
		t.Fatalf("Reaches = %v, %v, want %v", got, err, ids)
	}
}

func TestStateIsSingleUse(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	_, back := f.signIn(t, "alice")
	if _, err := f.complete("alice", completionOf(back)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.complete("alice", completionOf(back)); !errors.Is(err, connectors.ErrSignInExpired) {
		t.Fatalf("second Complete = %v, want ErrSignInExpired", err)
	}
	if _, err := f.complete("alice", completion{slug: "fake", state: "made-up", code: "x"}); !errors.Is(err, connectors.ErrSignInExpired) {
		t.Fatalf("unknown state = %v, want ErrSignInExpired", err)
	}
}

func TestExpiredStateFails(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	_, back := f.signIn(t, "alice")
	f.now = f.now.Add(oauth.StateTTL + time.Second)
	if _, err := f.complete("alice", completionOf(back)); !errors.Is(err, connectors.ErrSignInExpired) {
		t.Fatalf("Complete after the state expired = %v, want ErrSignInExpired", err)
	}
}

// save saves the fixture connector as setup made it, changed by change.
func (f *fixture) save(t *testing.T, change func(*registry.Input)) {
	t.Helper()
	cur, err := f.reg.Get(ctx, f.conn.ID)
	if err != nil {
		t.Fatal(err)
	}
	in := registry.Input{
		Name: cur.Name, URL: cur.URL, Enabled: cur.Enabled, ClientID: cur.OAuth.ClientID,
		Scopes: cur.Scopes, AllowedGroups: cur.AllowedGroups, ToolModes: cur.ToolModes, Rev: cur.Rev,
	}
	change(&in)
	if _, err := f.reg.Update(ctx, alice, f.conn.ID, in); err != nil {
		t.Fatal(err)
	}
}

// A change to a connector that leaves its tokens good (a new name, tool
// modes, a tools refresh) does not spoil a sign-in in progress.
func TestASignInSurvivesAChangeThatKeepsTheTokensGood(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	_, back := f.signIn(t, "alice")
	f.save(t, func(in *registry.Input) {
		in.Name, in.ToolModes = "Renamed", map[string]connectors.ToolMode{"echo": connectors.ToolRead}
	})
	if _, err := f.reg.SetTools(ctx, alice, f.conn.ID, nil); err != nil {
		t.Fatal(err)
	}
	g, err := f.complete("alice", completionOf(back))
	if err != nil {
		t.Fatalf("Complete after a rename = %v", err)
	}
	if g.Connector.Name != "Renamed" {
		t.Fatalf("Complete = %+v, want the connector as it is now", g.Connector)
	}
}

// A sign-in is refused once the connector's address or client changed
// since it started: its tokens would belong to the old ones.
func TestConnectorMovedSinceStartFails(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*registry.Input){
		"address":   func(in *registry.Input) { in.URL += "/" },
		"client id": func(in *registry.Input) { in.ClientID = "client-2" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t, connectorstest.AuthServerOptions{}, nil)
			_, back := f.signIn(t, "alice")
			f.save(t, func(in *registry.Input) {
				change(in)
				in.ClientSecret = connectorstest.ClientSecret
			})
			if _, err := f.complete("alice", completionOf(back)); !errors.Is(err, connectors.ErrSignInExpired) {
				t.Fatalf("Complete after a new %s = %v, want ErrSignInExpired", name, err)
			}
		})
	}
}

// An answer naming another issuer is refused when the server said it names
// itself (RFC 9207).
func TestIssuerMismatchFails(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	_, back := f.signIn(t, "alice")
	c := completionOf(back)
	c.iss = "https://as.example.org"
	var oe *connectors.OAuthError
	if _, err := f.complete("alice", c); !errors.As(err, &oe) || oe.Code != connectors.CodeIssuer {
		t.Fatalf("Complete with another iss = %v", err)
	}
	if f.as.Exchanges() != 0 {
		t.Fatal("the code was exchanged")
	}
}

// Each connector has its own redirect address, and a sign-in finishes only
// on the callback page of the connector it was started for (OAuth mix-up
// defence): what came back on another connector's page is refused before
// the code is exchanged.
func TestASignInFinishesOnlyOnItsConnectorsCallback(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	q, back := f.signIn(t, "alice")
	if q.Get("redirect_uri") != redirectURI {
		t.Fatalf("redirect_uri %q, want %q", q.Get("redirect_uri"), redirectURI)
	}
	c := completionOf(back)
	c.slug = "other"
	var oe *connectors.OAuthError
	if _, err := f.complete("alice", c); !errors.As(err, &oe) || oe.Code != connectors.CodeRedirect {
		t.Fatalf("Complete on another connector's page = %v", err)
	}
	if f.as.Exchanges() != 0 {
		t.Fatal("the code was exchanged")
	}
}

// An answer that names another issuer is refused even from a server that
// did not say it sends iss (the sign-in still knows the pinned issuer), and
// one without iss is refused when the server says it sends it.
func TestAnIssuerTheSignInDidNotExpectIsRefused(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{NoIssParameter: true}, nil)
	_, back := f.signIn(t, "alice")
	c := completionOf(back)
	c.iss = "https://as.example.org"
	var oe *connectors.OAuthError
	if _, err := f.complete("alice", c); !errors.As(err, &oe) || oe.Code != connectors.CodeIssuer {
		t.Fatalf("another iss from a server that does not advertise it = %v", err)
	}

	g := setup(t, connectorstest.AuthServerOptions{}, nil)
	_, back = g.signIn(t, "alice")
	c = completionOf(back)
	c.iss = ""
	if _, err := g.complete("alice", c); !errors.As(err, &oe) || oe.Code != connectors.CodeIssuer {
		t.Fatalf("no iss from a server that sends it = %v", err)
	}
	if f.as.Exchanges()+g.as.Exchanges() != 0 {
		t.Fatal("a code was exchanged")
	}
}

func TestServerWithoutS256IsRefused(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{PlainOnly: true}, nil)
	var oe *connectors.OAuthError
	if _, err := f.svc.Start(ctx, alice, f.conn, "alice"); !errors.As(err, &oe) || oe.Code != connectors.CodeNoPKCE {
		t.Fatalf("Start = %v, want %s", err, connectors.CodeNoPKCE)
	}
}

// A bad code comes back as the vendor's error code only.
func TestBadCodeIsAnOAuthError(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	_, back := f.signIn(t, "alice")
	c := completionOf(back)
	c.code = "code-wrong"
	var oe *connectors.OAuthError
	if _, err := f.complete("alice", c); !errors.As(err, &oe) || oe.Code != "invalid_grant" {
		t.Fatalf("Complete with a bad code = %v", err)
	}
}

func TestRefreshRotatesAndInvalidGrant(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	_, back := f.signIn(t, "alice")
	g, err := f.complete("alice", completionOf(back))
	if err != nil {
		t.Fatal(err)
	}
	next, err := f.svc.Refresh(ctx, f.get(t), g.Tokens.Refresh)
	if err != nil {
		t.Fatal(err)
	}
	if next.Access == g.Tokens.Access || next.Refresh == "" || next.Refresh == g.Tokens.Refresh || !f.as.Valid(next.Access, f.mcp.URL) {
		t.Fatal("refresh did not rotate the tokens")
	}
	f.as.RefuseRefresh(true)
	if _, err := f.svc.Refresh(ctx, f.get(t), next.Refresh); !connectors.IsInvalidGrant(err) {
		t.Fatalf("Refresh while refused = %v, want invalid_grant", err)
	}
}

// Before any sign-in no server is pinned, so nothing is refreshed or
// revoked anywhere.
func TestNothingIsSentBeforeAServerIsPinned(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	var oe *connectors.OAuthError
	if _, err := f.svc.Refresh(ctx, f.conn, "rt-1"); !errors.As(err, &oe) || oe.Code != connectors.CodeDiscovery {
		t.Fatalf("Refresh = %v", err)
	}
	if err := f.svc.Revoke(ctx, f.conn, "at-1", "access_token"); !errors.As(err, &oe) || oe.Code != connectors.CodeDiscovery {
		t.Fatalf("Revoke = %v", err)
	}
	if f.as.Refreshes() != 0 || len(f.as.Revocations()) != 0 {
		t.Fatal("a token was sent")
	}
}

func TestRevokeWithoutAnEndpoint(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{NoRevocation: true}, nil)
	f.signIn(t, "alice")
	if err := f.svc.Revoke(ctx, f.get(t), "at-1", "access_token"); !errors.Is(err, vault.ErrNoRevocation) {
		t.Fatalf("Revoke = %v, want ErrNoRevocation", err)
	}
}

// base64Len is the decoded length of a base64url value without padding.
func base64Len(s string) (int, error) {
	if strings.ContainsAny(s, "+/=") {
		return 0, errors.New("not base64url")
	}
	return len(s) * 6 / 8, nil
}

// get is the connector as stored now.
func (f *fixture) get(t *testing.T) connectors.Connector {
	t.Helper()
	c, err := f.reg.Get(ctx, f.conn.ID)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The authorization server is pinned at the first sign-in. When the MCP
// server's metadata later names another one, finishing a sign-in, refreshing
// and revoking still go to the first, even on a replica that never saw it
// (no cache), and no new sign-in starts until an admin saves the connector
// again, with the client secret, which forgets what people connected.
func TestTheAuthorizationServerIsPinnedAtTheFirstSignIn(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	_, back := f.signIn(t, "alice")
	g, err := f.complete("alice", completionOf(back))
	if err != nil {
		t.Fatal(err)
	}
	_, pending := f.signIn(t, "bob")
	if s := f.get(t).OAuth.Server; s == nil || s.Issuer != f.as.URL || s.TokenURL != f.as.URL+"/token" {
		t.Fatalf("pinned %+v", s)
	}

	other := connectorstest.NewAuthServer(t)
	f.mcp.Advertise(other.URL)
	replica := f.replica()
	if _, err := replica.Complete(ctx, "bob", "fake", pending.Get("state"), pending.Get("code"), pending.Get("iss")); err != nil {
		t.Fatalf("Complete on another replica: %v", err)
	}
	conn := f.get(t)
	if _, err := replica.Refresh(ctx, conn, g.Tokens.Refresh); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if err := replica.Revoke(ctx, conn, g.Tokens.Access, "access_token"); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if other.Exchanges()+other.Refreshes() != 0 || len(other.Revocations()) != 0 {
		t.Fatal("a code or token went to the newly named server")
	}
	if _, err := replica.Start(ctx, alice, conn, "carol"); !errors.Is(err, connectors.ErrServerMoved) {
		t.Fatalf("Start after the server moved = %v, want ErrServerMoved", err)
	}
	conn = f.get(t)
	if conn.OAuth.Server == nil || !conn.OAuth.Server.Moved || conn.OAuth.Server.Issuer != f.as.URL {
		t.Fatalf("after the move %+v", conn.OAuth.Server)
	}

	// Saving it again needs the secret, then pins the new server.
	in := registry.Input{
		Name: conn.Name, URL: conn.URL, Enabled: true, ClientID: conn.OAuth.ClientID,
		Scopes: conn.Scopes, AllowedGroups: conn.AllowedGroups, Rev: conn.Rev,
	}
	var fe *connectors.FieldError
	if _, err := f.reg.Update(ctx, alice, conn.ID, in); !errors.As(err, &fe) || fe.Field != "oauth.clientSecret" {
		t.Fatalf("save without the secret = %v", err)
	}
	in.ClientSecret = connectorstest.ClientSecret
	if conn, err = connOf(f.reg.Update(ctx, alice, conn.ID, in)); err != nil {
		t.Fatal(err)
	}
	u, err := replica.Start(ctx, alice, conn, "carol")
	if err != nil || !strings.HasPrefix(u, other.URL+"/authorize?") {
		t.Fatalf("Start after the save = %q, %v", u, err)
	}
	if s := f.get(t).OAuth.Server; s == nil || s.Issuer != other.URL || s.Moved {
		t.Fatalf("pinned after the save %+v", s)
	}
}

// An in-cluster connector and its authorization server on plain http under
// names listed in connectors.internalHosts (not loopback, the one case the
// MCP SDK's own discovery allows) are discovered and signed in to.
func TestDiscoveryOfAnInternalHostByName(t *testing.T) {
	t.Parallel()
	as := connectorstest.NewAuthServer(t)
	mcp := connectorstest.NewOAuthConnector(t, as)
	// Each fake answers under an in-cluster style name; the client dials
	// that name to the fake's loopback port.
	names := map[string]string{}
	rename := func(raw, name string) string {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		names[name+":"+u.Port()] = u.Host
		u.Host = name + ":" + u.Port()
		return u.String()
	}
	as.URL = rename(as.URL, "auth.connectors.svc")
	mcp.URL = rename(mcp.URL, "mcp-x.connectors.svc")
	mcp.Advertise(as.URL)
	mcp.HideMetadataHint(true)
	internal := []string{"auth.connectors.svc", "mcp-x.connectors.svc"}
	dial := &net.Dialer{}
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if to, ok := names[addr]; ok {
			return dial.DialContext(ctx, network, to)
		}
		return nil, errors.New("not a test host: " + addr)
	}}}

	db := storetest.New(t)
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	reg := registry.New(registry.Config{DB: db, Seal: key, InternalHosts: internal})
	conn, err := reg.Create(ctx, alice, registry.Input{
		Slug: "fake", Name: "Fake", URL: mcp.URL, Enabled: true,
		ClientID: connectorstest.ClientID, ClientSecret: connectorstest.ClientSecret, AllowedGroups: []string{"*"},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := oauth.New(oauth.Config{DB: db, Seal: key, Clients: reg, HTTP: hc, InternalHosts: internal, PublicURL: publicURL, Now: time.Now})
	u, err := svc.Start(ctx, alice, conn.Connector, "alice")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !strings.HasPrefix(u, as.URL+"/authorize?") {
		t.Fatalf("authorize address %s, want one at %s", u, as.URL)
	}
	// The browser's side: reach the fake's authorize page on loopback.
	parsed, _ := url.Parse(u)
	parsed.Host = names[parsed.Host]
	back, err := as.Authorize(parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	g, err := svc.Complete(ctx, "alice", "fake", back.Get("state"), back.Get("code"), back.Get("iss"))
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if !as.Valid(g.Tokens.Access, mcp.URL) {
		t.Fatal("the access token is not one the vendor issued for the connector")
	}
}

// withStaticEndpoints makes the fixture connector use the fake's endpoints
// as static ones, so its token endpoint is known before any sign-in.
func (f *fixture) withStaticEndpoints(t *testing.T) {
	t.Helper()
	in := registry.Input{
		Name: "Fake", URL: f.mcp.URL, Enabled: true,
		ClientID: connectorstest.ClientID, ClientSecret: connectorstest.ClientSecret, AllowedGroups: []string{"*"},
		AuthorizeURL: f.as.URL + "/authorize", TokenURL: f.as.URL + "/token", Rev: f.conn.Rev,
	}
	var err error
	if f.conn, err = connOf(f.reg.Update(ctx, alice, f.conn.ID, in)); err != nil {
		t.Fatal(err)
	}
}

// CheckClient asks the token endpoint about a code nobody was given: the
// vendor answers invalid_client for a client id and secret that do not
// match, and invalid_grant (the code) for ones that do. Anything else, or
// no token endpoint known yet, cannot tell.
func TestCheckClientTellsAWrongSecretFromARightOne(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	f.withStaticEndpoints(t)
	if got := f.svc.CheckClient(ctx, f.conn, connectorstest.ClientSecret); got != connectors.ClientVerified {
		t.Errorf("the right secret = %q, want %q", got, connectors.ClientVerified)
	}
	if got := f.svc.CheckClient(ctx, f.conn, "secret-wrong"); got != connectors.ClientRejected {
		t.Errorf("a wrong secret = %q, want %q", got, connectors.ClientRejected)
	}
	other := f.conn
	other.OAuth.ClientID = "client-unknown"
	if got := f.svc.CheckClient(ctx, other, connectorstest.ClientSecret); got != connectors.ClientRejected {
		t.Errorf("an unknown client = %q, want %q", got, connectors.ClientRejected)
	}
	if f.as.Exchanges() != 1 {
		// The two refused before reading the grant are not counted.
		t.Errorf("exchanges = %d, want 1 (the right secret's, refused for its code)", f.as.Exchanges())
	}
	gone := f.conn
	gone.OAuth.TokenURL = "http://127.0.0.1:1/token"
	if got := f.svc.CheckClient(ctx, gone, connectorstest.ClientSecret); got != connectors.ClientUnverified {
		t.Errorf("an unreachable token endpoint = %q, want %q", got, connectors.ClientUnverified)
	}
}

// Before the first sign-in a discovered connector's token endpoint is not
// known: the check cannot be done.
func TestCheckClientWithoutAKnownTokenEndpointCannotTell(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	if got := f.svc.CheckClient(ctx, f.conn, connectorstest.ClientSecret); got != connectors.ClientUnverified {
		t.Fatalf("CheckClient = %q, want %q", got, connectors.ClientUnverified)
	}
	if f.as.Exchanges() != 0 {
		t.Fatalf("exchanges = %d, want none", f.as.Exchanges())
	}
}

// A sign-in the vendor refuses with invalid_client marks the connector's
// client rejected, so admins see it, and logs the connector and the code,
// never the secret or the code the person brought back.
func TestASignInWithARejectedClientIsRecordedAndLogged(t *testing.T) {
	var buf strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	f := setup(t, connectorstest.AuthServerOptions{}, func(in *registry.Input) { in.ClientSecret = "secret-wrong" })
	_, back := f.signIn(t, "alice")
	var oe *connectors.OAuthError
	if _, err := f.complete("alice", completionOf(back)); !errors.As(err, &oe) || oe.Code != "invalid_client" {
		t.Fatalf("Complete = %v, want invalid_client", err)
	}
	if got := f.get(t).OAuth.ClientStatus; got != connectors.ClientRejected {
		t.Fatalf("client status = %q, want %q", got, connectors.ClientRejected)
	}
	log := buf.String()
	for _, want := range []string{"connector=" + f.conn.ID, "code=invalid_client"} {
		if !strings.Contains(log, want) {
			t.Errorf("log %q lacks %q", log, want)
		}
	}
	for _, never := range []string{"secret-wrong", back.Get("code")} {
		if strings.Contains(log, never) {
			t.Errorf("log %q holds %q", log, never)
		}
	}
}

// Another refusal (a bad code) says nothing about the client.
func TestASignInRefusedForItsCodeLeavesTheClientAlone(t *testing.T) {
	t.Parallel()
	f := setup(t, connectorstest.AuthServerOptions{}, nil)
	_, back := f.signIn(t, "alice")
	c := completionOf(back)
	c.code = "code-wrong"
	if _, err := f.complete("alice", c); err == nil {
		t.Fatal("Complete with a bad code succeeded")
	}
	if got := f.get(t).OAuth.ClientStatus; got == connectors.ClientRejected {
		t.Fatalf("client status = %q after a bad code", got)
	}
}

// connOf is the connector a save returned, for tests that do not look at
// whether it checked the client.
func connOf(s registry.Saved, err error) (connectors.Connector, error) { return s.Connector, err }
