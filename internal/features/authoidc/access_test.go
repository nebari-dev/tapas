package authoidc_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/nebari-dev/javo/internal/ext/authprovider"
)

const mcpAudience = "https://javo.test/mcp"

// accessClaims are the claims of an access token Keycloak issues to the
// MCP client for the MCP endpoint.
func accessClaims() map[string]any {
	now := time.Now()
	return map[string]any{
		"iss": opIssuer, "aud": []string{mcpAudience, "account"}, "sub": "u-alice", "azp": "tapas-mcp",
		"typ": "Bearer", "scope": "openid workloads:read workloads:write",
		"preferred_username": "alice", "email": "alice@example.com", "email_verified": true,
		"groups": []string{"/org/data-science"},
		"iat":    now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}
}

// signWith makes a JWT of claims with key under kid and alg.
func signWith(t *testing.T, claims map[string]any, key any, kid string, alg jose.SignatureAlgorithm) string {
	t.Helper()
	sig, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: jose.JSONWebKey{Key: key, KeyID: kid}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jwt.Signed(sig).Claims(claims).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func readyFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, nil)
	f.waitReady()
	return f
}

// A token the issuer signed for the MCP endpoint gives the person as a
// sign-in would (subject, username, verified email, groups), the client it
// was issued to and its scopes.
func TestAccessTokenForTheAudienceGivesThePersonAndScopes(t *testing.T) {
	f := readyFixture(t)
	got, err := f.p.VerifyAccessToken(context.Background(), f.op.idToken(accessClaims()), mcpAudience)
	if err != nil {
		t.Fatal(err)
	}
	c := got.Claims
	if c.Issuer != opIssuer || c.Subject != "u-alice" || c.Username != "alice" || c.Email != "alice@example.com" {
		t.Errorf("claims = %+v", c)
	}
	if !got.Groups || !slices.Equal(c.Groups, []string{"/org/data-science"}) {
		t.Errorf("groups = %v (present %v)", c.Groups, got.Groups)
	}
	if got.Client != "tapas-mcp" || !slices.Equal(got.Scopes, []string{"openid", "workloads:read", "workloads:write"}) {
		t.Errorf("client %q scopes %v", got.Client, got.Scopes)
	}
	if got.Expiry.IsZero() {
		t.Error("no expiry")
	}
}

// A token without the groups claim says so, so the caller does not read it
// as "in no group".
func TestAccessTokenWithoutGroupsSaysSo(t *testing.T) {
	f := readyFixture(t)
	c := accessClaims()
	delete(c, "groups")
	got, err := f.p.VerifyAccessToken(context.Background(), f.op.idToken(c), mcpAudience)
	if err != nil || got.Groups {
		t.Fatalf("groups present %v, err %v", got.Groups, err)
	}
}

// Every token that is not one the issuer signed, for this audience, that
// is current and an access token is refused as not valid.
func TestAccessTokensThatAreNotForTheEndpointAreRefused(t *testing.T) {
	f := readyFixture(t)
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	cases := []struct {
		name string
		raw  func() string
	}{
		{"another audience", func() string { c := accessClaims(); c["aud"] = "javo"; return f.op.idToken(c) }},
		{"no audience", func() string { c := accessClaims(); delete(c, "aud"); return f.op.idToken(c) }},
		{"an audience that only starts with the endpoint's", func() string {
			c := accessClaims()
			c["aud"] = mcpAudience + ".evil.example"
			return f.op.idToken(c)
		}},
		{"another issuer", func() string {
			c := accessClaims()
			c["iss"] = "http://evil.example/auth/realms/javo"
			return f.op.idToken(c)
		}},
		{"another key under the provider's key id", func() string { return signWith(t, accessClaims(), other, "k1", jose.RS256) }},
		{"a key the provider does not have", func() string { return signWith(t, accessClaims(), other, "k9", jose.RS256) }},
		{"a shared-secret signature", func() string {
			return signWith(t, accessClaims(), []byte("0123456789abcdef0123456789abcdef"), "k1", jose.HS256)
		}},
		{"expired past the skew", func() string {
			c := accessClaims()
			c["exp"] = now.Add(-2 * time.Minute).Unix()
			return f.op.idToken(c)
		}},
		{"no expiry", func() string { c := accessClaims(); delete(c, "exp"); return f.op.idToken(c) }},
		{"not valid yet past the skew", func() string {
			c := accessClaims()
			c["nbf"] = now.Add(2 * time.Minute).Unix()
			return f.op.idToken(c)
		}},
		{"an ID token", func() string { c := accessClaims(); c["typ"] = "ID"; return f.op.idToken(c) }},
		{"a refresh token", func() string { c := accessClaims(); c["typ"] = "Refresh"; return f.op.idToken(c) }},
		{"no client", func() string { c := accessClaims(); delete(c, "azp"); return f.op.idToken(c) }},
		{"no subject", func() string { c := accessClaims(); delete(c, "sub"); return f.op.idToken(c) }},
		{"not a JWT", func() string { return "javo_abc_def" }},
	}
	for _, tc := range cases {
		_, err := f.p.VerifyAccessToken(context.Background(), tc.raw(), mcpAudience)
		if !errors.Is(err, authprovider.ErrAccessTokenInvalid) {
			t.Errorf("%s: err = %v, want ErrAccessTokenInvalid", tc.name, err)
		}
	}
}

// A clock a little behind or ahead of the issuer's (under a minute) does
// not refuse a token.
func TestAccessTokenClocksMayDifferALittle(t *testing.T) {
	f := readyFixture(t)
	now := time.Now()
	c := accessClaims()
	c["exp"] = now.Add(-30 * time.Second).Unix()
	if _, err := f.p.VerifyAccessToken(context.Background(), f.op.idToken(c), mcpAudience); err != nil {
		t.Errorf("expired 30 s ago: %v", err)
	}
	c = accessClaims()
	c["nbf"] = now.Add(30 * time.Second).Unix()
	if _, err := f.p.VerifyAccessToken(context.Background(), f.op.idToken(c), mcpAudience); err != nil {
		t.Errorf("valid in 30 s: %v", err)
	}
}

// The signing keys are fetched once and kept. A token under a key id the
// set does not have fetches them again (the issuer rotated its key), at
// most once a minute however many such tokens arrive, so forged tokens
// cannot make the gateway hammer the issuer.
func TestAccessTokenKeysAreKeptAndRotationIsFollowedAtMostOnceAMinute(t *testing.T) {
	f := newFixture(t, nil)
	var offset atomic.Int64
	f.host.clock = func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }
	f.waitReady()
	served := func() int { var n int; f.op.set(func() { n = f.op.certsServed }); return n }
	ctx := context.Background()
	for range 3 {
		if _, err := f.p.VerifyAccessToken(ctx, f.op.idToken(accessClaims()), mcpAudience); err != nil {
			t.Fatal(err)
		}
	}
	if n := served(); n != 1 {
		t.Fatalf("JWKS fetched %d times for three tokens, want 1", n)
	}
	k2, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rotated := signWith(t, accessClaims(), k2, "k2", jose.RS256)
	forged := signWith(t, accessClaims(), k2, "k3", jose.RS256)
	for range 5 {
		if _, err := f.p.VerifyAccessToken(ctx, forged, mcpAudience); err == nil {
			t.Fatal("a token under an unknown key was accepted")
		}
	}
	if n := served(); n > 2 {
		t.Fatalf("JWKS fetched %d times, want at most one more within the minute", n)
	}
	f.op.set(func() {
		f.op.moreKeys = []jose.JSONWebKey{{Key: &k2.PublicKey, KeyID: "k2", Algorithm: "RS256", Use: "sig"}}
	})
	offset.Store(int64(61 * time.Second))
	// The token's exp is relative to the real clock; the provider's clock is
	// a minute ahead, within the token's five minutes.
	if _, err := f.p.VerifyAccessToken(ctx, rotated, mcpAudience); err != nil {
		t.Fatalf("a token under the rotated-in key, a minute later: %v", err)
	}
}

// Before discovery has succeeded nothing can be checked: the answer is an
// error that is not ErrAccessTokenInvalid, so the client is not told its
// token is bad.
func TestAccessTokenBeforeDiscoveryIsUnavailableNotInvalid(t *testing.T) {
	o := newOP(t)
	o.set(func() { o.down = true })
	f := newFixtureFor(t, o, oidcConfig(o), &http.Client{Timeout: 2 * time.Second})
	_, err := f.p.VerifyAccessToken(context.Background(), f.op.idToken(accessClaims()), mcpAudience)
	if err == nil || errors.Is(err, authprovider.ErrAccessTokenInvalid) {
		t.Fatalf("err = %v, want unavailable", err)
	}
}

// A caller that hangs up while the keys are fetched does not leave the set
// empty for the next minute: the fetch finishes on its own, and the next
// valid token verifies.
func TestAccessTokenKeyFetchOutlivesACancelledRequest(t *testing.T) {
	f := readyFixture(t)
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = f.p.VerifyAccessToken(ctx, signWith(t, accessClaims(), other, "k9", jose.RS256), mcpAudience)
	if _, err := f.p.VerifyAccessToken(context.Background(), f.op.idToken(accessClaims()), mcpAudience); err != nil {
		t.Fatalf("a valid token after a cancelled fetch: %v", err)
	}
}

// While the last fetch failed, a token whose key is not known is answered
// as not checked, not as invalid, for the whole minute before the next try,
// so the client is not sent to sign in again for the issuer's outage.
func TestAccessTokenKeysThatFailedToLoadAreUnavailableNotInvalid(t *testing.T) {
	f := readyFixture(t)
	f.op.set(func() { f.op.down = true })
	for i := range 2 {
		_, err := f.p.VerifyAccessToken(context.Background(), f.op.idToken(accessClaims()), mcpAudience)
		if err == nil || errors.Is(err, authprovider.ErrAccessTokenInvalid) {
			t.Fatalf("try %d with the JWKS down: %v, want not checked", i, err)
		}
	}
}

// Only the compact form is a token, and a key that names its algorithm
// verifies only that algorithm.
func TestAccessTokenFormAndKeyAlgorithmAreChecked(t *testing.T) {
	f := readyFixture(t)
	sig, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: signingKey(t), KeyID: "k1"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(accessClaims())
	obj, err := sig.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.p.VerifyAccessToken(context.Background(), obj.FullSerialize(), mcpAudience); !errors.Is(err, authprovider.ErrAccessTokenInvalid) {
		t.Errorf("JSON serialization: %v, want invalid", err)
	}
	// k1 is served with alg RS256; the same key under PS256 is refused.
	if _, err := f.p.VerifyAccessToken(context.Background(), signWith(t, accessClaims(), signingKey(t), "k1", jose.PS256), mcpAudience); !errors.Is(err, authprovider.ErrAccessTokenInvalid) {
		t.Errorf("PS256 with an RS256 key: %v, want invalid", err)
	}
}
