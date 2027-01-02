// Package oauth connects people's accounts to connectors: it finds a
// connector's authorization server (RFC 9728, RFC 8414), registers Tapas
// as a client when no client was pasted and the server allows it (RFC
// 7591), starts the authorization code flow with PKCE S256 and a state
// kept hashed in the database, finishes it on any replica, refreshes
// tokens and revokes them (RFC 7009). Every request goes through the HTTP
// client it is given: the guarded one in production.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/tink-crypto/tink-go/v2/tink"
	"golang.org/x/oauth2"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/catalog"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// Limits of a sign-in.
const (
	// StateTTL is how long a started sign-in may be finished.
	StateTTL = 10 * time.Minute
	// HTTPTimeout bounds each call to an authorization server.
	HTTPTimeout = 15 * time.Second
)

// Clients reads connectors and their OAuth clients (the registry).
type Clients interface {
	Get(ctx context.Context, id string) (connectors.Connector, error)
	ClientSecret(ctx context.Context, id string) (string, error)
	// Registered stores a client Tapas registered itself on c, which has
	// none, when c.Rev is still its revision.
	Registered(ctx context.Context, actor model.Actor, c connectors.Connector, clientID, secret string) (connectors.Connector, error)
	// Pin pins the authorization server s on c, which has none, when c.Rev
	// is still its revision (store.ErrConflict otherwise).
	Pin(ctx context.Context, actor model.Actor, c connectors.Connector, s connectors.AuthServer) (connectors.Connector, error)
	// ServerMoved records that c's MCP server names another authorization
	// server than the one pinned on c.
	ServerMoved(ctx context.Context, actor model.Actor, c connectors.Connector) error
	// ClientRejected records that c's vendor refused its client id and
	// secret at a sign-in, when c.Rev is still its revision.
	ClientRejected(ctx context.Context, actor model.Actor, c connectors.Connector) error
}

// Config wires a Service. Every field but InternalHosts and Now is
// required.
type Config struct {
	DB *store.Store
	// Seal is the gateway's sessions key; it seals the PKCE verifier.
	Seal    tink.AEAD
	Clients Clients
	// HTTP reaches the MCP and authorization servers: the guarded client
	// (httpx.Guard), which follows no redirect.
	HTTP *http.Client
	// InternalHosts may be named over plain http (connectors.internalHosts);
	// every other discovered address must be https.
	InternalHosts []string
	// PublicURL is the platform's public URL (mcp.publicURL): each
	// connector's redirect address is built from it
	// (connectors.RedirectURI).
	PublicURL string
	// ClientName is what a client registered here (RFC 7591 client_name)
	// is called: the vendor shows it on its consent screen, so it is the
	// install's brand. A client is registered once per connector and kept,
	// so a later name only reaches clients registered after it.
	ClientName string
	// Now is the clock; nil is the real one.
	Now func() time.Time
}

// Service runs sign-ins to connectors.
type Service struct {
	c     Config
	mu    sync.Mutex
	cache map[string]cachedServer
}

var _ vault.OAuth = (*Service)(nil)

// New returns the Service over c. It panics without a required field.
func New(c Config) *Service {
	if c.DB == nil || c.Seal == nil || c.Clients == nil || c.HTTP == nil {
		panic("oauth.New: Config.DB, Seal, Clients and HTTP are required")
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return &Service{c: c, cache: map[string]cachedServer{}}
}

const stateTable = "connector_oauth_states"

func verifierAD(hash []byte) []byte {
	return connectors.SealContext(stateTable, hex.EncodeToString(hash), "verifier_sealed")
}

func hashState(state string) []byte {
	sum := sha256.Sum256([]byte(state))
	return sum[:]
}

// Start begins person's sign-in to c, for their own connection, and returns
// the vendor's address to send them to.
// Who may do so is the caller's to check. The first sign-in pins c's
// authorization server; a later one is connectors.ErrServerMoved when the
// MCP server names another since. With no client on c, one is registered
// when the server allows it (actor is on the audit log for both), else it
// is connectors.ErrNeedsClient.
func (s *Service) Start(ctx context.Context, actor model.Actor, c connectors.Connector, person string) (string, error) {
	return s.start(ctx, actor, c, store.ConnectorOAuthState{Person: person})
}

// StartShared begins an admin's sign-in to c for a shared connection, as
// what says, as Start does; only admin may finish it, and Complete's grant
// has what in Shared. The service is asked to name the account too, where
// it does so only when asked (catalog.IdentityScopes). Who may do so is the
// caller's to check.
func (s *Service) StartShared(ctx context.Context, actor model.Actor, c connectors.Connector, admin string, what store.SharedSignIn) (string, error) {
	return s.start(ctx, actor, c, store.ConnectorOAuthState{Person: admin, Shared: &what})
}

// start begins a sign-in to c by st.Person, recording st.
func (s *Service) start(ctx context.Context, actor model.Actor, c connectors.Connector, st store.ConnectorOAuthState) (string, error) {
	if s.redirectURI(c.Slug) == "" {
		return "", errors.New("oauth: no redirect address: set the platform's public URL (mcp.publicURL)")
	}
	c, e, err := s.startEndpoints(ctx, actor, c)
	if err != nil {
		return "", err
	}
	if c, err = s.client(ctx, actor, c, e); err != nil {
		return "", err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	state := base64.RawURLEncoding.EncodeToString(raw)
	verifier := oauth2.GenerateVerifier()
	hash := hashState(state)
	sealed, err := s.c.Seal.Encrypt([]byte(verifier), verifierAD(hash))
	if err != nil {
		return "", err
	}
	now := s.c.Now()
	st.StateHash, st.ConnectorID, st.ConnectorBinding, st.VerifierSealed = hash, c.ID, c.SignInBinding, sealed
	st.RedirectURI, st.Issuer, st.CreatedAt, st.ExpiresAt = s.redirectURI(c.Slug), e.issuer, now, now.Add(StateTTL)
	if err := s.c.DB.ConnectorConnections().StartOAuth(ctx, st); err != nil {
		return "", err
	}
	// The connector's own parameters go first, so none replaces one set
	// after them (the catalogue refuses those names anyway).
	var opts []oauth2.AuthCodeOption
	for k, v := range c.OAuth.AuthorizeParams {
		opts = append(opts, oauth2.SetAuthURLParam(k, v))
	}
	opts = append(opts, oauth2.S256ChallengeOption(verifier))
	if e.resource != "" {
		opts = append(opts, oauth2.SetAuthURLParam("resource", e.resource))
	}
	conf := s.config(c, e, "", s.redirectURI(c.Slug))
	if st.Shared != nil {
		conf.Scopes = append(slices.Clone(conf.Scopes), catalog.IdentityScopes(c)...)
	}
	return conf.AuthCodeURL(state, opts...), nil
}

// client is c with an OAuth client: its own, or one registered now (RFC
// 7591) and stored on it.
func (s *Service) client(ctx context.Context, actor model.Actor, c connectors.Connector, e endpoints) (connectors.Connector, error) {
	if c.OAuth.ClientID != "" {
		return c, nil
	}
	if e.register == "" {
		return c, connectors.ErrNeedsClient
	}
	rctx, cancel := context.WithTimeout(ctx, HTTPTimeout)
	defer cancel()
	res, err := oauthex.RegisterClient(rctx, e.register, &oauthex.ClientRegistrationMetadata{
		RedirectURIs: []string{s.redirectURI(c.Slug)}, TokenEndpointAuthMethod: "client_secret_basic",
		GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"},
		ClientName: s.c.ClientName, Scope: strings.Join(c.Scopes, " "),
	}, s.c.HTTP)
	if err != nil {
		var re *oauthex.ClientRegistrationError
		if errors.As(err, &re) {
			return c, connectors.NewOAuthError(re.ErrorCode)
		}
		return c, &connectors.OAuthError{Code: connectors.CodeUnreachable}
	}
	got, err := s.c.Clients.Registered(ctx, actor, c, res.ClientID, res.ClientSecret)
	if errors.Is(err, store.ErrConflict) {
		// Someone else registered or changed it meanwhile: use theirs.
		if got, err = s.c.Clients.Get(ctx, c.ID); err == nil && got.OAuth.ClientID == "" {
			err = connectors.ErrNeedsClient
		}
	}
	return got, err
}

// Complete finishes, for person, the sign-in the vendor sent them back
// from with state, code and iss, to the callback page of the connector
// slug: the state must be one person started while the connector had the
// address, endpoints and client it has now (its SignInBinding; a rename or
// a tools snapshot does not matter), unused and not expired (else connectors.ErrSignInExpired; the state is
// spent either way), and for slug's redirect address (else CodeRedirect).
// For discovered endpoints an iss must be the pinned issuer, and is
// required when the server said it sends it (else CodeIssuer; RFC 9207). The code is exchanged with the PKCE verifier and
// the same redirect address.
func (s *Service) Complete(ctx context.Context, person, slug, state, code, iss string) (vault.Grant, error) {
	st, err := s.c.DB.ConnectorConnections().TakeOAuthState(ctx, hashState(state))
	if errors.Is(err, store.ErrNotFound) {
		return vault.Grant{}, connectors.ErrSignInExpired
	}
	if err != nil {
		return vault.Grant{}, err
	}
	if st.Person != person || !s.c.Now().Before(st.ExpiresAt) {
		return vault.Grant{}, connectors.ErrSignInExpired
	}
	c, err := s.c.Clients.Get(ctx, st.ConnectorID)
	if errors.Is(err, store.ErrNotFound) || err == nil && c.SignInBinding != st.ConnectorBinding {
		return vault.Grant{}, connectors.ErrSignInExpired
	}
	if err != nil {
		return vault.Grant{}, err
	}
	// A distinct redirect address per connector, checked against the page
	// the answer reached, and the issuer check are the OAuth security BCP's
	// defences against mix-up (RFC 9700 section 4.4).
	if st.RedirectURI != s.redirectURI(slug) {
		return vault.Grant{}, &connectors.OAuthError{Code: connectors.CodeRedirect}
	}
	e, err := pinnedEndpoints(c)
	if err != nil {
		return vault.Grant{}, err
	}
	// A discovered server's issuer is always known (pinned). Static
	// endpoints have none to compare with, so an iss from them is ignored,
	// as RFC 9207 lets a client that cannot compare do: some vendors with
	// static catalogue endpoints (Google) send iss, and the distinct
	// redirect address above already tells their answers apart.
	if st.Issuer != "" && iss != st.Issuer && (iss != "" || e.issParam) {
		return vault.Grant{}, &connectors.OAuthError{Code: connectors.CodeIssuer}
	}
	verifier, err := s.c.Seal.Decrypt(st.VerifierSealed, verifierAD(st.StateHash))
	if err != nil {
		return vault.Grant{}, errors.New("oauth: the sign-in's verifier does not open with this gateway's sessions key")
	}
	secret, err := s.c.Clients.ClientSecret(ctx, c.ID)
	if err != nil {
		return vault.Grant{}, err
	}
	opts := []oauth2.AuthCodeOption{oauth2.VerifierOption(string(verifier))}
	if e.resource != "" {
		opts = append(opts, oauth2.SetAuthURLParam("resource", e.resource))
	}
	hctx, cancel := s.httpContext(ctx)
	defer cancel()
	tok, err := s.config(c, e, secret, st.RedirectURI).Exchange(hctx, code, opts...)
	if err != nil {
		return vault.Grant{}, s.exchangeFailed(ctx, c, tokenError(err))
	}
	t, err := tokensOf(tok, c.Scopes)
	if err != nil {
		return vault.Grant{}, err
	}
	t.Account = accountOf(tok)
	if st.Shared != nil {
		t.Identity = identityOf(tok, c.OAuth.ClientID, st.Issuer, s.c.Now())
	}
	return vault.Grant{Connector: c, Tokens: t, Revoke: s.revokerWith(c, e, secret), Shared: st.Shared}, nil
}

// exchangeFailed logs a failed code exchange of a sign-in to c by its OAuth
// error code, server_unreachable when there was no answer (never the code
// or a secret) and, when the vendor refused the
// client itself (invalid_client), records that on c for admins. It
// returns err.
func (s *Service) exchangeFailed(ctx context.Context, c connectors.Connector, err error) error {
	var oe *connectors.OAuthError
	if !errors.As(err, &oe) {
		return err
	}
	slog.Warn("connectors.sign_in_failed", "connector", c.ID, "slug", c.Slug, "code", oe.Code)
	if oe.Code == codeInvalidClient {
		if merr := s.c.Clients.ClientRejected(ctx, model.Actor{System: model.SystemGateway}, c); merr != nil {
			slog.Error("connectors.mark_client_rejected", "connector", c.ID, "err", merr)
		}
	}
	return err
}

const codeInvalidClient = "invalid_client"

// CheckClient asks c's token endpoint whether c's client id and secret
// belong together, before an admin saves them: it trades a code nobody was
// given, with a fresh PKCE verifier and c's redirect address. RFC 6749
// section 5.2 has the server refuse the client first (invalid_client: it is
// rejected) and only then the code (invalid_grant: the client was
// accepted). Any other answer, an unreachable server, or a token endpoint
// not known yet (discovered at the first sign-in) is ClientUnverified. The
// secret goes only to c's token endpoint, as a sign-in sends it.
func (s *Service) CheckClient(ctx context.Context, c connectors.Connector, secret string) string {
	e, err := pinnedEndpoints(c)
	redirect := s.redirectURI(c.Slug)
	if err != nil || e.token == "" || redirect == "" {
		return connectors.ClientUnverified
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return connectors.ClientUnverified
	}
	opts := []oauth2.AuthCodeOption{oauth2.VerifierOption(oauth2.GenerateVerifier())}
	if e.resource != "" {
		opts = append(opts, oauth2.SetAuthURLParam("resource", e.resource))
	}
	hctx, cancel := s.httpContext(ctx)
	defer cancel()
	_, err = s.config(c, e, secret, redirect).Exchange(hctx, "tapas-client-check-"+base64.RawURLEncoding.EncodeToString(raw), opts...)
	var oe *connectors.OAuthError
	if err == nil || !errors.As(tokenError(err), &oe) {
		return connectors.ClientUnverified
	}
	switch oe.Code {
	case codeInvalidClient:
		return connectors.ClientRejected
	case "invalid_grant":
		return connectors.ClientVerified
	}
	return connectors.ClientUnverified
}

// Refresh trades refresh for new tokens at c's token endpoint. A refusal
// is a *connectors.OAuthError with the server's code (invalid_grant: for
// good).
func (s *Service) Refresh(ctx context.Context, c connectors.Connector, refresh string) (vault.Tokens, error) {
	e, err := pinnedEndpoints(c)
	if err != nil {
		return vault.Tokens{}, err
	}
	secret, err := s.c.Clients.ClientSecret(ctx, c.ID)
	if err != nil {
		return vault.Tokens{}, err
	}
	hctx, cancel := s.httpContext(ctx)
	defer cancel()
	tok, err := s.config(c, e, secret, s.redirectURI(c.Slug)).TokenSource(hctx, &oauth2.Token{RefreshToken: refresh}).Token()
	if err != nil {
		return vault.Tokens{}, tokenError(err)
	}
	return tokensOf(tok, c.Scopes)
}

// config is the oauth2 client of c at e. A client without a secret sends
// its id in the body; one with a secret uses basic auth, unless the server
// only takes it in the body.
func (s *Service) config(c connectors.Connector, e endpoints, secret, redirectURI string) *oauth2.Config {
	style := oauth2.AuthStyleInHeader
	if secret == "" || len(e.authMethods) > 0 && !slices.Contains(e.authMethods, "client_secret_basic") && slices.Contains(e.authMethods, "client_secret_post") {
		style = oauth2.AuthStyleInParams
	}
	return &oauth2.Config{
		ClientID: c.OAuth.ClientID, ClientSecret: secret, RedirectURL: redirectURI, Scopes: c.Scopes,
		Endpoint: oauth2.Endpoint{AuthURL: e.authorize, TokenURL: e.token, AuthStyle: style},
	}
}

// redirectURI is the redirect address of the connector slug.
func (s *Service) redirectURI(slug string) string { return connectors.RedirectURI(s.c.PublicURL, slug) }

// httpContext makes oauth2 use the configured client, under HTTPTimeout.
func (s *Service) httpContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithValue(ctx, oauth2.HTTPClient, s.c.HTTP), HTTPTimeout)
}

// tokenError is err from a token endpoint reduced to its OAuth error code.
func tokenError(err error) error {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		return connectors.NewOAuthError(re.ErrorCode)
	}
	return &connectors.OAuthError{Code: connectors.CodeUnreachable}
}

// tokensOf is what tok holds; requested are the scopes asked for, taken as
// granted when the server does not say.
func tokensOf(tok *oauth2.Token, requested []string) (vault.Tokens, error) {
	if tok.AccessToken == "" || tok.TokenType != "" && !strings.EqualFold(tok.TokenType, "bearer") {
		return vault.Tokens{}, &connectors.OAuthError{Code: "unsupported_token_type"}
	}
	t := vault.Tokens{Access: tok.AccessToken, Refresh: tok.RefreshToken, Expiry: tok.Expiry, Scopes: requested}
	if granted, ok := tok.Extra("scope").(string); ok && granted != "" {
		t.Scopes = strings.Fields(granted)
	}
	return t, nil
}

// accountOf is the account tok's answer names: team.id with authed_user.id
// (Slack's oauth.v2.access) or user_id (oauth.v2.user.access). It comes
// from the token endpoint Tapas itself called over TLS with the code, so it
// is the account that signed in. Without both ids it is none.
func accountOf(tok *oauth2.Token) vault.Account {
	str := func(v any) string { s, _ := v.(string); return s }
	field := func(v any, k string) string { m, _ := v.(map[string]any); return str(m[k]) }
	a := vault.Account{Team: field(tok.Extra("team"), "id"), User: field(tok.Extra("authed_user"), "id")}
	if a.User == "" {
		a.User = str(tok.Extra("user_id"))
	}
	if a.Team == "" || a.User == "" {
		return vault.Account{}
	}
	return a
}
