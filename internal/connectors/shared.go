package connectors

import (
	"net/textproto"
	"regexp"
	"slices"
	"strings"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/reasons"
)

// A connector's shared connection is one account an admin connects once,
// for the groups that may use it, next to people's own connections: a
// sign-in at the vendor as anyone's, or a key the service gave. Every call
// through it is still one person's (Caller), checked and audited as theirs.

// Bounds of a shared connection's key and the header it is sent in.
const (
	MaxKey       = 4096
	MaxKeyHeader = 64
)

var headerPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,63}$`)

// reservedHeaders are headers a key may never be sent in, canonical: the
// ones that carry sign-in or cookies, or the user a sign-in proxy vouches
// for; name the host, the address or where the request came from; change
// its method or address; belong to the connection between two hops (RFC
// 9110 section 7.6.1); or describe the body the MCP client sends and takes.
var reservedHeaders = []string{
	"Authorization", "Proxy-Authorization", "Proxy-Authenticate", "Www-Authenticate", "Cookie", "Set-Cookie",
	"Remote-User", "X-Remote-User", "X-Webauth-User", "X-Authenticated-User",
	"Host", "X-Host", "X-Original-Host", "Forwarded", "Via", "X-Real-Ip", "X-Client-Ip", "True-Client-Ip", "Cf-Connecting-Ip",
	"Origin", "Referer", "Max-Forwards",
	"X-Http-Method", "X-Http-Method-Override", "X-Method-Override", "X-Original-Url", "X-Rewrite-Url",
	"Connection", "Keep-Alive", "Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "Http2-Settings",
	"Content-Length", "Content-Type", "Content-Encoding", "Content-Range", "Accept", "Accept-Encoding", "Expect", "Range", "Last-Event-Id",
}

// reservedPrefixes start the names of headers a key may never be sent in:
// the MCP protocol's own, proxies', forwarding's, the browser's, and those
// sign-in proxies name the user in.
var reservedPrefixes = []string{"Mcp-", "Proxy-", "X-Forwarded-", "Sec-", "X-Auth-Request-", "X-Ms-Client-Principal"}

// CheckKeyHeader refuses a header a shared connection's key may not be sent
// in, as a *FieldError on "header": one that is not a plain name of up to
// MaxKeyHeader letters, digits and dashes, or one that carries sign-in,
// names the host, or belongs to the connection or to MCP itself. "" sends
// the key as a bearer token (Authorization: Bearer).
func CheckKeyHeader(name string) error {
	if name == "" {
		return nil
	}
	bad := &FieldError{Field: "header", Code: reasons.MsgConnectorKeyHeaderNotAllowed}
	if !headerPattern.MatchString(name) {
		return bad
	}
	c := textproto.CanonicalMIMEHeaderKey(name)
	if slices.Contains(reservedHeaders, c) || slices.ContainsFunc(reservedPrefixes, func(p string) bool { return strings.HasPrefix(c, p) }) {
		return bad
	}
	return nil
}

// CheckKey refuses a key that is not one line of 1 to MaxKey printable
// ASCII characters without a space at either end, as a *FieldError on
// "key": nothing in it may end the header it is sent in.
func CheckKey(key string) error {
	bad := &FieldError{Field: "key", Code: reasons.MsgConnectorKeyInvalid}
	if key == "" || len(key) > MaxKey || strings.TrimSpace(key) != key {
		return bad
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] > 0x7e {
			return bad
		}
	}
	return nil
}

// CheckSharedGroups refuses a shared connection's groups as an admin's
// connector groups are refused, as a *FieldError on "groups".
func CheckSharedGroups(groups []string) error {
	if !words(groups, MaxGroups, MaxGroup) {
		return &FieldError{Field: "groups", Code: reasons.MsgConnectorGroupsInvalid}
	}
	return nil
}

// MayUseShared reports whether p, with roles, may use conn's shared
// connection, shared with groups: they may use conn itself, and they are
// in one of groups ("*" is every member who may), each as
// authz.ActUseConnector decides. Admin rights grant nothing here. It is
// asked again on every call, so leaving a group ends access at the next.
func MayUseShared(p authz.Principal, roles []authz.Role, conn Connector, groups []string) bool {
	use := func(groups []string) bool {
		return authz.Decide(p, roles, authz.ActUseConnector, authz.Object{
			Connector: &authz.ConnectorAsk{Enabled: conn.Enabled, Groups: groups},
		}).Allowed
	}
	return use(conn.AllowedGroups) && use(groups)
}
