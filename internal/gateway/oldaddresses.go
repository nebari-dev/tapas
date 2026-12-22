package gateway

import (
	"net/http"
	"net/url"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/ext/exposure"
	"github.com/nebari-dev/javo/internal/naming"
)

// oldAppAddresses sends the path address an app had while urls.mode was path
// (/u/<owner>/<name>/..., on urls.appsHost or on the UI host) to the
// subdomain address of that owner and name, so links and bookmarks made
// before the switch keep working. The new address is built from the path
// alone, as naming.ObjectName builds every app's subdomain, with no lookup:
// an old address of an app that does not exist is redirected too, and is not
// found at its new address exactly as a direct visit would be, so an old
// address says nothing about which apps exist. The host comes from the
// config and a validated DNS label only, never from the request's Host or
// forwarded headers.
type oldAppAddresses struct {
	hosts []string
	exp   exposure.Backend
}

// newOldAppAddresses is nil unless apps are served on subdomains: in path
// mode /u/ is the app itself.
func newOldAppAddresses(urls config.URLs, exp exposure.Backend) *oldAppAddresses {
	if urls.Mode != "subdomain" || exp == nil {
		return nil
	}
	o := &oldAppAddresses{exp: exp}
	for _, h := range []string{urls.UIHost, urls.AppsHost} {
		if h != "" {
			o.hosts = append(o.hosts, h)
		}
	}
	return o
}

// redirect answers r with a permanent redirect and returns true when r is a
// well-formed old address of an app.
func (o *oldAppAddresses) redirect(w http.ResponseWriter, r *http.Request) bool {
	loc, ok := o.target(r)
	if !ok {
		return false
	}
	http.Redirect(w, r, loc, http.StatusPermanentRedirect)
	return true
}

// target is the new address r's old address names: the subdomain of its
// owner and app name, then the rest of the path as the request spelled it
// and the query. It is false when the host never served apps or the owner or
// name is not a DNS label (no dots, slashes, upper case, at most 63
// characters), as no app's is.
func (o *oldAppAddresses) target(r *http.Request) (string, bool) {
	if !o.oldHost(r.Host) {
		return "", false
	}
	rest, ok := strings.CutPrefix(r.URL.EscapedPath(), appsPath)
	if !ok {
		return "", false
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 {
		return "", false
	}
	owner, ok1 := label(parts[0])
	name, ok2 := label(parts[1])
	if !ok1 || !ok2 {
		return "", false
	}
	object := naming.ObjectName(owner, name)
	if len(validation.IsDNS1123Label(object)) > 0 {
		return "", false
	}
	u := o.exp.URLFor(owner, name, object)
	loc := strings.TrimSuffix(u.String(), "/") + "/"
	if len(parts) == 3 {
		loc += parts[2]
	}
	if r.URL.RawQuery != "" {
		loc += "?" + r.URL.RawQuery
	}
	return loc, true
}

// label is the path segment s unescaped, when that is a DNS-1123 label.
func label(s string) (string, bool) {
	v, err := url.PathUnescape(s)
	if err != nil || len(validation.IsDNS1123Label(v)) > 0 {
		return "", false
	}
	return v, true
}

func (o *oldAppAddresses) oldHost(host string) bool {
	for _, h := range o.hosts {
		if strings.EqualFold(host, h) {
			return true
		}
	}
	return false
}
