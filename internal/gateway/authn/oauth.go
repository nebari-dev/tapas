package authn

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/identity"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// OAuthTokenPrefix starts the id of the token record of an OAuth access
// token (OAuthToken), followed by the client it was issued to. A personal
// token's id never holds a colon, so the two never meet, and the audit's
// via reads token:oauth:<client>.
const OAuthTokenPrefix = "oauth:"

// clientID is what an OAuth client id may be in a token record's id; any
// other is recorded as "other".
var clientID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// OAuthToken is the token record an OAuth access token acts with: never
// stored, owned by person, at scope propose when write (it may propose
// changes, which a person approves in the browser) and read otherwise.
// Everything that reads a token record treats it as a personal token: the
// session-only routes refuse it, its scope is checked on every route, and
// it acts as a member.
func OAuthToken(person, client string, write bool) token.Token {
	if !clientID.MatchString(client) {
		client = "other"
	}
	scope := token.ScopeRead
	if write {
		scope = token.ScopePropose
	}
	// Name is what a plan says proposed it.
	return token.Token{ID: OAuthTokenPrefix + client, Name: "OAuth: " + client, Owner: person, Scope: scope}
}

// OAuthPrincipal is who the person of an access token at, which the
// provider verified, is: the person who signs in as its issuer and subject,
// created as a first sign-in would if they never signed in. The groups are
// the token's when it carries the claim, as fresh as a sign-in's; without
// it they are the last sign-in's, and only while those are not older than
// GroupsMaxAge (ErrSignInAgain otherwise), as for a personal token. The
// provider roles are the last sign-in's. Never an admin's roles.
func (a *Authenticator) OAuthPrincipal(ctx context.Context, at authprovider.AccessToken) (authz.Principal, error) {
	person, err := a.People.BySubject(ctx, at.Claims.Issuer, at.Claims.Subject)
	if errors.Is(err, store.ErrNotFound) {
		person, err = a.People.Ensure(ctx, at.Claims.ForStore())
	}
	if err != nil {
		return authz.Principal{}, err
	}
	p := identity.PrincipalOf(person)
	switch {
	case at.Groups:
		p.Groups = at.Claims.Groups
	case identity.GroupsStale(person, a.now(), a.GroupsMaxAge):
		return authz.Principal{}, ErrSignInAgain
	}
	p.MemberOnly = true
	return p, nil
}

type oauthCallerKey struct{}

type oauthCaller struct {
	p   authz.Principal
	tok token.Token
}

// WithOAuthCaller is ctx carrying the person p of an OAuth access token the
// MCP endpoint verified, with tok their OAuthToken. RequireUser takes it in
// place of the request's own bearer token: only code in this process can
// put it there (each MCP tool's API request), so a request from outside
// with the same access token is refused as any unknown token is.
func WithOAuthCaller(ctx context.Context, p authz.Principal, tok token.Token) context.Context {
	return context.WithValue(ctx, oauthCallerKey{}, oauthCaller{p: p, tok: tok})
}

// oauthRequest serves r as c, with the checks tokenPrincipal makes of a
// personal token: the session-only routes and the scope.
func (a *Authenticator) oauthRequest(ctx context.Context, w http.ResponseWriter, r *http.Request, c oauthCaller, next http.Handler) {
	if code, ok := SessionOnlyRefusal(r.Method, r.URL.Path); ok {
		problem.Write(w, http.StatusForbidden, reasons.Msg(code))
		return
	}
	if !c.tok.Scope.Allows(r.Method, r.URL.Path) {
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope"`)
		problem.Write(w, http.StatusForbidden, reasons.Msg(reasons.MsgTokenReadOnly))
		return
	}
	ctx = context.WithValue(ctx, apiTokenKey{}, c.tok.ID)
	ctx = context.WithValue(ctx, tokenRecordKey{}, c.tok)
	ctx = context.WithValue(ctx, appTokenKey{}, false)
	next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, userKey{}, c.p)))
}
