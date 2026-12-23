//go:build e2e

package e2e

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpClientID and mcpRedirect are the dev realm's MCP client
// (deploy/dev/keycloak/realm-javo.json): public, PKCE S256, consent asked.
const (
	mcpClientID = "tapas-mcp"
	mcpRedirect = "http://127.0.0.1/callback"
)

// TestMCPOAuthSignIn is what an MCP client such as Claude does, step by
// step against the dev install (JAVO_KEYCLOAK=1 make up, which turns
// mcp.oauth on): the 401 names the protected resource metadata, that names
// the authorization server, whose metadata is found as the MCP
// authorization spec (2025-11-25) says; then the authorization code flow
// with PKCE S256 and the resource parameter, the consent, the token, and an
// MCP initialize and tools/list with the access token. A token the same
// issuer signed for another client is refused.
func TestMCPOAuthSignIn(t *testing.T) {
	requireKeycloak(t)
	c := newClient(t)
	mcpURL := uiBase() + "/mcp"

	// 1. Discovery from the 401.
	resp, err := c.Post(mcpURL, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	challenge := resp.Header.Get("WWW-Authenticate")
	m := regexp.MustCompile(`resource_metadata="([^"]+)"`).FindStringSubmatch(challenge)
	if resp.StatusCode != http.StatusUnauthorized || m == nil {
		t.Fatalf("POST /mcp without a token: %d %q", resp.StatusCode, challenge)
	}
	t.Logf("1. 401, WWW-Authenticate: %s", challenge)
	var prm struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
		ScopesSupported      []string `json:"scopes_supported"`
	}
	getJSON(t, c, m[1], &prm)
	if prm.Resource != mcpURL || len(prm.AuthorizationServers) == 0 {
		t.Fatalf("protected resource metadata: %+v (want resource %s and an authorization server; is mcp.oauth on?)", prm, mcpURL)
	}
	issuer := prm.AuthorizationServers[0]
	t.Logf("2. resource metadata: resource %s, authorization server %s, scopes %v", prm.Resource, issuer, prm.ScopesSupported)

	as, found := authServerMetadata(t, c, issuer)
	t.Logf("3. authorization server metadata at %s", found)
	if as.Issuer != issuer || !slices.Contains(as.CodeChallengeMethods, "S256") {
		t.Fatalf("authorization server metadata: issuer %q, PKCE methods %v", as.Issuer, as.CodeChallengeMethods)
	}

	// 2. Authorization code with PKCE and the resource, as alice.
	verifier := rand.Text() + rand.Text()
	sum := sha256.Sum256([]byte(verifier))
	state := rand.Text()
	q := url.Values{
		"response_type": {"code"}, "client_id": {mcpClientID}, "redirect_uri": {mcpRedirect},
		"scope": {"workloads:read workloads:write"}, "state": {state}, "resource": {mcpURL},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}
	t.Logf("4. client %s (registered in the realm), PKCE S256, resource %s", mcpClientID, mcpURL)
	code := authorize(t, c, as.AuthorizationEndpoint+"?"+q.Encode(), state)

	// 3. The token, with the verifier and the resource.
	tok := tokenRequest(t, c, as.TokenEndpoint, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {mcpRedirect},
		"client_id": {mcpClientID}, "code_verifier": {verifier}, "resource": {mcpURL},
	})
	t.Logf("5. token: type %s, scope %q, refresh token %v", tok.TokenType, tok.Scope, tok.RefreshToken != "")

	// 4. MCP with the access token: initialize and tools/list.
	cs := mcpSession(t, mcpURL, tok.AccessToken)
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil || len(list.Tools) == 0 {
		t.Fatalf("tools/list with the access token: %v", err)
	}
	t.Logf("6. initialize and tools/list as alice: %d tools", len(list.Tools))
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "me"})
	if err != nil || res.IsError {
		t.Fatalf("me: %v %+v", err, res)
	}
	var who me
	if err := json.Unmarshal([]byte(res.Content[0].(*sdk.TextContent).Text), &who); err != nil || who.Username != "alice" || !slices.Contains(who.Groups, dsGroup) {
		t.Fatalf("me with the access token: %+v %v", who, err)
	}
	t.Logf("7. me: %s, groups %v", who.Username, who.Groups)

	// 5. A token the same issuer signed for another client, with no MCP
	// audience, is refused.
	other := tokenRequest(t, c, as.TokenEndpoint, url.Values{
		"grant_type": {"password"}, "client_id": {"admin-cli"},
		"username": {"alice"}, "password": {readSecret(t, devFile(t, "alice.keycloak.password"))},
	})
	if status := initializeStatus(t, mcpURL, other.AccessToken); status != http.StatusUnauthorized {
		t.Fatalf("a token for another client: %d, want 401", status)
	}
	t.Logf("8. a token the issuer signed for admin-cli (no MCP audience): 401")
}

type asMetadata struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint"`
	CodeChallengeMethods  []string `json:"code_challenge_methods_supported"`
}

// authServerMetadata finds issuer's metadata in the order the MCP
// authorization spec (2025-11-25) has a client try, and says where.
func authServerMetadata(t *testing.T, c *http.Client, issuer string) (asMetadata, string) {
	t.Helper()
	u := mustURL(t, issuer)
	origin, p := u.Scheme+"://"+u.Host, strings.TrimRight(u.Path, "/")
	for _, try := range []string{
		origin + "/.well-known/oauth-authorization-server" + p,
		origin + "/.well-known/openid-configuration" + p,
		origin + p + "/.well-known/openid-configuration",
	} {
		resp, err := c.Get(try)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Logf("   %s: %d", try, resp.StatusCode)
			continue
		}
		var m asMetadata
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("%s: %v", try, err)
		}
		return m, try
	}
	t.Fatalf("no authorization server metadata for %s", issuer)
	return asMetadata{}, ""
}

// authorize follows the authorization request through Keycloak's login
// form (alice) and consent page, and returns the code the redirect to
// mcpRedirect carries, checking its state. The redirect itself is not
// followed: nothing listens there.
func authorize(t *testing.T, c *http.Client, start, state string) string {
	t.Helper()
	nc := *c
	nc.CheckRedirect = func(r *http.Request, _ []*http.Request) error {
		if strings.HasPrefix(r.URL.String(), mcpRedirect) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	resp, err := nc.Get(start)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authorization request: %d %.300s", resp.StatusCode, page)
	}
	action, err := resp.Request.URL.Parse(formAction(t, page, "kc-form-login"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err = nc.PostForm(action.String(), url.Values{
		"username": {"alice"}, "password": {readSecret(t, devFile(t, "alice.keycloak.password"))}, "credentialId": {""},
	})
	if err != nil {
		t.Fatal(err)
	}
	page, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		// The consent page: grant what the client asked for.
		form, err := consentForm(page)
		if err != nil {
			t.Fatalf("after the login form: %v: %.500s", err, page)
		}
		action, _ := resp.Request.URL.Parse(form.action)
		form.values.Set("accept", "Yes")
		t.Logf("   consent page shown; accepted")
		if resp, err = nc.PostForm(action.String(), form.values); err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("no redirect to the client: %d", resp.StatusCode)
	}
	loc := mustURL(t, resp.Header.Get("Location"))
	if !strings.HasPrefix(loc.String(), mcpRedirect) || loc.Query().Get("state") != state || loc.Query().Get("code") == "" {
		t.Fatalf("redirect %s: error %q", loc.Redacted(), loc.Query().Get("error"))
	}
	return loc.Query().Get("code")
}

type form struct {
	action string
	values url.Values
}

// consentForm is the consent page's form and its hidden fields.
func consentForm(page []byte) (form, error) {
	doc, err := html.Parse(strings.NewReader(string(page)))
	if err != nil {
		return form{}, err
	}
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || n.Data != "form" {
			continue
		}
		f := form{values: url.Values{}}
		for _, a := range n.Attr {
			if a.Key == "action" {
				f.action = a.Val
			}
		}
		for in := range n.Descendants() {
			if in.Type != html.ElementNode || in.Data != "input" {
				continue
			}
			var typ, name, val string
			for _, a := range in.Attr {
				switch a.Key {
				case "type":
					typ = a.Val
				case "name":
					name = a.Val
				case "value":
					val = a.Val
				}
			}
			if typ == "hidden" && name != "" {
				f.values.Set(name, val)
			}
		}
		if strings.Contains(f.action, "consent") {
			return f, nil
		}
	}
	return form{}, errors.New("no consent form")
}

type tokenAnswer struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	Scope        string `json:"scope"`
	RefreshToken string `json:"refresh_token"`
}

// tokenRequest posts form to the token endpoint and returns the answer;
// neither the form's secrets nor the tokens are logged.
func tokenRequest(t *testing.T, c *http.Client, endpoint string, form url.Values) tokenAnswer {
	t.Helper()
	resp, err := c.PostForm(endpoint, form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out tokenAnswer
	var oauthErr struct {
		Error string `json:"error"`
	}
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		_ = json.Unmarshal(body, &oauthErr)
		t.Fatalf("token request (%s): %d %s", form.Get("grant_type"), resp.StatusCode, oauthErr.Error)
	}
	if err := json.Unmarshal(body, &out); err != nil || out.AccessToken == "" {
		t.Fatalf("token answer unreadable: %v", err)
	}
	return out
}

func getJSON(t *testing.T, c *http.Client, u string, out any) {
	t.Helper()
	resp, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d", u, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
}

type bearerRoundTripper struct {
	token string
	base  http.RoundTripper
}

func (b bearerRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}

// mcpSession is an MCP session (initialize done) at u with the bearer tok.
func mcpSession(t *testing.T, u, tok string) *sdk.ClientSession {
	t.Helper()
	hc := newClient(t)
	hc.Transport = bearerRoundTripper{tok, hc.Transport}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "e2e-oauth", Version: "1"}, nil).Connect(context.Background(),
		&sdk.StreamableClientTransport{Endpoint: u, HTTPClient: hc, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatalf("initialize with the access token: %v", err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// initializeStatus is the status of an MCP initialize at u with tok.
func initializeStatus(t *testing.T, u, tok string) int {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"1"}}}`
	r, _ := http.NewRequest(http.MethodPost, u, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := newClient(t).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}
