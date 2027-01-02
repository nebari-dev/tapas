package connectors

import (
	"net/textproto"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/reasons"
)

// A connector's shared connections are accounts an admin connects once
// each, for the people in the places it may be used in, next to people's own
// connections: a sign-in at the vendor as anyone's, or a key the service
// gave. Every call through one is still one person's (Caller), checked and
// audited as theirs.

// Connection is the connection a call's bearer came from: the person's own
// (the zero Connection), or one of the connector's shared connections.
type Connection struct {
	// ID is the shared connection's id, which names its account for as long
	// as it is there; "" for the person's own.
	ID string
	// Name is the admin's name for the shared connection, and Account what
	// the service called the account; "" when it did not say.
	Name, Account string
	// Header is the header the bearer is sent in, as its whole value: a
	// shared key's header. "" sends it as Authorization: Bearer.
	Header string
}

// Shared reports whether c is a shared connection.
func (c Connection) Shared() bool { return c.ID != "" }

// Label names c's account to a person: the admin's name and the account.
func (c Connection) Label() string { return AccountLabel(c.Name, c.Account) }

// AccountLabel is a shared connection's name with its account beside it when
// the service named one.
func AccountLabel(name, account string) string {
	if account == "" {
		return name
	}
	return name + " (" + account + ")"
}

// Pick says which connection a call uses. The zero Pick is the one its
// person chose; PickOwn and PickPinned name one, which is used or none is.
type Pick struct {
	pinned bool
	id     string
}

// PickOwn is the person's own connection, whatever they chose.
func PickOwn() Pick { return Pick{pinned: true} }

// PickPinned is the connection with sharedID, or the person's own for "".
func PickPinned(sharedID string) Pick { return Pick{pinned: true, id: sharedID} }

// Pinned is the connection p names ("" the person's own), and false when it
// leaves it to their choice.
func (p Pick) Pinned() (sharedID string, ok bool) { return p.id, p.pinned }

// pinShared comes between the two ids of a pin.
const pinShared = "/shared/"

// PinOf is how an approval names the connector and the connection it is
// for: the connector's id alone for the person's own connection, as before
// there were shared ones, and that id with the shared connection's after it
// for a shared one. A version that does not know shared connections compares
// the whole with the connector's id, finds another connector, and refuses,
// where it would else make the approved call as the person's own account.
func PinOf(connectorID, sharedID string) string {
	if sharedID == "" {
		return connectorID
	}
	return connectorID + pinShared + sharedID
}

// SplitPin is the connector's id and the shared connection's ("" for the
// person's own) in a pin PinOf made.
func SplitPin(pin string) (connectorID, sharedID string) {
	connectorID, sharedID, _ = strings.Cut(pin, pinShared)
	return connectorID, sharedID
}

// Bounds of a shared connection's name, its key and the header it is sent in.
const (
	MaxSharedName = 60
	MaxKey        = 4096
	MaxKeyHeader  = 64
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

// CheckSharedName refuses a shared connection's name that is not one line of
// 1 to MaxSharedName visible characters without a space at either end, as a
// *FieldError on "name": people and agents tell accounts apart by it.
func CheckSharedName(name string) error {
	if n := utf8.RuneCountInString(name); n == 0 || n > MaxSharedName || strings.TrimSpace(name) != name || Visible(name) != name {
		return &FieldError{Field: "name", Code: reasons.MsgConnectorSharedName}
	}
	return nil
}

// Visible is text without the characters a reader cannot see: control,
// format (zero-width, text direction) and line or paragraph separators, and
// what is no text at all.
func Visible(text string) string {
	return strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return -1
		}
		return r
	}, text)
}

// CheckSharedGroups refuses a shared connection's groups as an admin's
// connector groups are refused, as a *FieldError on "groups".
func CheckSharedGroups(groups []string) error {
	if !words(groups, MaxGroups, MaxGroup) {
		return &FieldError{Field: "groups", Code: reasons.MsgConnectorGroupsInvalid}
	}
	return nil
}

// MayUseShared reports whether p, with roles, may use a shared connection of
// conn open to groups: they may use conn itself, and they are
// in one of groups ("*" is every member who may), each as
// authz.ActUseConnector decides. Admin rights grant nothing here. It is
// asked again on every call, with the groups Tapas knows then: those of the
// person's last sign-in, which for a token or a job may be up to
// api.tokens.groupsMaxAge old. Taking a group off the connection, or
// removing it, counts at the next call.
func MayUseShared(p authz.Principal, roles []authz.Role, conn Connector, groups []string) bool {
	use := func(groups []string) bool {
		return authz.Decide(p, roles, authz.ActUseConnector, authz.Object{
			Connector: &authz.ConnectorAsk{Enabled: conn.Enabled, Groups: groups},
		}).Allowed
	}
	return use(conn.AllowedGroups) && use(groups)
}
