package registry_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

var (
	ctx   = context.Background()
	alice = model.Actor{Person: "alice"}
)

const secret = "client-secret-sentinel-7f3a"

func newRegistry(t *testing.T) (*registry.Registry, *store.Store) {
	t.Helper()
	db := storetest.New(t)
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return registry.New(registry.Config{DB: db, Seal: key, InternalHosts: []string{"mcp.tapas.svc"}}), db
}

func fakeInput() registry.Input {
	return registry.Input{
		Slug: "fake", Name: "Fake", URL: "https://mcp.example.org/mcp", Enabled: true,
		ClientID: "client-1", ClientSecret: secret, Scopes: []string{"read"}, AllowedGroups: []string{"sales"},
		ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolRead},
	}
}

func fieldOf(t *testing.T, err error) *connectors.FieldError {
	t.Helper()
	var fe *connectors.FieldError
	if !errors.As(err, &fe) {
		t.Fatalf("error %v is not a field error", err)
	}
	return fe
}

// The client secret is stored sealed, opens again for the connector it was
// saved for, and is in no view the registry returns.
func TestClientSecretRoundTripsSealedAndIsNeverInAView(t *testing.T) {
	t.Parallel()
	r, db := newRegistry(t)
	c, err := connOf(r.Create(ctx, alice, fakeInput()))
	if err != nil {
		t.Fatal(err)
	}
	if !c.OAuth.SecretStored || c.OAuth.Registration != connectors.RegistrationStatic || c.OAuth.ClientID != "client-1" {
		t.Fatalf("Create = %+v", c)
	}
	views := []connectors.Connector{c}
	got, err := r.Get(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := r.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	views = append(append(views, got), listed...)
	for _, v := range views {
		if s := fmt.Sprintf("%+v %#v", v, v); strings.Contains(s, secret) {
			t.Fatalf("a view holds the secret: %s", s)
		}
	}
	row, err := db.Connectors().Get(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(row.OAuthClientSecretSealed) == 0 || bytes.Contains(row.OAuthClientSecretSealed, []byte(secret)) {
		t.Fatalf("stored secret %q is not sealed", row.OAuthClientSecretSealed)
	}
	if s, err := r.ClientSecret(ctx, c.ID); err != nil || s != secret {
		t.Fatalf("ClientSecret = %q, %v", s, err)
	}

	// A ciphertext copied onto another connector's row does not open there.
	other := fakeInput()
	other.Slug, other.ClientSecret = "other", "another-secret"
	o, err := r.Create(ctx, alice, other)
	if err != nil {
		t.Fatal(err)
	}
	orow, err := db.Connectors().Get(ctx, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	orow.OAuthClientSecretSealed = row.OAuthClientSecretSealed
	if _, err := db.Connectors().Update(ctx, alice, orow, nil); err != nil {
		t.Fatal(err)
	}
	if s, err := r.ClientSecret(ctx, o.ID); err == nil || s != "" {
		t.Fatalf("a secret moved to another row opened: %q, %v", s, err)
	}
}

// Changing where the connector is, its OAuth endpoints or its client needs
// the secret again: a stored secret is only sent where it was saved for.
func TestChangingTheAddressOrClientNeedsTheSecretAgain(t *testing.T) {
	t.Parallel()
	r, _ := newRegistry(t)
	c, err := connOf(r.Create(ctx, alice, fakeInput()))
	if err != nil {
		t.Fatal(err)
	}
	update := func(change func(*registry.Input)) (connectors.Connector, error) {
		in := fakeInput()
		in.ClientSecret, in.Rev = "", c.Rev
		change(&in)
		return connOf(r.Update(ctx, alice, c.ID, in))
	}
	for name, change := range map[string]func(*registry.Input){
		"another host": func(in *registry.Input) { in.URL = "https://mcp.example.com/mcp" },
		"another port": func(in *registry.Input) { in.URL = "https://mcp.example.org:8443/mcp" },
		// Another path may name another authorization server in its
		// metadata, so it is a new address too.
		"another path": func(in *registry.Input) { in.URL = "https://mcp.example.org/v2/mcp" },
		"static token endpoint": func(in *registry.Input) {
			in.AuthorizeURL, in.TokenURL = "https://idp.example.org/a", "https://idp.example.org/t"
		},
		"another client":          func(in *registry.Input) { in.ClientID = "client-2" },
		"secret without a client": func(in *registry.Input) { in.ClientID, in.ClientSecret = "", "x" },
	} {
		_, err := update(change)
		fe := fieldOf(t, err)
		if name == "secret without a client" {
			if fe.Field != "oauth.clientId" || fe.Code != reasons.MsgConnectorNeedsOAuthClient {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if fe.Field != "oauth.clientSecret" || fe.Code != reasons.MsgConnectorSecretForNewAddress {
			t.Errorf("%s: %v", name, err)
		}
	}
	if s, err := r.ClientSecret(ctx, c.ID); err != nil || s != secret {
		t.Fatalf("a refused change touched the secret: %q, %v", s, err)
	}

	// A new address with the secret pasted again is saved.
	c, err = update(func(in *registry.Input) { in.URL, in.ClientSecret = "https://mcp.example.com/mcp", "new-secret" })
	if err != nil || c.URL != "https://mcp.example.com/mcp" {
		t.Fatalf("new address with a secret: %+v, %v", c, err)
	}
	if s, _ := r.ClientSecret(ctx, c.ID); s != "new-secret" {
		t.Fatalf("ClientSecret = %q", s)
	}
	// Removing the client removes the secret.
	c, err = update(func(in *registry.Input) { in.URL, in.ClientID = "https://mcp.example.com/mcp", "" })
	if err != nil || c.OAuth.SecretStored || c.OAuth.ClientID != "" || c.OAuth.Registration != "" {
		t.Fatalf("no client: %+v, %v", c, err)
	}
}

func TestUpdateRecordsTheChangedFieldsAndRefusesAStaleRev(t *testing.T) {
	t.Parallel()
	r, db := newRegistry(t)
	c, err := r.Create(ctx, alice, fakeInput())
	if err != nil {
		t.Fatal(err)
	}
	in := fakeInput()
	in.ClientSecret, in.Rev, in.Name, in.Enabled = "", c.Rev, "Renamed", false
	in.ToolModes = map[string]connectors.ToolMode{"echo": connectors.ToolOff}
	if _, err := r.Update(ctx, alice, c.ID, in); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Update(ctx, alice, c.ID, in); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("Update with a stale rev = %v, want ErrConflict", err)
	}
	if _, err := r.Update(ctx, alice, "c-missing", in); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Update of a missing connector = %v, want ErrNotFound", err)
	}
	events, err := db.Audit().List(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(events[0].Detail); got != `{"fields":["name","enabled","toolModes"]}` {
		t.Fatalf("audit detail = %s", got)
	}
}

func TestCreateFromACatalogueEntryFillsWhatIsNotGiven(t *testing.T) {
	t.Parallel()
	r, _ := newRegistry(t)
	c, err := r.Create(ctx, alice, registry.Input{CatalogID: "google-drive", ClientID: "client-1", ClientSecret: secret, AllowedGroups: []string{"*"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.Slug != "gdrive" || c.CatalogID != "google-drive" || !strings.HasPrefix(c.URL, "https://") || c.OAuth.TokenURL == "" ||
		len(c.Scopes) == 0 || len(c.ToolModes) == 0 || c.Enabled {
		t.Fatalf("Create from the catalogue = %+v", c)
	}
	// What the admin gives wins over the entry.
	c, err = r.Create(ctx, alice, registry.Input{CatalogID: "notion", Slug: "notes", Name: "Team notes", Scopes: []string{"read"}})
	if err != nil || c.Slug != "notes" || c.Name != "Team notes" || !slices.Equal(c.Scopes, []string{"read"}) || c.URL == "" {
		t.Fatalf("Create with overrides = %+v, %v", c, err)
	}
	if _, err := r.Create(ctx, alice, registry.Input{CatalogID: "nope"}); fieldOf(t, err).Field != "catalogId" {
		t.Fatalf("unknown entry: %v", err)
	}
}

func TestCreateRefusesABadAddressAndATakenSlug(t *testing.T) {
	t.Parallel()
	r, _ := newRegistry(t)
	in := fakeInput()
	in.URL = "http://mcp.example.org/mcp"
	if fe := fieldOf(t, func() error { _, err := r.Create(ctx, alice, in); return err }()); fe.Field != "url" {
		t.Fatalf("http address: %v", fe)
	}
	// Plain http is fine for a host in connectors.internalHosts.
	in.URL = "http://mcp.tapas.svc:8080/mcp"
	if _, err := r.Create(ctx, alice, in); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Create(ctx, alice, in); !errors.Is(err, store.ErrExists) {
		t.Fatalf("taken slug = %v, want ErrExists", err)
	}
}

func TestDeleteRemovesTheConnector(t *testing.T) {
	t.Parallel()
	r, _ := newRegistry(t)
	c, err := r.Create(ctx, alice, fakeInput())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, alice, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get(ctx, c.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get after Delete = %v", err)
	}
	if err := r.Delete(ctx, alice, c.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second Delete = %v", err)
	}
}

// forgetter records which connectors' connections were revoked, and with
// which address: the one the tokens were issued for. then, when set, runs
// when the connections are read, before the change is saved; revoking,
// when set, runs as they are revoked.
type forgetter struct {
	forgot   []string
	then     func(c connectors.Connector)
	revoking func(c connectors.Connector)
}

func (f *forgetter) Revoker(_ context.Context, c connectors.Connector) (registry.Revoke, error) {
	if f.then != nil {
		f.then(c)
	}
	return func(context.Context, model.Actor) {
		f.forgot = append(f.forgot, c.Slug+"@"+c.URL)
		if f.revoking != nil {
			f.revoking(c)
		}
	}, nil
}

func newRegistryWith(t *testing.T, f *forgetter) *registry.Registry {
	t.Helper()
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return registry.New(registry.Config{DB: storetest.New(t), Seal: key, Connections: f})
}

// A new address or client drops what people connected, for the address
// they connected to; other changes keep it. Deleting drops it too.
func TestAddressChangeAndDeleteForgetConnections(t *testing.T) {
	t.Parallel()
	f := &forgetter{}
	r := newRegistryWith(t, f)
	in := fakeInput()
	c, err := r.Create(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	in.Rev, in.Name = c.Rev, "Renamed"
	if c, err = r.Update(ctx, alice, c.ID, in); err != nil || len(f.forgot) != 0 {
		t.Fatalf("rename: %v, forgot %v", err, f.forgot)
	}
	in.Rev, in.URL = c.Rev, "https://other.example.org/mcp"
	if c, err = r.Update(ctx, alice, c.ID, in); err != nil {
		t.Fatal(err)
	}
	in.Rev, in.URL, in.ClientSecret = c.Rev, "https://other.example.org/v2/mcp", "again"
	if c, err = r.Update(ctx, alice, c.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, alice, c.ID); err != nil {
		t.Fatal(err)
	}
	want := "fake@https://mcp.example.org/mcp fake@https://other.example.org/mcp fake@https://other.example.org/v2/mcp"
	if strings.Join(f.forgot, " ") != want {
		t.Fatalf("forgot %v, want %s", f.forgot, want)
	}
}

// A sign-in that finishes while an admin moves the connector (its tokens
// stored after the old connections were revoked, before the move is
// saved) leaves no connection behind: the move removes it.
func TestAMoveRemovesAConnectionStoredWhileItWasSaved(t *testing.T) {
	t.Parallel()
	db := storetest.New(t)
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	f := &forgetter{}
	r := registry.New(registry.Config{DB: db, Seal: key, Connections: f})
	in := fakeInput()
	c, err := r.Create(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	f.then = func(c connectors.Connector) {
		if _, err := db.ConnectorConnections().Put(ctx, alice, store.ConnectorConnection{
			ConnectorID: c.ID, Subject: "bob", ConnectedBy: "bob", Resource: c.URL,
		}, c.SignInBinding, func(string) ([]byte, []byte, error) { return []byte("sealed"), nil, nil }); err != nil {
			t.Error(err)
		}
	}
	in.Rev, in.URL = c.Rev, "https://other.example.org/mcp"
	if _, err := r.Update(ctx, alice, c.ID, in); err != nil {
		t.Fatal(err)
	}
	if left, err := db.ConnectorConnections().ForConnector(ctx, c.ID); err != nil || len(left) != 0 {
		t.Fatalf("connections after the move: %+v, %v", left, err)
	}
}

// A move that another write beats (its rev no longer the connector's)
// changes nothing and disconnects nobody: tokens are revoked only once the
// change is saved.
func TestAMoveThatConflictsDisconnectsNobody(t *testing.T) {
	t.Parallel()
	db := storetest.New(t)
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	f := &forgetter{}
	r := registry.New(registry.Config{DB: db, Seal: key, Connections: f})
	in := fakeInput()
	c, err := r.Create(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ConnectorConnections().Put(ctx, alice, store.ConnectorConnection{
		ConnectorID: c.ID, Subject: "bob", ConnectedBy: "bob", Resource: c.URL,
	}, c.SignInBinding, func(string) ([]byte, []byte, error) { return []byte("sealed"), nil, nil }); err != nil {
		t.Fatal(err)
	}
	// A tools refresh lands while the move is under way.
	f.then = func(c connectors.Connector) {
		if _, err := r.SetTools(ctx, alice, c.ID, []connectors.Tool{{Name: "echo"}}); err != nil {
			t.Error(err)
		}
	}
	in.Rev, in.URL, in.ClientSecret = c.Rev, "https://other.example.org/mcp", "again"
	if _, err := r.Update(ctx, alice, c.ID, in); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("Update = %v, want ErrConflict", err)
	}
	if len(f.forgot) != 0 {
		t.Fatalf("revoked %v on a save that failed", f.forgot)
	}
	if left, err := db.ConnectorConnections().ForConnector(ctx, c.ID); err != nil || len(left) != 1 {
		t.Fatalf("connections after the failed move: %+v, %v", left, err)
	}
}

// Tokens are revoked after the change is saved: a move once the connector
// is at its new address, a delete once it is gone.
func TestTokensAreRevokedAfterTheChangeIsSaved(t *testing.T) {
	t.Parallel()
	f := &forgetter{}
	r := newRegistryWith(t, f)
	in := fakeInput()
	c, err := r.Create(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	f.revoking = func(old connectors.Connector) {
		now, err := r.Get(ctx, old.ID)
		seen = append(seen, fmt.Sprintf("%s %v", now.URL, err))
	}
	in.Rev, in.URL, in.ClientSecret = c.Rev, "https://other.example.org/mcp", "again"
	if _, err := r.Update(ctx, alice, c.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, alice, c.ID); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("https://other.example.org/mcp <nil>| %v", store.ErrNotFound)
	if got := strings.Join(seen, "|"); got != want {
		t.Fatalf("at revocation the connector was %q, want %q", got, want)
	}
}

// A client Tapas registered itself is stored on the connector, its secret
// sealed, marked dynamic; a stale rev is refused.
func TestRegisteredStoresADynamicClient(t *testing.T) {
	t.Parallel()
	r, _ := newRegistry(t)
	in := fakeInput()
	in.ClientID, in.ClientSecret = "", ""
	c, err := connOf(r.Create(ctx, alice, in))
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.Registered(ctx, alice, c, "dyn-1", secret)
	if err != nil {
		t.Fatal(err)
	}
	if got.OAuth.ClientID != "dyn-1" || got.OAuth.Registration != connectors.RegistrationDynamic || !got.OAuth.SecretStored || got.Rev == c.Rev {
		t.Fatalf("Registered = %+v", got.OAuth)
	}
	if s, err := r.ClientSecret(ctx, c.ID); err != nil || s != secret {
		t.Fatalf("ClientSecret = %q, %v", s, err)
	}
	if _, err := r.Registered(ctx, alice, c, "dyn-2", secret); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("Registered on a stale rev = %v, want ErrConflict", err)
	}
}

// A client Tapas registered itself is never marked rejected: the admin has
// no client id and secret to paste for it.
func TestARegisteredClientIsNotMarkedRejected(t *testing.T) {
	t.Parallel()
	r, _ := newRegistry(t)
	in := fakeInput()
	in.ClientID, in.ClientSecret = "", ""
	c, err := connOf(r.Create(ctx, alice, in))
	if err != nil {
		t.Fatal(err)
	}
	if c, err = r.Registered(ctx, alice, c, "dyn-1", secret); err != nil {
		t.Fatal(err)
	}
	if err := r.ClientRejected(ctx, alice, c); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Get(ctx, c.ID); got.OAuth.ClientStatus != "" || got.Rev != c.Rev {
		t.Fatalf("a registered client was marked: %q", got.OAuth.ClientStatus)
	}
}

// A client Tapas registered belongs to the server it registered at: moving
// the connector drops it (and its secret) instead of asking the admin for
// a secret they never had, so the next sign-in registers a new one.
func TestAMoveDropsARegisteredClient(t *testing.T) {
	t.Parallel()
	r, _ := newRegistry(t)
	in := fakeInput()
	in.ClientID, in.ClientSecret = "", ""
	c, err := connOf(r.Create(ctx, alice, in))
	if err != nil {
		t.Fatal(err)
	}
	if c, err = r.Registered(ctx, alice, c, "dyn-1", secret); err != nil {
		t.Fatal(err)
	}
	in.Rev, in.ClientID, in.URL = c.Rev, "dyn-1", "https://mcp.example.org/v2/mcp"
	c, err = connOf(r.Update(ctx, alice, c.ID, in))
	if err != nil || c.OAuth.ClientID != "" || c.OAuth.SecretStored || c.OAuth.Registration != "" {
		t.Fatalf("moved: %+v, %v", c.OAuth, err)
	}
}

func TestSetToolsReplacesTheSnapshot(t *testing.T) {
	t.Parallel()
	r, _ := newRegistry(t)
	c, err := r.Create(ctx, alice, fakeInput())
	if err != nil {
		t.Fatal(err)
	}
	tools := []connectors.Tool{{Name: "echo", Description: "Echo", ReadOnlyHint: true}, {Name: "post"}}
	got, err := r.SetTools(ctx, alice, c.ID, tools)
	if err != nil || !slices.Equal(got.Tools, tools) || got.Rev == c.Rev {
		t.Fatalf("SetTools = %+v, %v", got, err)
	}
}

// Turning off a connector whose authorization server moved is not a move:
// the mark stays, nobody is disconnected and the stored secret is not asked
// for again. Turning it back on is the move.
func TestTurningOffAMovedConnectorIsNotAMove(t *testing.T) {
	t.Parallel()
	f := &forgetter{}
	r := newRegistryWith(t, f)
	in := fakeInput()
	c, err := connOf(r.Create(ctx, alice, in))
	if err != nil {
		t.Fatal(err)
	}
	if c, err = r.Pin(ctx, alice, c, connectors.AuthServer{Issuer: "https://as.example.org", AuthorizeURL: "https://as.example.org/a", TokenURL: "https://as.example.org/t"}); err != nil {
		t.Fatal(err)
	}
	if err := r.ServerMoved(ctx, alice, c); err != nil {
		t.Fatal(err)
	}
	if c, err = r.Get(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	in.Rev, in.Enabled, in.ClientSecret = c.Rev, false, ""
	off, err := r.Update(ctx, alice, c.ID, in)
	if err != nil {
		t.Fatalf("turn off: %v", err)
	}
	if len(f.forgot) != 0 || off.Enabled || off.OAuth.Server == nil || !off.OAuth.Server.Moved || !off.OAuth.SecretStored {
		t.Fatalf("turned off: forgot %v, %+v", f.forgot, off.OAuth)
	}
	in.Rev, in.Enabled = off.Rev, true
	if _, err := r.Update(ctx, alice, c.ID, in); fieldOf(t, err).Field != "oauth.clientSecret" {
		t.Fatalf("turn on without the secret: %v", err)
	}
	in.ClientSecret = "again"
	on, err := r.Update(ctx, alice, c.ID, in)
	if err != nil || len(f.forgot) != 1 || on.OAuth.Server != nil {
		t.Fatalf("turn on: %v, forgot %v, %+v", err, f.forgot, on.OAuth)
	}
}

// checker answers every client check with status and records what it was
// asked.
type checker struct {
	status string
	asked  []checked
}

type checked struct{ clientID, tokenURL, secret string }

func (c *checker) CheckClient(_ context.Context, conn connectors.Connector, secret string) string {
	c.asked = append(c.asked, checked{conn.OAuth.ClientID, conn.OAuth.TokenURL, secret})
	return c.status
}

func newCheckedRegistry(t *testing.T, ch *checker) *registry.Registry {
	t.Helper()
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return registry.New(registry.Config{DB: storetest.New(t), Seal: key, Check: ch})
}

func staticInput() registry.Input {
	in := fakeInput()
	in.AuthorizeURL, in.TokenURL = "https://idp.example.org/authorize", "https://idp.example.org/token"
	return in
}

// A client id and secret the vendor rejects are not saved, on create and
// on update; the stored ones stay.
func TestAClientTheVendorRejectsIsNotSaved(t *testing.T) {
	t.Parallel()
	ch := &checker{status: connectors.ClientRejected}
	r := newCheckedRegistry(t, ch)
	_, err := r.Create(ctx, alice, staticInput())
	if fe := fieldOf(t, err); fe.Field != "oauth.clientSecret" || fe.Code != reasons.MsgConnectorClientRejected {
		t.Fatalf("create: %v", err)
	}
	if len(ch.asked) != 1 || ch.asked[0] != (checked{"client-1", "https://idp.example.org/token", secret}) {
		t.Fatalf("asked %+v", ch.asked)
	}
	if all, _ := r.List(ctx); len(all) != 0 {
		t.Fatalf("a rejected client was saved: %+v", all)
	}

	ch.status = connectors.ClientVerified
	c, err := r.Create(ctx, alice, staticInput())
	if err != nil {
		t.Fatal(err)
	}
	if c.OAuth.ClientStatus != connectors.ClientVerified {
		t.Fatalf("status = %q", c.OAuth.ClientStatus)
	}
	ch.status = connectors.ClientRejected
	in := staticInput()
	in.ClientID, in.ClientSecret, in.Rev = "client-2", "secret-2", c.Rev
	_, err = r.Update(ctx, alice, c.ID, in)
	if fe := fieldOf(t, err); fe.Field != "oauth.clientSecret" || fe.Code != reasons.MsgConnectorClientRejected {
		t.Fatalf("update: %v", err)
	}
	if now, _ := r.Get(ctx, c.ID); now.OAuth.ClientID != "client-1" || now.Rev != c.Rev {
		t.Fatalf("a refused change was saved: %+v", now.OAuth)
	}
	if s, _ := r.ClientSecret(ctx, c.ID); s != secret {
		t.Fatal("a refused change touched the secret")
	}
}

// A check that cannot tell does not block the save; the connector says the
// client was not verified. A save that changes neither the client nor the
// secret asks nothing and keeps what is known.
func TestAClientThatCannotBeCheckedIsSavedUnverified(t *testing.T) {
	t.Parallel()
	ch := &checker{status: connectors.ClientUnverified}
	r := newCheckedRegistry(t, ch)
	c, err := r.Create(ctx, alice, staticInput())
	if err != nil {
		t.Fatal(err)
	}
	if c.OAuth.ClientStatus != connectors.ClientUnverified {
		t.Fatalf("status = %q", c.OAuth.ClientStatus)
	}
	in := staticInput()
	in.Name, in.ClientSecret, in.Rev = "Renamed", "", c.Rev
	if c, err = r.Update(ctx, alice, c.ID, in); err != nil {
		t.Fatal(err)
	}
	if len(ch.asked) != 1 || c.OAuth.ClientStatus != connectors.ClientUnverified {
		t.Fatalf("a rename asked %d times, status %q", len(ch.asked), c.OAuth.ClientStatus)
	}
	// A client without a secret (a public client) is checked by its id.
	ch.status = connectors.ClientVerified
	if c, err = r.Create(ctx, alice, func() registry.Input { in := staticInput(); in.Slug, in.ClientSecret = "pub", ""; return in }()); err != nil {
		t.Fatal(err)
	}
	if last := ch.asked[len(ch.asked)-1]; last.secret != "" || c.OAuth.ClientStatus != connectors.ClientVerified {
		t.Fatalf("public client: asked %+v, status %q", last, c.OAuth.ClientStatus)
	}
}

// A client a sign-in found rejected stays marked until an admin changes the
// client id or secret; a mark made on an older revision is dropped.
func TestAClientRejectedAtASignInStaysMarkedUntilTheClientChanges(t *testing.T) {
	t.Parallel()
	ch := &checker{status: connectors.ClientUnverified}
	r := newCheckedRegistry(t, ch)
	c, err := connOf(r.Create(ctx, alice, staticInput()))
	if err != nil {
		t.Fatal(err)
	}
	stale := c
	in := staticInput()
	in.Name, in.ClientSecret, in.Rev = "Renamed", "", c.Rev
	if c, err = connOf(r.Update(ctx, alice, c.ID, in)); err != nil {
		t.Fatal(err)
	}
	if err := r.ClientRejected(ctx, alice, stale); err != nil {
		t.Fatal(err)
	}
	if now, _ := r.Get(ctx, c.ID); now.OAuth.ClientStatus == connectors.ClientRejected {
		t.Fatal("a mark on an older revision was kept")
	}
	if err := r.ClientRejected(ctx, alice, c); err != nil {
		t.Fatal(err)
	}
	if c, _ = r.Get(ctx, c.ID); c.OAuth.ClientStatus != connectors.ClientRejected {
		t.Fatalf("status = %q, want rejected", c.OAuth.ClientStatus)
	}
	// Turning it off and on keeps the mark.
	in.Enabled, in.Rev = false, c.Rev
	if c, err = connOf(r.Update(ctx, alice, c.ID, in)); err != nil || c.OAuth.ClientStatus != connectors.ClientRejected {
		t.Fatalf("after turning off: %q, %v", c.OAuth.ClientStatus, err)
	}
	// A new secret is checked again and replaces the mark.
	ch.status = connectors.ClientVerified
	in.ClientSecret, in.Rev = "secret-2", c.Rev
	if c, err = connOf(r.Update(ctx, alice, c.ID, in)); err != nil || c.OAuth.ClientStatus != connectors.ClientVerified {
		t.Fatalf("after a new secret: %q, %v", c.OAuth.ClientStatus, err)
	}
	// No client: nothing to say about one.
	if err := r.ClientRejected(ctx, alice, c); err != nil {
		t.Fatal(err)
	}
	c, _ = r.Get(ctx, c.ID)
	in.ClientID, in.ClientSecret, in.Rev = "", "", c.Rev
	if c, err = connOf(r.Update(ctx, alice, c.ID, in)); err != nil || c.OAuth.ClientStatus != "" {
		t.Fatalf("after removing the client: %q, %v", c.OAuth.ClientStatus, err)
	}
}

// A save says whether it asked the vendor about the client: a client id or
// secret saved now is asked about, a save that leaves them be is not, and
// nothing is asked with no client or no checker.
func TestASaveSaysWhetherItCheckedTheClient(t *testing.T) {
	t.Parallel()
	ch := &checker{status: connectors.ClientUnverified}
	r := newCheckedRegistry(t, ch)
	c, err := r.Create(ctx, alice, staticInput())
	if err != nil || !c.ClientChecked {
		t.Fatalf("create with a client: checked %v, %v", c.ClientChecked, err)
	}
	in := staticInput()
	in.Name, in.ClientSecret, in.Rev = "Renamed", "", c.Rev
	if c, err = r.Update(ctx, alice, c.ID, in); err != nil || c.ClientChecked {
		t.Fatalf("a rename: checked %v, %v", c.ClientChecked, err)
	}
	in.ClientSecret, in.Rev = "secret-2", c.Rev
	if c, err = r.Update(ctx, alice, c.ID, in); err != nil || !c.ClientChecked {
		t.Fatalf("a new secret: checked %v, %v", c.ClientChecked, err)
	}
	none := staticInput()
	none.Slug, none.ClientID, none.ClientSecret = "none", "", ""
	if c, err = r.Create(ctx, alice, none); err != nil || c.ClientChecked {
		t.Fatalf("create without a client: checked %v, %v", c.ClientChecked, err)
	}

	unchecked, _ := newRegistry(t)
	if c, err = unchecked.Create(ctx, alice, staticInput()); err != nil || c.ClientChecked {
		t.Fatalf("no checker: checked %v, %v", c.ClientChecked, err)
	}
}

// connOf is the connector a save returned, for tests that do not look at
// whether it checked the client.
func connOf(s registry.Saved, err error) (connectors.Connector, error) { return s.Connector, err }
