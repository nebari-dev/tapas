package gateway

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/ext/exposure"
	"github.com/nebari-dev/javo/internal/store"
)

// oldAppAddresses sends the path address an app had while urls.mode was path
// (/u/<owner>/<name>/..., on urls.appsHost or on the UI host) to the app's
// subdomain address, so links and bookmarks made before the switch keep
// working. The new address is built from the config and the app's row alone,
// never from the request's Host or forwarded headers; an address that is not
// an app Tapas still has is left to the gateway's usual not-found answer.
type oldAppAddresses struct {
	hosts []string
	apps  *store.Apps
	exp   exposure.Backend
}

// newOldAppAddresses is nil unless apps are served on subdomains: in path
// mode /u/ is the app itself.
func newOldAppAddresses(urls config.URLs, db *store.Store, exp exposure.Backend) *oldAppAddresses {
	if urls.Mode != "subdomain" || exp == nil {
		return nil
	}
	o := &oldAppAddresses{apps: db.Apps(), exp: exp}
	for _, h := range []string{urls.UIHost, urls.AppsHost} {
		if h != "" {
			o.hosts = append(o.hosts, h)
		}
	}
	return o
}

// redirect answers r with a permanent redirect and returns true when r is an
// old address of an app that exists.
func (o *oldAppAddresses) redirect(w http.ResponseWriter, r *http.Request) bool {
	loc, ok := o.target(r)
	if !ok {
		return false
	}
	http.Redirect(w, r, loc, http.StatusPermanentRedirect)
	return true
}

// target is the new address of the app r's old address names: its subdomain,
// then the rest of the path as the request spelled it and the query.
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
	owner, err1 := url.PathUnescape(parts[0])
	name, err2 := url.PathUnescape(parts[1])
	if err1 != nil || err2 != nil || owner == "" || name == "" {
		return "", false
	}
	app, err := o.apps.GetByOwnerName(r.Context(), owner, name)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			slog.Error("look up the app of an old address", "owner", owner, "app", name, "err", err)
		}
		return "", false
	}
	if !app.DeletedAt.IsZero() {
		return "", false
	}
	u := o.exp.URLFor(app.Owner, app.Name, app.ObjectName())
	loc := strings.TrimSuffix(u.String(), "/") + "/"
	if len(parts) == 3 {
		loc += parts[2]
	}
	if r.URL.RawQuery != "" {
		loc += "?" + r.URL.RawQuery
	}
	return loc, true
}

func (o *oldAppAddresses) oldHost(host string) bool {
	for _, h := range o.hosts {
		if strings.EqualFold(host, h) {
			return true
		}
	}
	return false
}
