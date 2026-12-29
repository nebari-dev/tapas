package authoidc

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/identity"
)

// RFC 8693 names. oauth2 has no token-exchange grant, so the exchange is a
// plain form POST to the token endpoint.
const (
	grantTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange"
	tokenTypeAccess    = "urn:ietf:params:oauth:token-type:access_token"
	// maxTokenAnswer is the most of a token endpoint answer read, as oauth2
	// reads (internal/token.go doTokenRoundTrip).
	maxTokenAnswer = 1 << 20
)

var (
	_ authprovider.OfflineMinter    = (*Provider)(nil)
	_ authprovider.OfflineConfirmer = (*Provider)(nil)
)

// gone are the descriptions with which Keycloak refuses a refresh because of
// the person (TokenManager.validateToken), not of the token.
var gone = []string{"User disabled", "Unknown user"}

// ConfirmOffline is authprovider.OfflineConfirmer. The claims are read as a
// session's revalidation reads them: from a refreshed ID token, or else from
// UserInfo; neither is ErrUnavailable.
func (p *Provider) ConfirmOffline(ctx context.Context, offline string) (identity.Claims, string, error) {
	d := p.discovery()
	if d == nil {
		return identity.Claims{}, "", fmt.Errorf("%w: discovery has not succeeded", authprovider.ErrUnavailable)
	}
	tok, err := p.refreshOffline(ctx, d, offline)
	var re *oauth2.RetrieveError
	switch {
	case errors.As(err, &re) && re.ErrorCode == "invalid_grant" && slices.Contains(gone, re.ErrorDescription):
		return identity.Claims{}, "", authprovider.ErrRevoked
	case errors.As(err, &re) && re.ErrorCode == "invalid_grant":
		return identity.Claims{}, "", authprovider.ErrExpired
	case err != nil:
		return identity.Claims{}, "", fmt.Errorf("%w: refresh: %s", authprovider.ErrUnavailable, errText(err))
	}
	ctx = oidc.ClientContext(ctx, p.client)
	if rawID, _ := tok.Extra("id_token").(string); rawID != "" {
		if c, ok := p.claimsFrom(ctx, d, rawID); ok {
			return c, tok.RefreshToken, nil
		}
	}
	if c, ok := p.userInfoClaims(ctx, d, tok); ok {
		return c, tok.RefreshToken, nil
	}
	return identity.Claims{}, tok.RefreshToken, fmt.Errorf("%w: the refresh confirmed no groups", authprovider.ErrUnavailable)
}

// refreshOffline asks for fresh tokens with the offline token, once. The
// error is oauth2's: it may hold the answer's body, so it is never returned
// or logged as it is.
func (p *Provider) refreshOffline(ctx context.Context, d *discovered, offline string) (*oauth2.Token, error) {
	// One attempt: with the auth style left to detect, oauth2 sends a failed
	// refresh again with the secret in the form (internal/token.go:216-246),
	// which doubles a timeout and can present a token Keycloak already
	// rotated. A confidential client authenticates in the header, as exchange
	// and RevokeOffline do; a public client sends its id in the form
	// (internal/token.go:187-191). p.oauth builds a new Config per call, so
	// this changes no other caller.
	conf := p.oauth(d, "")
	conf.Endpoint.AuthStyle = oauth2.AuthStyleInParams
	if conf.ClientSecret != "" {
		conf.Endpoint.AuthStyle = oauth2.AuthStyleInHeader
	}
	// The refresh follows no redirect: a 307 or 308 would re-post the offline
	// token to wherever it points. A 3xx comes back as a RetrieveError with
	// no invalid_grant, so it is ErrUnavailable for the callers.
	return conf.TokenSource(oidc.ClientContext(ctx, p.noRedirectClient()), &oauth2.Token{RefreshToken: offline}).Token()
}

// Mint refreshes with the offline token, exchanges the fresh access token for
// one whose requested audience is audience and requested scope is scope (sent
// as given), verifies the issued token's signature, issuer and expiry, checks
// that its subject is the refreshed access token's, and returns it with its
// aud and exp as issued. It does not judge the audience: the broker does.
// Minted.Offline is set whenever the refresh succeeded, also with an error
// from what follows, because the provider may have rotated the token. Each
// request has the provider client's timeout. No error text carries a response
// body or a token: verification errors are not repeated, since go-oidc puts
// the JWKS answer's body in its own.
func (p *Provider) Mint(ctx context.Context, offline, audience, scope string) (authprovider.Minted, error) {
	d := p.discovery()
	if d == nil {
		return authprovider.Minted{}, fmt.Errorf("%w: discovery has not succeeded", authprovider.ErrUnavailable)
	}
	tok, err := p.refreshOffline(ctx, d, offline)
	ctx = oidc.ClientContext(ctx, p.client)
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && re.ErrorCode == "invalid_grant" {
			return authprovider.Minted{}, authprovider.ErrRevoked
		}
		return authprovider.Minted{}, fmt.Errorf("%w: refresh: %s", authprovider.ErrUnavailable, errText(err))
	}
	// oauth2 keeps the token it was given when the answer has none.
	m := authprovider.Minted{Offline: tok.RefreshToken}

	refreshed, err := d.access.Verify(ctx, tok.AccessToken)
	if err != nil || refreshed.Subject == "" {
		return m, fmt.Errorf("%w: the refreshed access token did not verify", authprovider.ErrUnverifiable)
	}
	raw, err := p.exchange(ctx, d, tok.AccessToken, audience, scope)
	if err != nil {
		return m, err
	}
	issued, err := d.access.Verify(ctx, raw)
	if err != nil {
		return m, fmt.Errorf("%w: the issued token did not verify", authprovider.ErrUnverifiable)
	}
	if subtle.ConstantTimeCompare([]byte(issued.Subject), []byte(refreshed.Subject)) != 1 {
		return m, fmt.Errorf("%w: the issued token names another subject", authprovider.ErrUnverifiable)
	}
	m.Token, m.Expires, m.Audience = raw, issued.Expiry, issued.Audience
	return m, nil
}

// noRedirectClient is p.client (same transport and timeout) answering a
// redirect as the response itself. Followed, a 301, 302 or 303 from a proxy
// in front of the provider becomes a GET that a login page may answer 200,
// and a 307 or 308 re-posts the token to wherever it points.
func (p *Provider) noRedirectClient() *http.Client {
	c := *p.client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

// exchange asks the token endpoint for an access token for audience and
// scope in place of subject (RFC 8693) and returns it unverified. The client
// authenticates as oauth2 does by default, in the Authorization header with
// both parts form-escaped (RFC 6749 2.3.1); a public client sends its id in
// the form.
func (p *Provider) exchange(ctx context.Context, d *discovered, subject, audience, scope string) (string, error) {
	form := url.Values{
		"grant_type":           {grantTokenExchange},
		"subject_token":        {subject},
		"subject_token_type":   {tokenTypeAccess},
		"requested_token_type": {tokenTypeAccess},
		"audience":             {audience},
	}
	if scope != "" {
		form.Set("scope", scope)
	}
	secret := p.secret()
	if secret == "" {
		form.Set("client_id", p.cfg.ClientID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.provider.Endpoint().TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("%w: token exchange: %s", authprovider.ErrUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if secret != "" {
		req.SetBasicAuth(url.QueryEscape(p.cfg.ClientID), url.QueryEscape(secret))
	}
	resp, err := p.noRedirectClient().Do(req)
	if err != nil {
		// A transport error names the token endpoint's URL, which holds no secret.
		return "", fmt.Errorf("%w: token exchange: %s", authprovider.ErrUnavailable, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenAnswer))
	if err != nil {
		return "", fmt.Errorf("%w: token exchange answer unreadable", authprovider.ErrUnavailable)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	_ = json.Unmarshal(body, &out)
	switch {
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		// Any answer that is not a success, 429 and 5xx included, is a
		// refusal: ErrUnavailable is only for no answer (Q51). Like errText:
		// the status and the OAuth error code, not the body.
		return "", fmt.Errorf("%w: token exchange answered %d (%s)", authprovider.ErrExchangeRefused, resp.StatusCode, out.Error)
	case out.AccessToken == "":
		return "", fmt.Errorf("%w: the token exchange answered no access token", authprovider.ErrUnverifiable)
	}
	return out.AccessToken, nil
}

// RevokeOffline asks the provider's revocation endpoint (RFC 7009) to end the
// offline token, with token_type_hint=refresh_token and the client
// authenticated as in exchange. Only a 2xx is final; Keycloak answers 200 for
// a token that is already dead. A provider with no revocation endpoint is a
// plain error, also final, since asking again cannot help. Every other
// outcome (discovery not finished, no answer, any other status) is
// ErrUnavailable, and an answer's status is in the text; the body is not read
// (Q102). A redirect is not followed: it is that other status.
func (p *Provider) RevokeOffline(ctx context.Context, offline string) error {
	d := p.discovery()
	if d == nil {
		return fmt.Errorf("%w: discovery has not succeeded", authprovider.ErrUnavailable)
	}
	if d.revocation == "" {
		return errors.New("the provider has no revocation endpoint")
	}
	form := url.Values{"token": {offline}, "token_type_hint": {"refresh_token"}}
	secret := p.secret()
	if secret == "" {
		form.Set("client_id", p.cfg.ClientID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.revocation, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("%w: revocation: %s", authprovider.ErrUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if secret != "" {
		req.SetBasicAuth(url.QueryEscape(p.cfg.ClientID), url.QueryEscape(secret))
	}
	resp, err := p.noRedirectClient().Do(req)
	if err != nil {
		// A transport error names the revocation endpoint's URL, which holds no secret.
		return fmt.Errorf("%w: revocation: %s", authprovider.ErrUnavailable, err)
	}
	// Drain a little so the connection can be reused; the body is never shown.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxTokenAnswer))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%w: revocation endpoint answered %d", authprovider.ErrUnavailable, resp.StatusCode)
	}
	return nil
}

// The reasons of agent_token.collect_failed for a failure of the second
// request itself; the host's are collectReason's.
const (
	reasonIdpRefused     = "idp_refused"
	reasonExchangeFailed = "exchange_failed"
	reasonIDTokenRefused = "id_token_refused"
	reasonNoOfflineScope = "no_offline_scope"
)

// collectReason is the agent_token.collect_failed reason for an error the
// host answered: person_unknown for authprovider.ErrPersonUnknown, blocked
// for authprovider.ErrBlocked (an admin blocked the person after the host
// was asked, Q46), and store_failed for anything else, the host's switch
// being off among them (a host without a keeper answers WantsOfflineToken
// false, so the second request reaches KeepOfflineToken only on a host that
// had one).
func collectReason(err error) string {
	switch {
	case errors.Is(err, authprovider.ErrPersonUnknown):
		return "person_unknown"
	case errors.Is(err, authprovider.ErrBlocked):
		return "blocked"
	default:
		return "store_failed"
	}
}

// collectFailed logs a host's refusal to collect: the reason, and the error
// only for a store failure, whose text names no token.
func collectFailed(err error) {
	reason := collectReason(err)
	if reason == "store_failed" {
		slog.Warn("agent_token.collect_failed", "reason", reason, "err", err)
		return
	}
	slog.Warn("agent_token.collect_failed", "reason", reason)
}

// offlineOAuth is the second request's client: the same client and
// redirect address as a sign-in, asking for openid and offline_access only.
func (p *Provider) offlineOAuth(d *discovered, redirect string) *oauth2.Config {
	c := p.oauth(d, redirect)
	c.Scopes = []string{oidc.ScopeOpenID, oidc.ScopeOfflineAccess}
	return c
}

// startOffline sends the browser, just signed in as subject, on the second
// request: a new flow marked k=offline that carries subject, and an
// authorization request for openid and
// offline_access with prompt=none, PKCE and a nonce, to the sign-in's
// redirect address. The identity provider answers it from the browser's
// session without a screen (keycloak-checks C2).
func (p *Provider) startOffline(w http.ResponseWriter, r *http.Request, next, subject string) {
	d := p.discovery()
	if d == nil { // discovery never ends once it succeeded; the sign-in just used it
		http.Redirect(w, r, next, http.StatusFound)
		return
	}
	f := flow{state: rand.Text(), verifier: oauth2.GenerateVerifier(), nonce: rand.Text(), next: next, step: stepOffline, subject: subject}
	c := p.flowCookie(r, f.state)
	c.Value, c.MaxAge = f.encode(), int(flowMaxAge.Seconds())
	http.SetCookie(w, &c)
	u := p.offlineOAuth(d, p.baseURL(r)+callbackPath).AuthCodeURL(f.state, oauth2.S256ChallengeOption(f.verifier),
		oidc.Nonce(f.nonce), oauth2.SetAuthURLParam("prompt", "none"))
	http.Redirect(w, r, u, http.StatusFound)
}

// offlineCallback ends the second request: it redeems the code, checks the
// ID token, its nonce and that its subject is the sign-in's, and hands the offline token, with the ID token's
// issuer and subject, to the host. The token response must list
// offline_access (Q5). The person was signed in by the sign-in callback, so
// whatever happens they go on to next, and no session cookie is set (Q4).
// A provider with the switch off (another replica's flow) redeems no code.
// No token, code or body is logged.
func (p *Provider) offlineCallback(w http.ResponseWriter, r *http.Request, f flow) {
	if p.offline {
		p.collect(r, f)
	}
	http.Redirect(w, r, f.next, http.StatusFound)
}

// collect is offlineCallback's work; each failure is one
// agent_token.collect_failed warning.
func (p *Provider) collect(r *http.Request, f flow) {
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		slog.Warn("agent_token.collect_failed", "reason", reasonIdpRefused, "error", e)
		return
	}
	d := p.discovery()
	if d == nil {
		slog.Warn("agent_token.collect_failed", "reason", reasonExchangeFailed, "err", "discovery has not succeeded")
		return
	}
	ctx := oidc.ClientContext(r.Context(), p.client)
	tok, err := p.offlineOAuth(d, p.baseURL(r)+callbackPath).Exchange(ctx, q.Get("code"), oauth2.VerifierOption(f.verifier))
	if err != nil {
		slog.Warn("agent_token.collect_failed", "reason", reasonExchangeFailed, "err", errText(err))
		return
	}
	// The verification error is not logged: go-oidc can put the JWKS
	// answer's body in it. The verifier pins the issuer; the subject must
	// be the one the sign-in just signed in, so the token is kept for the
	// person who started this flow and no one else.
	rawID, _ := tok.Extra("id_token").(string)
	idt, err := d.verifier.Verify(ctx, rawID)
	if err != nil || idt.Subject == "" || subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(f.nonce)) != 1 ||
		subtle.ConstantTimeCompare([]byte(idt.Subject), []byte(f.subject)) != 1 {
		slog.Warn("agent_token.collect_failed", "reason", reasonIDTokenRefused)
		return
	}
	if !responseScopeLists(tok.Extra("scope"), oidc.ScopeOfflineAccess) || tok.RefreshToken == "" {
		slog.Warn("agent_token.collect_failed", "reason", reasonNoOfflineScope)
		return
	}
	c := identity.Claims{Issuer: p.cfg.Issuer, Subject: idt.Subject}
	if err := p.host.KeepOfflineToken(r.Context(), c, tok.RefreshToken); err != nil {
		collectFailed(err)
	}
}
