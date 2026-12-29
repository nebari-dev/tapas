// Package authprovider is the extension point for ways of signing in. A
// provider proves who a person is; the gateway (the host) turns that into an
// Identity, a session and a cookie. Implementations live in
// internal/features and are registered in internal/cli/wiring.
package authprovider

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/auth/session"
	"github.com/nebari-dev/javo/internal/identity"
	"github.com/nebari-dev/javo/internal/reasons"
)

// ErrRevoked means the provider no longer vouches for the person (for
// example the account was deleted): the session ends.
var ErrRevoked = errors.New("sign-in revoked")

// ErrExpired means the person's sign-in at the provider ran out or was signed
// out, which says nothing of the person: the session ends, and they may sign
// in again.
var ErrExpired = errors.New("sign-in expired")

// ErrUnavailable means the provider could not be asked right now: the
// session stays until the outage grace period ends.
var ErrUnavailable = errors.New("sign-in provider unavailable")

// ErrExchangeRefused means the provider answered a token exchange with an
// error (Q51).
var ErrExchangeRefused = errors.New("token exchange refused")

// ErrUnverifiable means the token a provider issued did not verify, or its
// subject is not the refreshed token's (Q51).
var ErrUnverifiable = errors.New("issued token unverifiable")

// ErrPersonUnknown is a Mounter's answer to WantsOfflineToken or
// KeepOfflineToken when the host knows no person who signs in as the
// claims' issuer and subject.
var ErrPersonUnknown = errors.New("no person for this issuer and subject")

// ErrBlocked is a Mounter's answer to KeepOfflineToken when an admin has
// blocked the person's agent access (Q46): nothing was kept.
var ErrBlocked = errors.New("agent access blocked for this person")

// Login option kinds.
const (
	KindPassword = "password"
	KindRedirect = "redirect"
)

// LoginOption is what the login page shows for one provider.
type LoginOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Kind is KindPassword (the page shows a form) or KindRedirect (the page
	// links to StartURL).
	Kind     string `json:"kind"`
	StartURL string `json:"startURL,omitempty"`
	// Disabled means the provider cannot sign anyone in right now (for
	// example the identity provider is unreachable); Reason is the catalog
	// reason code that says why.
	Disabled bool   `json:"disabled,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// Me is the signed-in person as the API reports it.
type Me struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	// Picture is the person's avatar image URL; absent when the provider sends none.
	Picture string   `json:"picture,omitempty" format:"uri"`
	Groups  []string `json:"groups"`
	Roles   []string `json:"roles"`
}

// Signed is the outcome of Mounter.Complete: the cookie to set and the
// person it belongs to.
type Signed struct {
	Cookie http.Cookie
	Me     Me
}

// Provider is one way of signing in.
type Provider interface {
	// ID is the registry key and the Session.Provider value: "local", "oidc".
	ID() string
	// Option is what the login page shows.
	Option() LoginOption
	// Mount registers the provider's own routes.
	Mount(m Mounter)
	// Revalidate asks the provider whether the session's person is still
	// valid. It returns the current claims and the session to store, with
	// RevalidateAt moved forward. It returns ErrRevoked,
	// ErrExpired or ErrUnavailable.
	Revalidate(ctx context.Context, s session.Session) (identity.Claims, session.Session, error)
}

// Mounter is what the host offers a provider while it mounts its routes.
type Mounter interface {
	// API is for JSON routes such as POST /api/auth/local/login.
	API() huma.API
	// Handle is for browser routes such as a redirect callback.
	Handle(pattern string, h http.Handler)
	// LimitLogin counts one sign-in attempt for username from the caller's
	// address and against the wrong passwords username has had. It returns
	// the 429 error to return from the route, or a done func to call with
	// whether the password was right, once it was checked; an attempt that
	// ends without that call counts for nothing.
	LimitLogin(ctx context.Context, username string) (done func(right bool), err error)
	// Reject builds the error for a failed request from a catalog message.
	Reject(status int, code reasons.MessageCode) error
	// Complete finishes a sign-in: it finds or creates the Identity for c,
	// ends the session this browser had, creates s for that Identity and
	// returns the cookie. s.Principal is filled in by the host.
	Complete(ctx context.Context, c identity.Claims, s session.Session) (Signed, error)
	// WantsOfflineToken asks, after Complete and before any request for an
	// offline token, whether the host would keep one for the person who
	// signs in as c's issuer and subject: false when agent tokens are off
	// or the person is blocked, so nothing is created at the identity
	// provider (Q60). An error (an unknown subject, a store failure) means
	// no request either.
	WantsOfflineToken(ctx context.Context, c identity.Claims) (bool, error)
	// KeepOfflineToken stores offline for the person who signs in as c's
	// issuer and subject. An error means nothing was kept; the sign-in
	// stands either way (Q4). No error names the token.
	KeepOfflineToken(ctx context.Context, c identity.Claims, offline string) error
	// Now is the host's clock.
	Now() time.Time
}

// LogoutRedirector is implemented by providers that can sign the person out
// of the identity provider too (OIDC RP-initiated logout). LogoutURL returns
// where to send the browser after the platform session ended, or "" when
// the provider has no such endpoint.
type LogoutRedirector interface {
	LogoutURL(s session.Session) string
}

// Minted is what OfflineMinter.Mint gives back.
type Minted struct {
	Token    string    // the access token for the audience asked for
	Expires  time.Time // its exp
	Audience []string  // its aud, as issued
	Offline  string    // the offline token to keep; "" when the refresh did not happen
}

// OfflineMinter is implemented by providers that can turn a person's offline
// token into a token for one service.
type OfflineMinter interface {
	// Mint refreshes with offline, exchanges the fresh access token for one
	// whose requested audience is audience and requested scope is scope,
	// verifies the issued token's signature, issuer and expiry and that its
	// subject is the refreshed token's, and returns it with its aud and exp
	// as issued; it does not judge the audience. Offline is set whenever the
	// refresh succeeded, also with an error from the exchange. Errors:
	// ErrRevoked (the refresh answered invalid_grant), ErrUnavailable,
	// ErrExchangeRefused, ErrUnverifiable. No error text carries a response
	// body or a token.
	Mint(ctx context.Context, offline, audience, scope string) (Minted, error)
	// RevokeOffline: nil for a 2xx; a plain error when there is no revocation endpoint; otherwise
	// ErrUnavailable, wrapped with a text naming the HTTP status when an answer came (Q102).
	RevokeOffline(ctx context.Context, offline string) error
}

// OfflineConfirmer is implemented by an OfflineMinter that can also say who
// the person of an offline token is now.
type OfflineConfirmer interface {
	// ConfirmOffline refreshes with offline and returns the person's claims
	// as the provider has them now, and the offline token to keep, set
	// whenever the refresh succeeded. Errors: ErrRevoked (the provider says
	// the person is disabled or gone), ErrExpired (any other invalid_grant:
	// only the token is no good), ErrUnavailable. No error text carries a
	// response body or a token.
	ConfirmOffline(ctx context.Context, offline string) (identity.Claims, string, error)
}

// AccessToken is an access token a provider issued for one of Tapas's
// resources (the MCP endpoint), as AccessVerifier read it.
type AccessToken struct {
	// Claims are the person, read as a sign-in reads them, with Issuer the
	// provider's configured issuer.
	Claims identity.Claims
	// Groups is true when the token carried the groups claim; without it
	// Claims.Groups says nothing about the person's groups.
	Groups bool
	// Client is the client the token was issued to (azp, else client_id).
	Client string
	// Scopes are the words of its scope claim.
	Scopes []string
	// Expiry is its exp.
	Expiry time.Time
}

// ErrAccessTokenInvalid is a token AccessVerifier refuses: not one the
// provider signed for the audience, expired, not an access token, or
// without a subject or client. Any other error means it could not be
// checked (the provider is unreachable).
var ErrAccessTokenInvalid = errors.New("access token not valid here")

// AccessVerifier is implemented by providers that check access tokens they
// issued: VerifyAccessToken checks raw for the resource audience. No error
// text carries the token.
type AccessVerifier interface {
	VerifyAccessToken(ctx context.Context, raw, audience string) (AccessToken, error)
}
