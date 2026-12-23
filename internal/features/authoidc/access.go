package authoidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"

	"github.com/nebari-dev/javo/internal/ext/authprovider"
)

// accessSkew is how far this server's clock may differ from the issuer's
// for exp and nbf.
const accessSkew = time.Minute

// accessAlgs are the signatures an access token may carry: asymmetric only,
// so no key in the set can be used as a shared secret.
var accessAlgs = []jose.SignatureAlgorithm{
	jose.RS256, jose.RS384, jose.RS512, jose.PS256, jose.PS384, jose.PS512,
	jose.ES256, jose.ES384, jose.ES512, jose.EdDSA,
}

// VerifyAccessToken checks raw, an access token a client sends a resource
// whose identifier is audience: signed by a key of the configured issuer's
// JWKS (the jwks_uri of its discovery document; nothing in the token picks
// where keys come from), iss the issuer, aud including audience, exp
// present and nbf, if any, within accessSkew of now, and typ, if present,
// Bearer (Keycloak marks ID and refresh tokens with their own typ). A
// refusal wraps authprovider.ErrAccessTokenInvalid; its text never holds the token.
func (p *Provider) VerifyAccessToken(ctx context.Context, raw, audience string) (authprovider.AccessToken, error) {
	d := p.discovery()
	if d == nil {
		code, _ := p.Problem()
		return authprovider.AccessToken{}, fmt.Errorf("authoidc: the identity provider is not reachable yet (%s)", code)
	}
	if audience == "" {
		return authprovider.AccessToken{}, errors.New("authoidc: no audience to check access tokens against")
	}
	// The signature is checked first on its own, so keys that cannot be
	// read are told apart from a bad token (go-oidc flattens the error).
	if _, err := d.keys.VerifySignature(ctx, raw); err != nil {
		var unavailable *keysUnavailable
		if errors.As(err, &unavailable) {
			return authprovider.AccessToken{}, unavailable
		}
		return authprovider.AccessToken{}, fmt.Errorf("%w: %v", authprovider.ErrAccessTokenInvalid, err)
	}
	v := oidc.NewVerifier(p.cfg.Issuer, d.keys, &oidc.Config{
		ClientID: audience, SkipExpiryCheck: true, SupportedSigningAlgs: algNames(),
	})
	tok, err := v.Verify(ctx, raw)
	if err != nil {
		return authprovider.AccessToken{}, fmt.Errorf("%w: %v", authprovider.ErrAccessTokenInvalid, err)
	}
	var claims map[string]any
	if err := tok.Claims(&claims); err != nil {
		return authprovider.AccessToken{}, fmt.Errorf("%w: claims unreadable", authprovider.ErrAccessTokenInvalid)
	}
	now := p.now()
	if tok.Expiry.IsZero() || tok.Expiry.Add(accessSkew).Before(now) {
		return authprovider.AccessToken{}, fmt.Errorf("%w: expired or no exp", authprovider.ErrAccessTokenInvalid)
	}
	if nbf, ok := claims["nbf"].(float64); ok && time.Unix(int64(nbf), 0).After(now.Add(accessSkew)) {
		return authprovider.AccessToken{}, fmt.Errorf("%w: not valid yet", authprovider.ErrAccessTokenInvalid)
	}
	if typ, ok := claims["typ"].(string); ok && !strings.EqualFold(typ, "Bearer") {
		return authprovider.AccessToken{}, fmt.Errorf("%w: typ %q is not an access token", authprovider.ErrAccessTokenInvalid, typ)
	}
	client, _ := claims["azp"].(string)
	if client == "" {
		client, _ = claims["client_id"].(string)
	}
	if client == "" {
		return authprovider.AccessToken{}, fmt.Errorf("%w: no azp or client_id", authprovider.ErrAccessTokenInvalid)
	}
	c, err := Extract(claims, p.cfg.UsernameClaim, p.cfg.GroupsClaim, p.cfg.RolesClaim)
	if err != nil {
		return authprovider.AccessToken{}, fmt.Errorf("%w: %v", authprovider.ErrAccessTokenInvalid, err)
	}
	c.Issuer = p.cfg.Issuer
	scope, _ := claims["scope"].(string)
	return authprovider.AccessToken{
		Claims: c, Groups: lookup(claims, p.cfg.GroupsClaim) != nil, Client: client,
		Scopes: strings.Fields(scope), Expiry: tok.Expiry,
	}, nil
}

func algNames() []string {
	out := make([]string, len(accessAlgs))
	for i, a := range accessAlgs {
		out[i] = string(a)
	}
	return out
}

// keysMinRefresh is the shortest time between two fetches of the JWKS: a
// token under a key id the set does not have fetches it again only when
// the last fetch is older, so forged tokens cannot make every request a
// call to the issuer.
const keysMinRefresh = time.Minute

// maxJWKS is the most bytes of a JWKS answer read.
const maxJWKS = 1 << 20

// keySet is the issuer's signing keys, fetched from its jwks_uri when
// first needed and again for a key id it does not have, at most once per
// keysMinRefresh. It implements oidc.KeySet.
type keySet struct {
	url    string
	client *http.Client
	now    func() time.Time

	fetchMu sync.Mutex // one fetch at a time
	mu      sync.RWMutex
	keys    []jose.JSONWebKey
	fetched time.Time // zero: never fetched
	failed  error     // the last fetch's error; nil when it worked
}

// keysFetchTimeout bounds one JWKS fetch. It runs apart from the request
// that needed it, so a caller that hangs up cannot cut it short.
const keysFetchTimeout = 10 * time.Second

// keysUnavailable is a JWKS that could not be read: the token was not
// checked, so it is not called invalid.
type keysUnavailable struct{ err error }

func (e *keysUnavailable) Error() string {
	return "authoidc: the issuer's signing keys could not be read: " + e.err.Error()
}
func (e *keysUnavailable) Unwrap() error { return e.err }

func (k *keySet) VerifySignature(ctx context.Context, raw string) ([]byte, error) {
	jws, err := jose.ParseSignedCompact(raw, accessAlgs)
	if err != nil {
		return nil, errors.New("not a compact JWS with an allowed algorithm")
	}
	if len(jws.Signatures) != 1 {
		return nil, errors.New("not exactly one signature")
	}
	h := jws.Signatures[0].Header
	key, ok := k.find(h.KeyID)
	if !ok {
		if err := k.refresh(ctx); err != nil {
			return nil, err
		}
		if key, ok = k.find(h.KeyID); !ok {
			return nil, errors.New("no key with the token's key id")
		}
	}
	// A key that names its algorithm verifies that one only (RFC 8725 3.1).
	if key.Algorithm != "" && key.Algorithm != h.Algorithm {
		return nil, errors.New("the key is not for the token's algorithm")
	}
	payload, err := jws.Verify(key)
	if err != nil {
		return nil, errors.New("signature does not verify")
	}
	return payload, nil
}

// find is the signing key with id kid; with no kid, the set's only key.
func (k *keySet) find(kid string) (*jose.JSONWebKey, bool) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	var found *jose.JSONWebKey
	n := 0
	for i := range k.keys {
		key := &k.keys[i]
		if key.Use != "" && key.Use != "sig" {
			continue
		}
		if kid == "" || key.KeyID == kid {
			found = key
			n++
		}
	}
	return found, n == 1
}

// refresh fetches the keys unless they were fetched within keysMinRefresh.
// A fetch that fails keeps the keys it had and counts as a fetch, so a
// down issuer is not asked on every request either; until the next one,
// refresh answers its error (keysUnavailable), so a token is not called
// invalid for the outage. The fetch runs without ctx's cancellation, under
// keysFetchTimeout.
func (k *keySet) refresh(ctx context.Context) error {
	k.fetchMu.Lock()
	defer k.fetchMu.Unlock()
	k.mu.RLock()
	last, failed := k.fetched, k.failed
	k.mu.RUnlock()
	if !last.IsZero() && k.now().Sub(last) < keysMinRefresh {
		if failed != nil {
			return &keysUnavailable{failed}
		}
		return nil
	}
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keysFetchTimeout)
	defer cancel()
	keys, err := k.fetch(fctx)
	k.mu.Lock()
	defer k.mu.Unlock()
	k.fetched, k.failed = k.now(), err
	if err != nil {
		return &keysUnavailable{err}
	}
	k.keys = keys
	return nil
}

func (k *keySet) fetch(ctx context.Context) ([]jose.JSONWebKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := k.client.Do(req)
	if err != nil {
		return nil, errors.New(errText(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks answered %d", resp.StatusCode)
	}
	var set jose.JSONWebKeySet
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJWKS)).Decode(&set); err != nil {
		return nil, fmt.Errorf("jwks unreadable: %w", err)
	}
	var out []jose.JSONWebKey
	for _, key := range set.Keys {
		// Public keys only: a symmetric key in the set is never a signing key here.
		if key.IsPublic() && key.Valid() {
			out = append(out, key)
		}
	}
	return out, nil
}

// noRedirects is c that does not follow a redirect: the keys come from the
// address the issuer's discovery document names, and nowhere else.
func noRedirects(c *http.Client) *http.Client {
	cp := *c
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cp
}
