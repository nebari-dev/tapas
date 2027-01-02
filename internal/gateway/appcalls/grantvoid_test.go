package appcalls_test

import (
	"context"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/gateway/appcalls"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

var ctx = context.Background()

// grantedApp is alice's app board with a grant listing github__search_issues
// at read, over a fresh store with alice (alice@example.com) and the github
// connector.
type grantedApp struct {
	db   *store.Store
	conn store.Connector
	app  model.App
}

func newGrantedApp(t *testing.T) grantedApp {
	t.Helper()
	db := storetest.New(t)
	alice, err := db.People(store.IDRange{First: 100000, Last: 199999}).Ensure(ctx, store.Claims{Issuer: "https://idp.example", Subject: "alice", Username: "alice", Email: "alice@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Connectors().Create(ctx, model.Actor{Person: "admin"}, store.Connector{
		Slug: "github", Name: "GitHub", URL: "https://mcp.example/github", Enabled: true,
		OAuthRegistration: "static", OAuthClientID: "client-1",
		ToolModes: map[string]string{"search_issues": "read"},
	}, func(string) ([]byte, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	app, err := db.Apps().Create(ctx, model.Actor{Person: alice.Name}, &model.App{
		Namespace: "javo-apps", Name: "board", Owner: alice.Name, Template: "web", DisplayName: "Board", Size: "small", Command: "python app.py",
	})
	if err != nil {
		t.Fatal(err)
	}
	app, err = db.Apps().GrantConnectors(ctx, model.Actor{Person: alice.Name}, app.ID, app.Version, model.AppConnectors{
		Calls: []model.JobConnectorCall{{Tool: "github__search_issues", ConnectorID: conn.ID, ConnectorURL: conn.URL, Mode: "read"}},
		Plan:  "plan-1", ApprovedBy: alice.Name, ApprovedAt: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), OwnerEmail: "alice@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	return grantedApp{db: db, conn: conn, app: app}
}

func (g *grantedApp) void(t *testing.T, now time.Time) string {
	t.Helper()
	app, err := g.db.Apps().Get(ctx, g.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	why, err := appcalls.GrantVoid(ctx, g.db, &app, now)
	if err != nil {
		t.Fatal(err)
	}
	return why
}

func (g *grantedApp) update(t *testing.T, fn func(*model.App)) {
	t.Helper()
	app, err := g.db.Apps().Get(ctx, g.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.db.Apps().UpdateSpec(ctx, model.Actor{Person: app.Owner}, app.ID, app.Version, func(a *model.App) error { fn(a); return nil }); err != nil {
		t.Fatal(err)
	}
}

var noon = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func TestAppGrantHoldsUntilSomethingChanges(t *testing.T) {
	g := newGrantedApp(t)
	if why := g.void(t, noon); why != "" {
		t.Fatalf("a fresh grant is void: %s", why)
	}
	g.update(t, func(a *model.App) { a.DisplayName = "Team board"; a.Sharing.Access = model.AccessSignedIn })
	if why := g.void(t, noon); why != "" {
		t.Fatalf("a new name and sharing void the grant: %s", why)
	}
}

func TestAppGrantVoid(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(t *testing.T, g *grantedApp)
		want string
	}{
		"the command changes": {func(t *testing.T, g *grantedApp) { g.update(t, func(a *model.App) { a.Command = "python other.py" }) }, connectors.VoidAppChanged},
		"its code becomes kept for editors": {func(t *testing.T, g *grantedApp) {
			g.update(t, func(a *model.App) { a.Source = &model.Source{Managed: true}; a.Editors = []string{"bob-bbbbbbbb"} })
		}, connectors.VoidOthersCode},
		"the tool is turned off": {func(t *testing.T, g *grantedApp) {
			c := g.conn
			c.ToolModes = map[string]string{"search_issues": "off"}
			if _, err := g.db.Connectors().Update(ctx, model.Actor{Person: "admin"}, c, nil); err != nil {
				t.Fatal(err)
			}
		}, connectors.VoidToolMode},
		"the connector moves": {func(t *testing.T, g *grantedApp) {
			c := g.conn
			c.URL = "https://elsewhere.example/github"
			if _, err := g.db.Connectors().Update(ctx, model.Actor{Person: "admin"}, c, nil); err != nil {
				t.Fatal(err)
			}
		}, connectors.VoidToolMode},
		"the owner's email changes": {func(t *testing.T, g *grantedApp) {
			if _, err := g.db.People(store.IDRange{First: 100000, Last: 199999}).Ensure(ctx, store.Claims{Issuer: "https://idp.example", Subject: "alice", Username: "alice", Email: "alice@other.example"}); err != nil {
				t.Fatal(err)
			}
		}, connectors.VoidOwnerEmail},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGrantedApp(t)
			tc.edit(t, &g)
			if why := g.void(t, noon); why != tc.want {
				t.Fatalf("void = %q, want %q", why, tc.want)
			}
		})
	}
}

func TestAppGrantEnds(t *testing.T) {
	g := newGrantedApp(t)
	end := noon.Add(time.Hour)
	app, _ := g.db.Apps().Get(ctx, g.app.ID)
	grant := *app.Connectors
	grant.Until = &end
	if _, err := g.db.Apps().GrantConnectors(ctx, model.Actor{Person: app.Owner}, app.ID, app.Version, grant); err != nil {
		t.Fatal(err)
	}
	if why := g.void(t, noon); why != "" {
		t.Fatalf("before its end: %q", why)
	}
	if why := g.void(t, end); why != connectors.VoidEnded {
		t.Fatalf("at its end: %q, want %q", why, connectors.VoidEnded)
	}
}

func TestAppGrantVoidWithANewOwner(t *testing.T) {
	g := newGrantedApp(t)
	app, _ := g.db.Apps().Get(ctx, g.app.ID)
	app.Owner = "bob-bbbbbbbb"
	why, err := appcalls.GrantVoid(ctx, g.db, &app, noon)
	if err != nil || why != connectors.VoidOwnerChanged {
		t.Fatalf("void = %q, %v, want %q", why, err, connectors.VoidOwnerChanged)
	}
}
