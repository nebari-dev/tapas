package gateway_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/naming"
)

// A platform that served apps by path (/u/<owner>/<name>/ on the apps host,
// or on the UI host without one) and now serves them on subdomains. It keeps
// urls.appsHost, here the same name as the new apps domain.
var movedURLs = config.URLs{Mode: "subdomain", UIHost: uiHost, AppsHost: appsHost, AppsDomain: appsHost, Scheme: "https"}

// oldGet asks f's gateway for path on host, as a browser would.
func oldGet(f *appsFixture, host, path string, header http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "http://x"+path, nil)
	r.Host = host
	for k, v := range header {
		r.Header[k] = v
	}
	w := httptest.NewRecorder()
	f.srv.ServeHTTP(w, r)
	return w
}

// Every well-formed old path address answers a permanent redirect to the
// subdomain address built from its owner and app name alone, whether or not
// the app exists, so the old address tells nobody which apps exist. The new
// address is built from the config, never from the request's headers.
func TestOldPathAddressRedirectsToSubdomain(t *testing.T) {
	alice := apitest.AliceID
	f := newApps(t, movedURLs, "", salesApp(nil))
	app := "https://" + sales + "." + appsHost
	missing := "https://" + naming.ObjectName(alice, "no-such-app") + "." + appsHost

	cases := []struct {
		name, host, path string
		header           http.Header
		want             string
	}{
		{name: "app root", host: appsHost, path: "/u/" + alice + "/sales-app/", want: app + "/"},
		{name: "no trailing slash", host: appsHost, path: "/u/" + alice + "/sales-app", want: app + "/"},
		{name: "deeper path keeps its trailing slash", host: appsHost, path: "/u/" + alice + "/sales-app/reports/q1/", want: app + "/reports/q1/"},
		{name: "query string", host: appsHost, path: "/u/" + alice + "/sales-app/page?x=1&y=a%20b&z=%26", want: app + "/page?x=1&y=a%20b&z=%26"},
		{name: "query on the app root", host: appsHost, path: "/u/" + alice + "/sales-app?tab=2", want: app + "/?tab=2"},
		{name: "encoded path stays encoded", host: appsHost, path: "/u/" + alice + "/sales-app/files/a%2Fb%20c%3F.csv", want: app + "/files/a%2Fb%20c%3F.csv"},
		{name: "encoded app name", host: appsHost, path: "/u/" + alice + "/sales%2Dapp/x", want: app + "/x"},
		{name: "double slash stays on the app's host", host: appsHost, path: "/u/" + alice + "/sales-app//evil.example.net/x", want: app + "//evil.example.net/x"},
		{name: "on the UI host", host: uiHost, path: "/u/" + alice + "/sales-app/a?b=c", want: app + "/a?b=c"},
		{name: "host name in another case", host: "APPS.Example.com", path: "/u/" + alice + "/sales-app/", want: app + "/"},
		{name: "forwarded host is not used", host: appsHost, path: "/u/" + alice + "/sales-app/",
			header: http.Header{"X-Forwarded-Host": {"evil.example.net"}, "X-Forwarded-Proto": {"http"}}, want: app + "/"},
		{name: "app that does not exist", host: appsHost, path: "/u/" + alice + "/no-such-app/x?y=1", want: missing + "/x?y=1"},
		{name: "owner that does not exist", host: appsHost, path: "/u/bob-00000000/sales-app/",
			want: "https://" + naming.ObjectName("bob-00000000", "sales-app") + "." + appsHost + "/"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := oldGet(f, tc.host, tc.path, tc.header)
			if loc := w.Header().Get("Location"); w.Code != http.StatusPermanentRedirect || loc != tc.want {
				t.Fatalf("got %d to %q, want %d to %q", w.Code, loc, http.StatusPermanentRedirect, tc.want)
			}
		})
	}
}

// Only a well-formed old address on a host that served apps is redirected.
// An owner or app segment that cannot be part of an app's DNS label, and any
// other host, get the usual not-found answer.
func TestMalformedOldPathAddressIsNotFound(t *testing.T) {
	alice := apitest.AliceID
	f := newApps(t, movedURLs, "", salesApp(nil))
	cases := map[string]struct{ host, path string }{
		"host that never served apps":  {"evil.example.net", "/u/" + alice + "/sales-app/"},
		"host ending in the apps host": {"evil" + appsHost, "/u/" + alice + "/sales-app/"},
		"owner without an app":         {appsHost, "/u/" + alice + "/"},
		"owner alone":                  {appsHost, "/u/" + alice},
		"empty owner":                  {appsHost, "/u//sales-app/"},
		"dot in the owner":             {appsHost, "/u/evil.example.net/sales-app/"},
		"encoded dot in the app":       {appsHost, "/u/" + alice + "/evil%2Eexample.net/"},
		"encoded slash in the app":     {appsHost, "/u/" + alice + "/a%2Fb/"},
		"upper case":                   {appsHost, "/u/" + alice + "/Sales-App/"},
		"leading hyphen":               {appsHost, "/u/" + alice + "/-sales/"},
		"app name too long":            {appsHost, "/u/" + alice + "/" + strings.Repeat("a", 64) + "/"},
		"port in the app":              {appsHost, "/u/" + alice + "/sales:443/"},
		"space":                        {appsHost, "/u/" + alice + "/sales%20app/"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			w := oldGet(f, tc.host, tc.path, nil)
			if loc := w.Header().Get("Location"); w.Code != http.StatusNotFound || loc != "" {
				t.Fatalf("got %d to %q, want the not-found answer", w.Code, loc)
			}
		})
	}
}

// Someone trying old addresses learns nothing about which apps exist: an
// app that exists and one that does not give the same kind of answer from
// the old address, and again at the new one, as a direct visit would.
func TestOldAddressOfMissingAppAnswersLikeAnExistingOne(t *testing.T) {
	alice := apitest.AliceID
	f := newApps(t, movedURLs, "", salesApp(nil))
	follow := func(path string) (int, int) {
		old := oldGet(f, appsHost, path, nil)
		loc := old.Header().Get("Location")
		w := f.serve(f.srv, http.MethodGet, loc)
		if strings.Contains(w.Body.String(), "hello app") {
			t.Fatalf("%s: the app answered an anonymous visitor", path)
		}
		return old.Code, w.Code
	}
	existsOld, existsNew := follow("/u/" + alice + "/sales-app/")
	missingOld, missingNew := follow("/u/" + alice + "/no-such-app/")
	if existsOld != missingOld || existsNew != missingNew {
		t.Fatalf("existing app: %d then %d; missing app: %d then %d; want the same", existsOld, existsNew, missingOld, missingNew)
	}
}

// While apps are still served by path, /u/ is the app itself, not a redirect.
func TestPathModeServesAppsWithoutRedirect(t *testing.T) {
	f := newApps(t, pathURLs, "", salesApp(nil))
	w := f.serve(f.srv, http.MethodGet, "https://"+appsHost+"/u/"+apitest.AliceID+"/sales-app/")
	if w.Code == http.StatusPermanentRedirect {
		t.Fatalf("got a redirect to %q in path mode", w.Header().Get("Location"))
	}
}
