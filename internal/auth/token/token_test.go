package token_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

var ctx = context.Background()

// env is a token store over a fresh database with two people signed in.
type env struct {
	st         *token.DBStore
	db         *store.Store
	now        *time.Time
	alice, bob string // the people's names
}

func newEnv(t *testing.T, now time.Time) *env {
	t.Helper()
	e := &env{db: storetest.New(t), now: &now}
	e.st = &token.DBStore{Tokens: e.db.Tokens(), Now: func() time.Time { return *e.now }}
	people := e.db.People(store.IDRange{First: 100000, Last: 199999})
	signIn := func(username string) string {
		p, err := people.Ensure(ctx, store.Claims{Issuer: "https://idp.example.com", Subject: username, Username: username})
		if err != nil {
			t.Fatal(err)
		}
		return p.Name
	}
	e.alice, e.bob = signIn("alice"), signIn("bob")
	return e
}

func (e *env) actor() model.Actor { return model.Actor{Person: e.alice} }

func (e *env) create(t *testing.T, tok token.Token) (string, token.Token) {
	t.Helper()
	text, created, err := e.st.Create(ctx, e.actor(), tok)
	if err != nil {
		t.Fatal(err)
	}
	return text, created
}

// Pattern finds a token in the text around it, so a scanner can hide it.
func TestPatternFindsATokenInText(t *testing.T) {
	e := newEnv(t, time.Unix(1_800_000_000, 0))
	for range 20 {
		text, _ := e.create(t, token.Token{Name: "laptop", Owner: e.alice, Scope: token.ScopeRead})
		if got := token.Pattern.FindString("export JAVO=" + text + ", done"); got != text {
			t.Fatalf("found %q in a line with %q", got, text)
		}
	}
}

func TestCreateShowsTheSecretOnceAndStoresOnlyItsHash(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	e := newEnv(t, now)
	text, created := e.create(t, token.Token{Name: "laptop", Owner: e.alice, Scope: token.ScopeRead})
	if !strings.HasPrefix(text, token.Prefix) {
		t.Fatalf("token %q lacks the prefix %q", text, token.Prefix)
	}
	if created.ID == "" || !strings.HasPrefix(text, created.Prefix()) || created.Prefix() == text {
		t.Fatalf("prefix %q of %q", created.Prefix(), text)
	}
	if !created.CreatedAt.Equal(now) {
		t.Fatalf("createdAt %v", created.CreatedAt)
	}
	row, err := e.db.Tokens().Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	secret := text[len(created.Prefix()):]
	for _, stored := range []string{row.ID, row.Name, row.Hash, row.Prefix} {
		if strings.Contains(stored, secret) {
			t.Fatalf("stored value %q holds the secret part of the token", stored)
		}
	}
	listed, err := e.st.List(ctx, e.alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != created.ID || listed[0].Name != "laptop" || listed[0].Scope != token.ScopeRead {
		t.Fatalf("listed %+v", listed)
	}
}

func TestCreateForAnUnknownPersonFails(t *testing.T) {
	e := newEnv(t, time.Now())
	if _, _, err := e.st.Create(ctx, e.actor(), token.Token{Name: "x", Owner: "nobody", Scope: token.ScopeRead}); err == nil {
		t.Fatal("a token for nobody was created")
	}
}

func TestTwoTokensDiffer(t *testing.T) {
	e := newEnv(t, time.Now())
	a, _ := e.create(t, token.Token{Name: "a", Owner: e.alice, Scope: token.ScopeRead})
	b, _ := e.create(t, token.Token{Name: "b", Owner: e.alice, Scope: token.ScopeRead})
	if a == b {
		t.Fatal("two tokens are equal")
	}
}

func TestAuthenticate(t *testing.T) {
	e := newEnv(t, time.Unix(1_800_000_000, 0))
	text, created := e.create(t, token.Token{Name: "ci", Owner: e.alice, Scope: token.ScopeReadWrite})
	got, err := e.st.Authenticate(ctx, text)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != created.ID || got.Owner != e.alice || got.Scope != token.ScopeReadWrite {
		t.Fatalf("got %+v", got)
	}
	// Same id, wrong secret: the stored hash decides.
	forged := created.Prefix() + strings.Repeat("A", len(text)-len(created.Prefix()))
	for _, bad := range []string{"", "javo_", "Bearer " + text, text + "x", forged, strings.ToUpper(text), "javo_../../x_y"} {
		if _, err := e.st.Authenticate(ctx, bad); !errors.Is(err, token.ErrInvalid) {
			t.Errorf("%q: err %v, want ErrInvalid", bad, err)
		}
	}
}

func TestExpiredTokenIsInvalid(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	e := newEnv(t, now)
	exp := now.Add(time.Hour)
	text, _ := e.create(t, token.Token{Name: "short", Owner: e.alice, Scope: token.ScopeRead, ExpiresAt: &exp})
	if _, err := e.st.Authenticate(ctx, text); err != nil {
		t.Fatal(err)
	}
	*e.now = exp
	if _, err := e.st.Authenticate(ctx, text); !errors.Is(err, token.ErrInvalid) {
		t.Fatalf("at expiry: %v", err)
	}
}

func TestRevokeOnlyTheOwnersToken(t *testing.T) {
	e := newEnv(t, time.Now())
	text, created := e.create(t, token.Token{Name: "ci", Owner: e.alice, Scope: token.ScopeRead})
	if _, err := e.st.Revoke(ctx, e.actor(), e.bob, created.ID); !errors.Is(err, token.ErrNotFound) {
		t.Fatalf("bob revoking alice's token: %v", err)
	}
	if _, err := e.st.Authenticate(ctx, text); err != nil {
		t.Fatalf("after bob's attempt: %v", err)
	}
	if _, err := e.st.Revoke(ctx, e.actor(), e.alice, created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Authenticate(ctx, text); !errors.Is(err, token.ErrInvalid) {
		t.Fatalf("after revoke: %v", err)
	}
	if _, err := e.st.Revoke(ctx, e.actor(), e.alice, created.ID); !errors.Is(err, token.ErrNotFound) {
		t.Fatalf("second revoke: %v", err)
	}
}

func TestListIsPerOwnerNewestFirst(t *testing.T) {
	e := newEnv(t, time.Unix(1_800_000_000, 0))
	e.create(t, token.Token{Name: "first", Owner: e.alice, Scope: token.ScopeRead})
	*e.now = e.now.Add(time.Minute)
	e.create(t, token.Token{Name: "bobs", Owner: e.bob, Scope: token.ScopeRead})
	e.create(t, token.Token{Name: "second", Owner: e.alice, Scope: token.ScopeRead})
	l, err := e.st.List(ctx, e.alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 || l[0].Name != "second" || l[1].Name != "first" {
		t.Fatalf("list %+v", l)
	}
}

func TestTouchRecordsLastUseAtMostOnceAMinute(t *testing.T) {
	e := newEnv(t, time.Unix(1_800_000_000, 0))
	text, _ := e.create(t, token.Token{Name: "ci", Owner: e.alice, Scope: token.ScopeRead})
	got, _ := e.st.Authenticate(ctx, text)
	if got.LastUsedAt != nil {
		t.Fatalf("new token has last use %v", got.LastUsedAt)
	}
	e.st.Touch(ctx, got)
	first := *e.now
	*e.now = e.now.Add(30 * time.Second)
	got, _ = e.st.Authenticate(ctx, text)
	e.st.Touch(ctx, got)
	got, _ = e.st.Authenticate(ctx, text)
	if got.LastUsedAt == nil || !got.LastUsedAt.Equal(first) {
		t.Fatalf("within a minute: last use %v, want %v", got.LastUsedAt, first)
	}
	*e.now = e.now.Add(time.Minute)
	e.st.Touch(ctx, got)
	got, _ = e.st.Authenticate(ctx, text)
	if got.LastUsedAt == nil || !got.LastUsedAt.Equal(*e.now) {
		t.Fatalf("after a minute: last use %v, want %v", got.LastUsedAt, *e.now)
	}
}

func (e *env) newApp(t *testing.T, name string) model.App {
	t.Helper()
	app, err := e.db.Apps().Create(ctx, e.actor(), &model.App{
		Namespace: "javo-apps", Name: name, Owner: e.alice, Template: "jupyterlab", DisplayName: name, Size: "small",
	})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func TestAppTokensAreRevokedWithTheirApp(t *testing.T) {
	e := newEnv(t, time.Now())
	app := e.newApp(t, "agent")
	want := &token.App{Namespace: app.Namespace, Name: app.ObjectName(), Short: "agent"}
	text, _ := e.create(t, token.Token{Name: "agent", Owner: e.alice, Scope: token.ScopeReadWrite, App: want})
	other, _ := e.create(t, token.Token{Name: "laptop", Owner: e.alice, Scope: token.ScopeRead})
	got, err := e.st.Authenticate(ctx, text)
	if err != nil || got.App == nil || *got.App != *want {
		t.Fatalf("app token %+v, %v", got, err)
	}
	n, err := e.st.RevokeForApp(ctx, e.actor(), app.ID, "")
	if err != nil || n != 1 {
		t.Fatalf("revoked %d, %v", n, err)
	}
	if _, err := e.st.Authenticate(ctx, text); !errors.Is(err, token.ErrInvalid) {
		t.Fatalf("app token after its app: %v", err)
	}
	if _, err := e.st.Authenticate(ctx, other); err != nil {
		t.Fatalf("personal token after the app went: %v", err)
	}
}

// A changed API access keeps the token of the new scope.
func TestRevokeForAppKeepsOneScope(t *testing.T) {
	e := newEnv(t, time.Now())
	app := e.newApp(t, "agent")
	ref := &token.App{Name: app.ObjectName()}
	old, _ := e.create(t, token.Token{Name: "agent", Owner: e.alice, Scope: token.ScopeReadWrite, App: ref})
	fresh, _ := e.create(t, token.Token{Name: "agent", Owner: e.alice, Scope: token.ScopeRead, App: ref})
	if n, err := e.st.RevokeForApp(ctx, e.actor(), app.ID, token.ScopeRead); err != nil || n != 1 {
		t.Fatalf("revoked %d, %v", n, err)
	}
	if _, err := e.st.Authenticate(ctx, old); !errors.Is(err, token.ErrInvalid) {
		t.Fatalf("read-write token: %v", err)
	}
	if _, err := e.st.Authenticate(ctx, fresh); err != nil {
		t.Fatalf("read token: %v", err)
	}
}

func TestSweepRemovesExpiredDeletedAndUnwantedAppTokens(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	e := newEnv(t, now)
	exp := now.Add(time.Hour)
	e.create(t, token.Token{Name: "expiring", Owner: e.alice, Scope: token.ScopeRead, ExpiresAt: &exp})
	keep, _ := e.create(t, token.Token{Name: "forever", Owner: e.alice, Scope: token.ScopeRead})
	live, gone, rescoped := e.newApp(t, "live"), e.newApp(t, "gone"), e.newApp(t, "rescoped")
	appToken := func(app model.App) string {
		text, _ := e.create(t, token.Token{Name: app.Name, Owner: e.alice, Scope: token.ScopeReadWrite,
			App: &token.App{Name: app.ObjectName()}})
		return text
	}
	liveText, goneText, rescopedText := appToken(live), appToken(gone), appToken(rescoped)
	if err := e.db.Apps().MarkDeleted(ctx, e.actor(), gone.ID); err != nil {
		t.Fatal(err)
	}
	*e.now = exp
	// live wants its read-write token; rescoped now has read access.
	wanted := func(_ context.Context, a token.App, s token.Scope) (bool, error) {
		return a.Short == "live" || a.Short == "rescoped" && s == token.ScopeRead, nil
	}
	n, err := e.st.Sweep(ctx, wanted)
	if err != nil || n != 3 {
		t.Fatalf("swept %d, %v", n, err)
	}
	for _, text := range []string{keep, liveText} {
		if _, err := e.st.Authenticate(ctx, text); err != nil {
			t.Fatalf("kept token: %v", err)
		}
	}
	for _, text := range []string{goneText, rescopedText} {
		if _, err := e.st.Authenticate(ctx, text); !errors.Is(err, token.ErrInvalid) {
			t.Fatalf("unwanted app token: %v", err)
		}
	}
}

func TestDeleteForEndsEveryTokenOfOnePerson(t *testing.T) {
	e := newEnv(t, time.Now())
	a, _ := e.create(t, token.Token{Name: "a", Owner: e.alice, Scope: token.ScopeRead})
	b, _ := e.create(t, token.Token{Name: "b", Owner: e.bob, Scope: token.ScopeRead})
	if n, err := e.st.DeleteFor(ctx, e.actor(), e.alice); err != nil || n != 1 {
		t.Fatalf("deleted %d, %v", n, err)
	}
	if _, err := e.st.Authenticate(ctx, a); !errors.Is(err, token.ErrInvalid) {
		t.Fatalf("alice's token: %v", err)
	}
	if _, err := e.st.Authenticate(ctx, b); err != nil {
		t.Fatalf("bob's token: %v", err)
	}
}

func TestScopeAllows(t *testing.T) {
	for _, m := range []string{"GET", "HEAD"} {
		for _, s := range []token.Scope{token.ScopeRead, token.ScopePropose, token.ScopeReadWrite, token.ScopeAdmin} {
			if !s.Allows(m, "/api/workspaces") {
				t.Errorf("%s refuses %s", s, m)
			}
		}
	}
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		if token.ScopeRead.Allows(m, "/api/workspaces") {
			t.Errorf("read allows %s", m)
		}
		if token.ScopePropose.Allows(m, "/api/workspaces") {
			t.Errorf("propose allows %s", m)
		}
		if !token.ScopeReadWrite.Allows(m, "/api/workspaces") || !token.ScopeAdmin.Allows(m, "/api/workspaces") {
			t.Errorf("read-write or admin refuses %s", m)
		}
	}
	// A propose token stores a plan and nothing else.
	if !token.ScopePropose.Allows("POST", "/api/plans") {
		t.Error("propose refuses POST /api/plans")
	}
	for _, p := range []string{"/api/plans/x/approve", "/api/plans/../workspaces", "/api/plansx"} {
		if token.ScopePropose.Allows("POST", p) {
			t.Errorf("propose allows POST %s", p)
		}
	}
	if token.Scope("root").Allows("GET", "/api/me") {
		t.Error("an unknown scope allows GET")
	}
}

func TestScopeAtLeast(t *testing.T) {
	order := []token.Scope{token.ScopeRead, token.ScopePropose, token.ScopeReadWrite, token.ScopeAdmin}
	for i, s := range order {
		for j, min := range order {
			if got, want := s.AtLeast(min), i >= j; got != want {
				t.Errorf("%q.AtLeast(%q) = %v, want %v", s, min, got, want)
			}
		}
	}
	for _, unknown := range []token.Scope{"", "root", "READ"} {
		for _, s := range order {
			if s.AtLeast(unknown) {
				t.Errorf("%q.AtLeast(unknown %q) = true", s, unknown)
			}
			if unknown.AtLeast(s) {
				t.Errorf("unknown %q.AtLeast(%q) = true", unknown, s)
			}
		}
		if unknown.AtLeast(unknown) {
			t.Errorf("unknown %q is at least itself", unknown)
		}
	}
}

// A connectors token, which only the jobs controller mints, is made and read
// back by the real store on every path that loads a token (Q42).
func TestConnectorsScopeIsStoredAndLoaded(t *testing.T) {
	e := newEnv(t, time.Unix(1_800_000_000, 0))
	text, created := e.create(t, token.Token{Name: "job", Owner: e.alice, Scope: token.ScopeConnectors})
	if created.Scope != token.ScopeConnectors {
		t.Fatalf("created %+v", created)
	}
	for _, tc := range []struct {
		name string
		load func() (token.Token, error)
	}{
		{"Authenticate", func() (token.Token, error) { return e.st.Authenticate(ctx, text) }},
		{"Get", func() (token.Token, error) { return e.st.Get(ctx, created.ID) }},
		{"List", func() (token.Token, error) {
			list, err := e.st.List(ctx, e.alice)
			if err != nil || len(list) != 1 {
				return token.Token{}, fmt.Errorf("list %+v: %v", list, err)
			}
			return list[0], nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.load()
			if err != nil {
				t.Fatal(err)
			}
			if got.ID != created.ID || got.Scope != token.ScopeConnectors {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

// A connectors token may use nothing under /api/ but its own run's routes
// (RunRoute), reads included: its first branch in Allows comes before the
// rule that lets any valid scope read (Q42). A path that only looks like a
// run route, or leaves it with a dot-dot segment, is refused.
func TestConnectorsScopeAllowsNothingUnderAPI(t *testing.T) {
	for _, m := range []string{"GET", "HEAD", "POST", "PUT", "DELETE"} {
		for _, p := range []string{"/api/jobs", "/api/apps", "/api/plans", "/api/tokens", "/api/runs", "/api/run-x", "/api/run/" + ".." + "/jobs", "/api/questions", "/api/ai/agent", "/api/ai/openai/v1x"} {
			t.Run(m+" "+p, func(t *testing.T) {
				if token.ScopeConnectors.Allows(m, p) {
					t.Errorf("connectors allows %s %s", m, p)
				}
			})
		}
	}
}

// A connectors token may use its run's own routes, under RunRoute, with
// any method; a person's read or propose token may not write there.
func TestConnectorsScopeAllowsTheRunRoutes(t *testing.T) {
	for _, m := range []string{"GET", "POST", "PUT", "DELETE"} {
		for _, p := range []string{"/api/run", "/api/run/questions", "/api/run/state/talk", "/api/ai/openai/v1/chat/completions"} {
			if !token.ScopeConnectors.Allows(m, p) {
				t.Errorf("connectors refuses %s %s", m, p)
			}
		}
	}
	for _, s := range []token.Scope{token.ScopeRead, token.ScopePropose} {
		if s.Allows("POST", "/api/run/questions") {
			t.Errorf("%s allows POST /api/run/questions", s)
		}
	}
}

// A channel token may use what is named for it (ChannelRoutes) and nothing
// else, reads included: a route added later is refused until it is named.
func TestChannelScopeAllowsOnlyWhatIsNamed(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/api/templates", true},
		{"HEAD", "/api/templates", true},
		{"GET", "/api/sizes", true},
		{"POST", "/api/ai/openai/v1/chat/completions", true},
		{"GET", "/api/ai/openai/v1/models", true},
		{"POST", "/api/templates", false},
		{"GET", "/api/templates/x", false},
		{"GET", "/api/ai/openai/v1/../../../jobs", false},
		{"GET", "/api//templates", false},
		{"GET", "/api/ai/openai/v1x", false},
		{"GET", "/api/me", false},
		{"GET", "/api/jobs", false},
		{"GET", "/api/files", false},
		{"GET", "/api/secret-names", false},
		{"GET", "/api/memories", false},
		{"GET", "/api/chat/conversations", false},
		{"GET", "/api/connectors", false},
		{"POST", "/api/plans", false},
		{"POST", "/mcp", false},
		{"GET", "/code/alice/clock.git/info/refs", false},
		{"GET", "/", false},
		{"GET", "", false},
	} {
		if got := token.ScopeChannel.Allows(tc.method, tc.path); got != tc.want {
			t.Errorf("%s %s: %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
	if !token.ScopeChannel.Valid() || token.ScopeChannel.Personal() || token.ScopeChannel.Elevated() || token.ScopeChannel.AtLeast(token.ScopeRead) {
		t.Error("a channel token is one a person may pick, or ranks with those")
	}
}

// Personal is true for the four scopes a person may pick and false for the
// one only the jobs controller mints.
func TestPersonalScopes(t *testing.T) {
	for _, tc := range []struct {
		scope token.Scope
		want  bool
	}{
		{token.ScopeRead, true},
		{token.ScopePropose, true},
		{token.ScopeReadWrite, true},
		{token.ScopeAdmin, true},
		{token.ScopeConnectors, false},
		{"", false},
		{"root", false},
	} {
		t.Run(string(tc.scope), func(t *testing.T) {
			if got := tc.scope.Personal(); got != tc.want {
				t.Errorf("%q.Personal() = %v, want %v", tc.scope, got, tc.want)
			}
			if !tc.scope.Personal() && tc.scope.Elevated() {
				t.Errorf("%q is elevated", tc.scope)
			}
		})
	}
	if !token.ScopeConnectors.Valid() {
		t.Error("connectors is not valid, so the store cannot make or read it")
	}
}

// A connectors token is not in the order read, propose, read-write, admin:
// it is never at least any scope, and no scope is at least it.
func TestConnectorsScopeIsNeverAtLeast(t *testing.T) {
	for _, s := range []token.Scope{token.ScopeRead, token.ScopePropose, token.ScopeReadWrite, token.ScopeAdmin, token.ScopeConnectors} {
		t.Run(string(s), func(t *testing.T) {
			if token.ScopeConnectors.AtLeast(s) {
				t.Errorf("connectors.AtLeast(%q) = true", s)
			}
			if s.AtLeast(token.ScopeConnectors) {
				t.Errorf("%q.AtLeast(connectors) = true", s)
			}
		})
	}
}

// A model token may call the model endpoint and nothing else, reads
// included.
func TestModelScopeAllowsOnlyTheModelEndpoint(t *testing.T) {
	for _, m := range []string{"GET", "HEAD", "POST", "PUT", "DELETE"} {
		for p, want := range map[string]bool{
			"/api/ai/openai/v1/chat/completions":    true,
			"/api/ai/openai/v1/models":              true,
			"/api/ai/openai/v1x":                    false,
			"/api/ai/openai/v1/../../../workspaces": false,
			"/api/ai/openai/v1//models":             false,
			"/api/workspaces":                       false,
			"/api/me":                               false,
			"/api/run/questions":                    false,
			"/api/plans":                            false,
			"/code/alice/clock.git/info/refs":       false,
			"/mcp":                                  false,
			"/":                                     false,
			"":                                      false,
		} {
			if got := token.ScopeModel.Allows(m, p); got != want {
				t.Errorf("%s %q: %v, want %v", m, p, got, want)
			}
		}
	}
	if !token.ScopeModel.Valid() || token.ScopeModel.Personal() || token.ScopeModel.Elevated() || token.ScopeModel.AtLeast(token.ScopeRead) {
		t.Error("a model token is one a person may pick, or ranks with those")
	}
}

// The token an app holds: its API access, or with none a model token once
// its owner turned model access on. An app that had both keeps the token it
// has, so an upgrade changes nothing for it. An app made in a channel has
// none until its owner turns model access on.
func TestScopeOfAnApp(t *testing.T) {
	tpl := &model.Template{Spec: model.TemplateSpec{ModelAccess: true}}
	channel := &model.Template{Spec: model.TemplateSpec{APIToken: true, Kind: model.KindChannel}}
	for name, tc := range map[string]struct {
		app  model.App
		tpl  *model.Template
		want token.Scope
	}{
		"nothing on":                     {model.App{}, tpl, ""},
		"model access alone":             {model.App{ModelAccess: true}, tpl, token.ScopeModel},
		"read access too":                {model.App{ModelAccess: true, APIAccess: model.APIAccessRead}, tpl, token.ScopeRead},
		"read and write access too":      {model.App{ModelAccess: true, APIAccess: model.APIAccessReadWrite}, tpl, token.ScopeReadWrite},
		"the template does not allow it": {model.App{ModelAccess: true}, &model.Template{}, ""},
		"a preview":                      {model.App{ModelAccess: true, ParentID: "p"}, tpl, ""},
		"code of others":                 {model.App{ModelAccess: true, Editors: []string{"bob"}}, tpl, ""},
		"made in a channel":              {model.App{Channel: "c"}, tpl, ""},
		"made in a channel, turned on":   {model.App{Channel: "c", ModelAccess: true}, tpl, token.ScopeModel},
		"the channel's agent":            {model.App{Channel: "c"}, channel, token.ScopeChannel},
	} {
		if got := token.ScopeOf(&tc.app, tc.tpl); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
