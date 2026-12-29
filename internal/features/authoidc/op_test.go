package authoidc_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

const (
	opHost     = "idp.test:8080" // never resolves: every test reaches it through config.OIDC.Dial
	opPrefix   = "/auth/realms/javo"
	opIssuer   = "http://" + opHost + opPrefix
	opClientID = "javo"
)

var (
	keyOnce sync.Once
	opKey   *rsa.PrivateKey
)

func signingKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	keyOnce.Do(func() {
		var err error
		if opKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			t.Fatal(err)
		}
	})
	return opKey
}

// op is a minimal OpenID provider: discovery, JWKS and a token endpoint that
// enforces PKCE, signs real ID tokens and supports refresh.
type op struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// knobs, set by tests
	down          bool                 // every request answers 503
	noEndSession  bool                 // discovery omits end_session_endpoint
	tokenMod      func(map[string]any) // edits the ID token claims before signing
	tokenScope    string               // the scope the code grant answers; "" leaves it out
	refreshStatus int                  // when set, the refresh grant answers this status
	refreshError  string               // OAuth error code in that answer
	refreshReason string               // the error_description of a refused refresh
	refreshDelay  time.Duration        // the refresh grant stalls this long
	refreshGroups []string             // groups in refreshed ID tokens; nil means no id_token
	refreshRoles  []string             // a "roles" claim in refreshed ID tokens
	refreshSub    string               // the sub of refreshed ID tokens; "" means u-alice
	userinfo      []string             // groups the UserInfo endpoint answers; nil means it has none
	clientSecret  string               // when set, every grant must authenticate with it (basic or form)
	// refreshNoRotate leaves refresh_token out of a refresh answer.
	refreshNoRotate bool
	// refreshAccessOpaque makes a refresh answer an access token that is not a JWT.
	refreshAccessOpaque bool
	exchangeStatus      int                  // when set, the token exchange answers this status
	exchangeError       string               // OAuth error code in that answer
	exchangeDelay       time.Duration        // the token exchange stalls this long
	exchangeAud         any                  // the aud of exchanged tokens; nil means the audience asked for
	exchangeSub         string               // the sub of exchanged tokens; "" means the subject token's
	exchangeMod         func(map[string]any) // edits the exchanged token's claims before signing
	exchangeKey         *rsa.PrivateKey      // signs exchanged tokens; nil means the provider's key
	exchangeOpaque      bool                 // the exchange answers an access token that is not a JWT
	exchangeHangUp      bool                 // the exchange closes the connection without an answer
	exchangeBody        string               // when set, the exchange answers 200 with this body
	noRevocation        bool                 // discovery omits revocation_endpoint
	revokeStatus        int                  // when set, the revocation endpoint answers this status
	revokeDelay         time.Duration        // the revocation endpoint stalls this long
	revokeHangUp        bool                 // the revocation endpoint closes the connection without an answer
	revokeRedirect      int                  // when set, the revocation endpoint redirects to /landing with this status
	exchangeRedirect    int                  // when set, the token exchange redirects to /landing with this status
	refreshRedirect     int                  // when set, the refresh grant redirects to /landing with this status
	tokenScopeJSON      json.RawMessage      // when set, the code grant's scope as raw JSON of any type, in place of tokenScope
	// offlineNoScope leaves offline_access out of the answer to a code whose
	// authorization request asked for it.
	offlineNoScope bool
	// moreKeys are served in the JWKS after k1 (a rotated-in key).
	moreKeys []jose.JSONWebKey
	// state
	// certsServed counts the JWKS requests answered.
	certsServed int
	codes       map[string]grant
	refresh     string
	refreshes   int
	issued      []string // every secret value handed out, to prove none is logged
	// access maps every JWT access token handed out to its subject.
	access    map[string]string
	exchanges []url.Values // the form of every token exchange request
	// refreshAuth is how each refresh request authenticated: its form and
	// its Authorization header.
	refreshAuth []refreshRequest
	revokes     []url.Values // the form of every revocation request that authenticated
	landings    int          // requests /landing received; a client that follows no redirect sends none
	lastAccess  string       // the access token of the latest refresh answer
	pkceSeen    []string
	// authRequests is the query of every authorization request, in order.
	authRequests []url.Values
	// offlineCodes counts the codes redeemed whose authorization request
	// asked for offline_access.
	offlineCodes int
}

type grant struct {
	challenge, nonce string
	// offline is whether the authorization request's scope listed
	// offline_access.
	offline bool
	claims  map[string]any
}

func newOP(t *testing.T) *op {
	t.Helper()
	o := &op{t: t, codes: map[string]grant{}, access: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", o.discovery)
	mux.HandleFunc("GET "+opPrefix+"/certs", o.certs)
	mux.HandleFunc("POST "+opPrefix+"/token", o.token)
	mux.HandleFunc("GET "+opPrefix+"/userinfo", o.userInfo)
	mux.HandleFunc("POST "+opPrefix+"/revoke", o.revoke)
	mux.HandleFunc("GET "+opPrefix+"/landing", o.landing)
	mux.HandleFunc("POST "+opPrefix+"/landing", o.landing)
	o.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		down := o.down
		o.mu.Unlock()
		if down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(o.srv.Close)
	return o
}

// dial maps the unresolvable issuer host to the test server.
func (o *op) dial() map[string]string {
	return map[string]string{opHost: o.srv.Listener.Addr().String()}
}

func (o *op) set(f func()) { o.mu.Lock(); defer o.mu.Unlock(); f() }

// discovery answers at any path that ends in the well-known suffix, always
// with the real issuer, so a wrongly configured issuer still gets a document
// (as Keycloak does) whose issuer differs.
func (o *op) discovery(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/.well-known/openid-configuration") {
		http.NotFound(w, r)
		return
	}
	doc := map[string]any{
		"issuer":                                opIssuer,
		"authorization_endpoint":                opIssuer + "/protocol/openid-connect/auth",
		"token_endpoint":                        opIssuer + "/token",
		"jwks_uri":                              opIssuer + "/certs",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	}
	o.mu.Lock()
	if o.userinfo != nil {
		doc["userinfo_endpoint"] = opIssuer + "/userinfo"
	}
	if !o.noEndSession {
		doc["end_session_endpoint"] = opIssuer + "/protocol/openid-connect/logout"
	}
	if !o.noRevocation {
		doc["revocation_endpoint"] = opIssuer + "/revoke"
	}
	o.mu.Unlock()
	writeJSON(w, http.StatusOK, doc)
}

func (o *op) certs(w http.ResponseWriter, _ *http.Request) {
	o.mu.Lock()
	o.certsServed++
	keys := append([]jose.JSONWebKey{
		{Key: &signingKey(o.t).PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"},
	}, o.moreKeys...)
	o.mu.Unlock()
	writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: keys})
}

// authorize plays the browser's trip to the authorization endpoint: it takes
// the redirect the gateway sent, records what the login asked for and returns
// the code the provider would send back.
func (o *op) authorize(loc string, claims map[string]any) string {
	o.t.Helper()
	u, err := url.Parse(loc)
	if err != nil {
		o.t.Fatal(err)
	}
	q := u.Query()
	o.mu.Lock()
	defer o.mu.Unlock()
	o.pkceSeen = append(o.pkceSeen, q.Get("code_challenge_method"))
	o.authRequests = append(o.authRequests, q)
	code := rand.Text()
	offline := slices.Contains(strings.Fields(q.Get("scope")), "offline_access")
	o.codes[code] = grant{challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), offline: offline, claims: claims}
	o.issued = append(o.issued, code)
	return code
}

func (o *op) idToken(claims map[string]any) string {
	o.t.Helper()
	return o.sign(claims, signingKey(o.t))
}

// sign makes a JWT of claims signed with key under the provider's key id.
func (o *op) sign(claims map[string]any, key *rsa.PrivateKey) string {
	o.t.Helper()
	sig, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		o.t.Fatal(err)
	}
	raw, err := jwt.Signed(sig).Claims(claims).Serialize()
	if err != nil {
		o.t.Fatal(err)
	}
	return raw
}

func baseClaims(sub string) map[string]any {
	now := time.Now()
	return map[string]any{
		"iss": opIssuer, "aud": opClientID, "sub": sub,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}
}

func (o *op) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !o.clientAuthenticated(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		o.mu.Lock()
		g, ok := o.codes[r.PostForm.Get("code")]
		delete(o.codes, r.PostForm.Get("code"))
		o.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		claims := baseClaims("u-alice")
		claims["nonce"] = g.nonce
		for k, v := range g.claims {
			claims[k] = v
		}
		o.mu.Lock()
		if o.tokenMod != nil {
			o.tokenMod(claims)
		}
		o.refresh = rand.Text()
		refresh := o.refresh
		id := o.idToken(claims)
		access := "at-" + rand.Text()
		o.access[access] = claims["sub"].(string)
		o.issued = append(o.issued, id, refresh, access)
		scope, scopeJSON := o.tokenScope, o.tokenScopeJSON
		if g.offline {
			o.offlineCodes++
			// As Keycloak answers it (keycloak-checks C2): the response to a
			// request that asked for offline_access lists it, and the refresh
			// token is the offline token.
			if scope == "" && scopeJSON == nil && !o.offlineNoScope {
				scope = "openid offline_access"
			}
		}
		o.mu.Unlock()
		out := map[string]any{
			"access_token": access, "token_type": "Bearer", "expires_in": 300,
			"refresh_token": refresh, "id_token": id,
		}
		switch {
		case scopeJSON != nil:
			out["scope"] = scopeJSON
		case scope != "":
			out["scope"] = scope
		}
		writeJSON(w, http.StatusOK, out)
	case "refresh_token":
		o.mu.Lock()
		o.refreshes++
		o.refreshAuth = append(o.refreshAuth, refreshRequest{form: cloneForm(r.PostForm), authorization: r.Header.Get("Authorization")})
		status, code, delay, groups, roles := o.refreshStatus, o.refreshError, o.refreshDelay, o.refreshGroups, o.refreshRoles
		redirect, reason := o.refreshRedirect, o.refreshReason
		o.mu.Unlock()
		if redirect != 0 {
			http.Redirect(w, r, opIssuer+"/landing", redirect)
			return
		}
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		if status != 0 && reason != "" {
			writeJSON(w, status, map[string]string{"error": code, "error_description": reason})
			return
		}
		if status != 0 {
			o.writeError(w, status, code)
			return
		}
		o.mu.Lock()
		if r.PostForm.Get("refresh_token") != o.refresh {
			o.mu.Unlock()
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		sub := o.refreshSub
		if sub == "" {
			sub = "u-alice"
		}
		// A refreshed access token is a JWT, as Keycloak's are; its aud is not
		// the client.
		atClaims := baseClaims(sub)
		atClaims["aud"], atClaims["azp"], atClaims["typ"] = "account", opClientID, "Bearer"
		access := o.idToken(atClaims)
		o.access[access] = sub
		if o.refreshAccessOpaque {
			access = "at-" + rand.Text()
		}
		o.lastAccess = access
		o.issued = append(o.issued, access)
		out := map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": 300}
		if !o.refreshNoRotate {
			o.refresh = rand.Text() // rotation: the old token is dead
			out["refresh_token"] = o.refresh
			o.issued = append(o.issued, o.refresh)
		}
		if groups != nil {
			claims := baseClaims(sub)
			claims["groups"] = groups
			if roles != nil {
				claims["roles"] = roles
			}
			id := o.idToken(claims)
			out["id_token"] = id
			o.issued = append(o.issued, id)
		}
		o.mu.Unlock()
		writeJSON(w, http.StatusOK, out)
	case grantTokenExchange:
		o.tokenExchange(w, r)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
	}
}

// userInfo answers the UserInfo endpoint for an access token it handed out.
func (o *op) userInfo(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	groups := o.userinfo
	_, known := o.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	o.mu.Unlock()
	if !known || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sub": "u-alice", "groups": groups})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

const grantTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange"

// clientAuthenticated reports whether r carries the client secret, in the
// Authorization header or the form, when the provider has one set.
func (o *op) clientAuthenticated(r *http.Request) bool {
	o.mu.Lock()
	secret := o.clientSecret
	o.mu.Unlock()
	if secret == "" {
		return true
	}
	if id, pw, ok := r.BasicAuth(); ok {
		id, _ = url.QueryUnescape(id)
		pw, _ = url.QueryUnescape(pw)
		return id == opClientID && pw == secret
	}
	return r.PostForm.Get("client_id") == opClientID && r.PostForm.Get("client_secret") == secret
}

// writeError answers an OAuth error whose description is a fresh secret, so a
// test can prove no response body reaches an error or a log line.
func (o *op) writeError(w http.ResponseWriter, status int, code string) {
	desc := "body-" + rand.Text()
	o.mu.Lock()
	o.issued = append(o.issued, desc)
	o.mu.Unlock()
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

// tokenExchange is RFC 8693 as Keycloak answers it: an access token for the
// audience asked for, with the subject token's subject, and no refresh token.
func (o *op) tokenExchange(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	form := url.Values{}
	for k, v := range r.PostForm {
		form[k] = append([]string(nil), v...)
	}
	o.exchanges = append(o.exchanges, form)
	status, code, delay := o.exchangeStatus, o.exchangeError, o.exchangeDelay
	hangUp, body, redirect := o.exchangeHangUp, o.exchangeBody, o.exchangeRedirect
	o.mu.Unlock()
	if redirect != 0 {
		http.Redirect(w, r, opIssuer+"/landing", redirect)
		return
	}
	if hangUp {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			o.t.Error(err)
			return
		}
		_ = conn.Close()
		return
	}
	if body != "" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
		return
	}
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	if status != 0 {
		o.writeError(w, status, code)
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	sub, ok := o.access[form.Get("subject_token")]
	if !ok || form.Get("subject_token_type") != "urn:ietf:params:oauth:token-type:access_token" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	claims := baseClaims(sub)
	claims["aud"], claims["azp"], claims["typ"] = form.Get("audience"), opClientID, "Bearer"
	claims["email"] = "alice@example.invalid"
	if o.exchangeAud != nil {
		claims["aud"] = o.exchangeAud
	}
	if o.exchangeSub != "" {
		claims["sub"] = o.exchangeSub
	}
	if o.exchangeMod != nil {
		o.exchangeMod(claims)
	}
	key := o.exchangeKey
	if key == nil {
		key = signingKey(o.t)
	}
	tok := o.sign(claims, key)
	if o.exchangeOpaque {
		tok = "xt-" + rand.Text()
	}
	o.issued = append(o.issued, tok)
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": tok, "issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
		"token_type": "Bearer", "expires_in": 300,
	})
}

// offline gives the provider a live offline token and returns it, as if a
// sign-in had collected it.
func (o *op) offline() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.refresh = rand.Text()
	o.issued = append(o.issued, o.refresh)
	return o.refresh
}

// revoke is RFC 7009 as Keycloak 26 answers it (keycloak-checks C9): 401 for
// a client that does not authenticate, otherwise 200 whether or not the token
// was live. Revoking the live offline token ends it (C6).
func (o *op) revoke(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	o.mu.Lock()
	status, delay, hangUp, redirect := o.revokeStatus, o.revokeDelay, o.revokeHangUp, o.revokeRedirect
	o.mu.Unlock()
	if redirect != 0 {
		http.Redirect(w, r, opIssuer+"/landing", redirect)
		return
	}
	if hangUp {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			o.t.Error(err)
			return
		}
		_ = conn.Close()
		return
	}
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	if status != 0 {
		o.writeError(w, status, "server_error")
		return
	}
	if !o.clientAuthenticated(r) {
		o.writeError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	o.mu.Lock()
	form := url.Values{}
	for k, v := range r.PostForm {
		form[k] = append([]string(nil), v...)
	}
	o.revokes = append(o.revokes, form)
	if form.Get("token") == o.refresh {
		o.refresh = "revoked-" + rand.Text() // handed to no one, so no refresh matches it
	}
	o.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

// landing is a page an auth proxy might send a redirect to: it answers 200 to
// anything and counts the requests, so a test can prove none reached it.
func (o *op) landing(w http.ResponseWriter, _ *http.Request) {
	o.mu.Lock()
	o.landings++
	o.mu.Unlock()
	w.Header().Set("Content-Type", "text/html")
	_, _ = w.Write([]byte("<html>login</html>"))
}

// refreshRequest is what one refresh request sent to authenticate.
type refreshRequest struct {
	form          url.Values
	authorization string
}

func cloneForm(v url.Values) url.Values {
	out := url.Values{}
	for k, vv := range v {
		out[k] = append([]string(nil), vv...)
	}
	return out
}
