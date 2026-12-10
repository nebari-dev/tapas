package connectors

import (
	"errors"
	"fmt"
	"strings"
)

// Errors of connecting an account to a connector.
var (
	// ErrSignInExpired is a sign-in that cannot be finished: its state is
	// unknown, used, expired, someone else's, or the connector changed
	// since it started.
	ErrSignInExpired = errors.New("connectors: the sign-in expired, was already used, or is not yours")
	// ErrNeedsClient is a connector with no OAuth client, whose
	// authorization server does not let Tapas register one.
	ErrNeedsClient = errors.New("connectors: the connector needs an OAuth client")
	// ErrServerMoved is a connector whose MCP server now names another
	// authorization server than the one it was pinned to: an admin must save
	// it again before anyone connects.
	ErrServerMoved = errors.New("connectors: the MCP server names another authorization server; an admin must save the connector again")
)

// Why a connection cannot be used now, beyond there being none. Each wraps
// ErrNotConnected, so callers that only tell connected from not still do.
var (
	// ErrClientChanged is a connection the vendor refuses because it was
	// made with an OAuth client it no longer accepts (invalid_client or
	// unauthorized_client on a refresh): the person must connect again.
	ErrClientChanged = fmt.Errorf("%w: the connection was made with OAuth client settings the service no longer accepts", ErrNotConnected)
	// ErrConnectorClient is a connection that cannot work because the
	// vendor refuses the connector's own OAuth client
	// (Connector.ClientRejectedAt): an admin must fix the connector.
	ErrConnectorClient = fmt.Errorf("%w: the service refuses the connector's OAuth client; an admin must re-enter its client id and secret", ErrNotConnected)
)

// ErrUnavailable is a connection that may work again on its own: the
// vendor did not answer its refresh, or answered a server error or another
// refusal that is not about the grant or the client. It does not wrap
// ErrNotConnected.
var ErrUnavailable = errors.New("connectors: the service's authorization server did not accept the refresh for now")

// OAuthError is a refusal from a connector's authorization server, or a
// failure reaching it, by an OAuth error code only (such as invalid_grant).
// Nothing else the server sent is kept, so it is safe to show and log.
type OAuthError struct{ Code string }

func (e *OAuthError) Error() string { return "connectors: the authorization server answered " + e.Code }

// Codes of an OAuthError Tapas gives itself.
const (
	// CodeUnreachable: the server could not be reached or gave no usable
	// answer.
	CodeUnreachable = "server_unreachable"
	// CodeDiscovery: the server's metadata could not be found or is not
	// acceptable.
	CodeDiscovery = "metadata_not_found"
	// CodeNoPKCE: the server does not advertise PKCE with S256.
	CodeNoPKCE = "pkce_s256_not_supported"
	// CodeIssuer: the answer named another issuer (RFC 9207).
	CodeIssuer = "issuer_mismatch"
	// CodeRedirect: the answer came back on another connector's callback
	// page than the one the sign-in was started for.
	CodeRedirect = "redirect_mismatch"
)

// NewOAuthError is the OAuthError for code as a server sent it: kept when
// it is a short word of lowercase letters and underscores, as the codes
// RFC 6749 defines are, and "server_error" otherwise.
func NewOAuthError(code string) *OAuthError {
	if code == "" || len(code) > 64 || strings.ContainsFunc(code, func(r rune) bool { return (r < 'a' || r > 'z') && r != '_' }) {
		code = "server_error"
	}
	return &OAuthError{Code: code}
}

// IsInvalidGrant reports whether err is the server refusing a grant for
// good (the person must connect again).
func IsInvalidGrant(err error) bool {
	var oe *OAuthError
	return errors.As(err, &oe) && oe.Code == "invalid_grant"
}

// IsClientRejected reports whether err is the server refusing the OAuth
// client itself (invalid_client or unauthorized_client): its id or secret,
// or what it may do, rather than the person's grant.
func IsClientRejected(err error) bool {
	var oe *OAuthError
	return errors.As(err, &oe) && (oe.Code == "invalid_client" || oe.Code == "unauthorized_client")
}
