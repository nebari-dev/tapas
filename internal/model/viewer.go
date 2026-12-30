package model

import (
	"net/http"
	"strings"
)

// ViewerHeaderPrefix starts the name of every request header the gateway
// sets to tell an app who is viewing it (X-Tapas-User and the rest). Only the
// gateway sets them: whatever a client or a template sends under the prefix
// is dropped, so an app can trust them.
const ViewerHeaderPrefix = "X-Tapas-"

// IsViewerHeader is true for a header name under ViewerHeaderPrefix in any
// case, also with "_" for "-": servers that read headers CGI-style (WSGI,
// Rack, PHP) see X_Tapas_User as X-Tapas-User.
func IsViewerHeader(name string) bool {
	n := strings.ReplaceAll(name, "_", "-")
	return len(n) >= len(ViewerHeaderPrefix) && strings.EqualFold(n[:len(ViewerHeaderPrefix)], ViewerHeaderPrefix)
}

// SetViewerHeaders sets on h the headers that tell an app who is viewing it
// or calling it: X-Tapas-Id is the person's stable, unique name (the owner
// value on apps); X-Tapas-User, -Email and -Name are the provider's
// username, email and display name, for display; X-Tapas-Groups lists the
// groups, comma separated. Every value is percent-encoded UTF-8
// (ViewerValue), so a comma in a group or a non-ASCII name arrives intact.
// Whoever calls it drops every header under ViewerHeaderPrefix first.
func SetViewerHeaders(h http.Header, id, user, email, name string, groups []string) {
	enc := make([]string, len(groups))
	for i, g := range groups {
		enc[i] = ViewerValue(g)
	}
	h.Set(ViewerHeaderPrefix+"Id", ViewerValue(id))
	h.Set(ViewerHeaderPrefix+"User", ViewerValue(user))
	h.Set(ViewerHeaderPrefix+"Email", ViewerValue(email))
	h.Set(ViewerHeaderPrefix+"Name", ViewerValue(name))
	h.Set(ViewerHeaderPrefix+"Groups", strings.Join(enc, ","))
}

// ViewerValue percent-encodes the bytes of s that a header value cannot
// carry as they are (controls, non-ASCII), and "%" and ",": any standard
// percent-decoder (decodeURIComponent, urllib.parse.unquote) gives s back,
// and printable ASCII other than those two reads unchanged.
func ViewerValue(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c >= 0x7f || c == '%' || c == ',' {
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0xf])
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}
