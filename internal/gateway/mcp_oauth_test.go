//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/session"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/identity"
	"github.com/nebari-dev/javo/internal/model"
)

const (
	oauthAudience = "https://tapas.example.com/mcp"
	oauthClient   = "tapas-mcp"
)

// fakeIssuer is auth.oidc's provider as the MCP endpoint sees it: it knows
// a few access tokens by their text and records the audience each check
// asked for.
type fakeIssuer struct {
	mu        sync.Mutex
	tokens    map[string]authprovider.AccessToken
	audiences []string
	down      bool
}

func (f *fakeIssuer) ID() string                       { return "oidc" }
func (f *fakeIssuer) Option() authprovider.LoginOption { return authprovider.LoginOption{ID: "oidc"} }
func (f *fakeIssuer) Mount(authprovider.Mounter)       {}
func (f *fakeIssuer) Revalidate(_ context.Context, s session.Session) (identity.Claims, session.Session, error) {
	return identity.Claims{}, s, nil
}

func (f *fakeIssuer) VerifyAccessToken(_ context.Context, raw, audience string) (authprovider.AccessToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.audiences = append(f.audiences, audience)
	if f.down {
		return authprovider.AccessToken{}, errors.New("the identity provider is not reachable")
	}
	t, ok := f.tokens[raw]
	if !ok || audience != oauthAudience {
		return authprovider.AccessToken{}, authprovider.ErrAccessTokenInvalid
	}
	return t, nil
}

// oauthToken is bob's access token with scopes, his groups in it unless
// noGroups.
func oauthToken(scopes []string, groups []string) authprovider.AccessToken {
	return authprovider.AccessToken{
		Claims: identity.Claims{Issuer: apitest.TestIssuer, Subject: "sub-bob", Username: "bob", Email: "bob@example.com", Groups: groups},
		Groups: groups != nil, Client: oauthClient, Scopes: scopes, Expiry: time.Now().Add(5 * time.Minute),
	}
}

type oauthFixture struct {
	*mcpFixture
	issuer *fakeIssuer
}

// newOAuthFixture is newMCPFixture with mcp.oauth on, auth.oidc's issuer
// the fake, bob's app "notes" running, and bob signed in at lastLogin;
// more, when set, adjusts the options.
func newOAuthFixture(t *testing.T, on bool, lastLogin time.Time, more ...func(*apitest.Options)) *oauthFixture {
	t.Helper()
	iss := &fakeIssuer{tokens: map[string]authprovider.AccessToken{
		"at-write":    oauthToken([]string{"openid", "workloads:read", "workloads:write"}, []string{"/org/data-science"}),
		"at-read":     oauthToken([]string{"workloads:read"}, []string{"/org/data-science"}),
		"at-none":     oauthToken([]string{"openid"}, []string{"/org/data-science"}),
		"at-nogroups": oauthToken([]string{"workloads:read"}, nil),
	}}
	bob := apitest.PersonID("bob")
	notes := gatewaytest.Workspace("notes", bob, "Notes")
	notes.Status.Phase = "Running"
	o := apitest.Options{
		Mcp: true, PublicURL: "https://tapas.example.com", OIDCIssuer: apitest.TestIssuer,
		MCPOAuth: config.MCPOAuthCfg{Enabled: on, Audience: oauthAudience},
		Extra:    []authprovider.Provider{iss},
		People:   []apitest.TestPerson{apitest.SignedIn("bob", lastLogin)},
	}
	for _, m := range more {
		m(&o)
	}
	f := apitest.New(t, o, gatewaytest.Template("streamlit", "streamlit"), apitest.RunningSalesOf(apitest.LocalAlice()), notes)
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	return &oauthFixture{mcpFixture: &mcpFixture{Fixture: f, url: s.URL, alice: f.LoginAlice()}, issuer: iss}
}

func readMetadata(t *testing.T, url string) map[string]any {
	t.Helper()
	resp, err := http.Get(url + "/.well-known/oauth-protected-resource")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

// With mcp.oauth on, the metadata a 401 points at names auth.oidc's issuer
// as where to sign in; off, it names none.
func TestOAuthMetadataNamesTheIssuerOnlyWhenOn(t *testing.T) {
	t.Parallel()
	on := readMetadata(t, newOAuthFixture(t, true, time.Time{}).url)
	if s, _ := on["authorization_servers"].([]any); len(s) != 1 || s[0] != apitest.TestIssuer || on["resource"] != oauthAudience {
		t.Fatalf("on: %v", on)
	}
	off := readMetadata(t, newOAuthFixture(t, false, time.Time{}).url)
	if _, ok := off["authorization_servers"]; ok {
		t.Fatalf("off: %v", off)
	}
}

// An MCP client signed in with OAuth works as the person: initialize, the
// tool list, and a read that is the person's own, checked against the
// endpoint's audience.
func TestOAuthTokenWorksOnMCPAsThePerson(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, true, time.Time{})
	cs := f.connect(t, "at-write")
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil || len(list.Tools) == 0 {
		t.Fatalf("tools/list: %v", err)
	}
	res, text := callTool(t, cs, "list_workspaces", nil)
	if res.IsError || !strings.Contains(text, `"notes"`) || strings.Contains(text, `"sales"`) {
		t.Fatalf("list_workspaces as bob: %s", text)
	}
	f.issuer.mu.Lock()
	defer f.issuer.mu.Unlock()
	if len(f.issuer.audiences) == 0 || slices.ContainsFunc(f.issuer.audiences, func(a string) bool { return a != oauthAudience }) {
		t.Fatalf("audiences asked: %v", f.issuer.audiences)
	}
}

// The groups the token carries are the person's on this request, as a
// fresh sign-in's would be.
func TestOAuthTokenGroupsAreThePersons(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, true, time.Time{})
	cs := f.connect(t, "at-read")
	res, text := callTool(t, cs, "me", nil)
	if res.IsError || !strings.Contains(text, `"/org/data-science"`) {
		t.Fatalf("me: %s", text)
	}
}

// workloads:write lets the client propose changes, which wait for the
// person in the browser like a personal token's. workloads:read alone
// reads only, and a token with neither scope is refused.
func TestOAuthScopesDecideWhatTheClientMayDo(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, true, time.Time{})
	res, text := callTool(t, f.connect(t, "at-write"), "stop_workspace", map[string]any{"name": "notes"})
	var plan struct{ PlanID, State string }
	if err := json.Unmarshal([]byte(text), &plan); err != nil || res.IsError || plan.State != "awaiting_approval" {
		t.Fatalf("stop_workspace with workloads:write: %s", text)
	}
	// The person approving sees the plan came through the OAuth client.
	bob := f.Session(apitest.PersonID("bob"))
	got := apitest.Decode[struct {
		RequestedBy struct{ Token string } `json:"requestedBy"`
	}](t, f.Do("GET", "/api/plans/"+plan.PlanID, "", bob))
	if got.RequestedBy.Token != "OAuth: "+oauthClient {
		t.Fatalf("requestedBy.token = %q, want %q", got.RequestedBy.Token, "OAuth: "+oauthClient)
	}
	if res, text := callTool(t, f.connect(t, "at-read"), "stop_workspace", map[string]any{"name": "notes"}); !res.IsError {
		t.Fatalf("stop_workspace with workloads:read only: %s", text)
	}
	if code := f.initialize(t, "at-none"); code != http.StatusForbidden {
		t.Fatalf("a token with neither scope: %d, want 403", code)
	}
}

// A connector call made with an OAuth token is audited as the person, with
// a via that says OAuth and names the client: token:oauth:<client>.
func TestOAuthConnectorCallsAreAuditedAsOAuth(t *testing.T) {
	t.Parallel()
	fake := connectorstest.NewConnector(t, "tok-fake")
	f := newOAuthFixture(t, true, time.Time{}, func(o *apitest.Options) {
		o.Connectors, o.ConnectorInternalHosts = true, []string{"127.0.0.1"}
		o.ConnectorTokens, o.ConnectorHTTP = connectorstest.StaticToken("tok-fake"), &http.Client{}
	})
	if _, err := f.Connectors.Create(context.Background(), model.Actor{Person: "alice"}, registry.Input{
		Slug: "fake", Name: "Fake", URL: fake.URL, Enabled: true, AllowedGroups: []string{"*"},
		ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolRead},
	}); err != nil {
		t.Fatal(err)
	}
	res, text := callTool(t, f.connect(t, "at-read"), "fake__echo", map[string]any{"text": "hi"})
	if res.IsError {
		t.Fatalf("echo: %s", text)
	}
	evs, _ := f.Db.Audit().List(context.Background(), 50)
	for _, e := range evs {
		if e.Action == "connector.call" {
			if e.Actor != apitest.PersonID("bob") || e.Via != "token:oauth:"+oauthClient {
				t.Fatalf("connector.call by %q via %q, want bob via token:oauth:%s", e.Actor, e.Via, oauthClient)
			}
			return
		}
	}
	t.Fatalf("no connector.call row in %+v", evs)
}

// A token the issuer does not vouch for, for this audience, is a 401 that
// points at the metadata, so the client signs in again.
func TestOAuthTokenTheIssuerRefusesIs401(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, true, time.Time{})
	r, _ := http.NewRequest("POST", f.url+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	r.Header.Set("Authorization", "Bearer forged")
	r.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(resp.Header.Get("WWW-Authenticate"), "resource_metadata=") {
		t.Fatalf("forged: %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
	if strings.Contains(string(body), "forged") {
		t.Fatalf("the answer repeats the token: %s", body)
	}
}

// An issuer that cannot be reached is not a bad token: the client is not
// sent to sign in again.
func TestOAuthIssuerDownIsNot401(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, true, time.Time{})
	f.issuer.mu.Lock()
	f.issuer.down = true
	f.issuer.mu.Unlock()
	if code := f.initialize(t, "at-read"); code == http.StatusUnauthorized || code < 500 {
		t.Fatalf("issuer down: %d, want a 5xx", code)
	}
}

// The token is for the MCP endpoint (its audience), so the API refuses it
// when it is sent there directly.
func TestOAuthTokenDoesNotOpenTheAPI(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, true, time.Time{})
	r := httptest.NewRequest("GET", "/api/workspaces", nil)
	r.Header.Set("Authorization", "Bearer at-write")
	w := httptest.NewRecorder()
	f.Srv.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("/api with the OAuth token: %d %s", w.Code, w.Body)
	}
}

// Off, the endpoint takes personal tokens only, and never asks the issuer.
func TestOAuthOffRefusesAccessTokens(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, false, time.Time{})
	if code := f.initialize(t, "at-write"); code != http.StatusUnauthorized {
		t.Fatalf("OAuth off: %d, want 401", code)
	}
	f.issuer.mu.Lock()
	defer f.issuer.mu.Unlock()
	if len(f.issuer.audiences) != 0 {
		t.Fatalf("the issuer was asked while off: %v", f.issuer.audiences)
	}
}

// Personal tokens work as before with OAuth on.
func TestOAuthOnKeepsPersonalTokens(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, true, time.Time{})
	tok := f.NewToken(f.alice, `{"name":"agent","scope":"read"}`).Token
	res, text := callTool(t, f.connect(t, tok), "list_workspaces", nil)
	if res.IsError || !strings.Contains(text, `"sales"`) {
		t.Fatalf("personal token: %s", text)
	}
}

// A token without the groups claim stands on the groups of the person's
// last sign-in, and only while those are recent enough, as a personal
// token does; past that it is refused until they sign in again.
func TestOAuthTokenWithoutGroupsNeedsARecentSignIn(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, true, time.Now().Add(-90*24*time.Hour))
	if code := f.initialize(t, "at-nogroups"); code != http.StatusUnauthorized {
		t.Fatalf("no groups, stale sign-in: %d, want 401", code)
	}
	if code := f.initialize(t, "at-read"); code != http.StatusOK {
		t.Fatalf("groups in the token, stale sign-in: %d, want 200", code)
	}
}

// An OAuth token's caller is refused where any personal token is: the
// routes only a person in the browser may use (approving a plan, managing
// tokens).
func TestOAuthCallerIsRefusedOnSessionOnlyRoutes(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, true, time.Time{})
	bob := apitest.PersonID("bob")
	ctx := authn.WithOAuthCaller(context.Background(), authz.Principal{ID: bob, MemberOnly: true}, authn.OAuthToken(bob, oauthClient, true))
	for _, tc := range []struct{ method, path string }{
		{"POST", "/api/plans/p-1/approve"},
		{"GET", "/api/tokens"},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer at-write")
		w := httptest.NewRecorder()
		f.Srv.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
}
