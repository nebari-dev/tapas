package gateway_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
)

// A platform that served apps by path (/u/<owner>/<name>/ on the apps host,
// or on the UI host without one) and now serves them on subdomains. It keeps
// urls.appsHost, here the same name as the new apps domain.
var movedURLs = config.URLs{Mode: "subdomain", UIHost: uiHost, AppsHost: appsHost, AppsDomain: appsHost, Scheme: "https"}

// Old path addresses of an app answer a permanent redirect to its new
// address, built from the config alone; anything that is not an app Tapas
// still has gets the not-found answer it got before, never a redirect.
func TestOldPathAddressRedirectsToSubdomain(t *testing.T) {
	alice := apitest.AliceID
	f := newApps(t, movedURLs, "", salesApp(nil), gatewaytest.Workspace("forecast-v2", alice, "Forecast"), gatewaytest.Workspace("old-report", alice, "Old report"))
	gone := f.getWorkspaceIn(alice, "old-report")
	if err := f.db.Apps().MarkDeleted(context.Background(), gatewaytest.Actor, gone.ID); err != nil {
		t.Fatal(err)
	}
	app := "https://" + sales + "." + appsHost

	cases := []struct {
		name, host, path string
		header           http.Header
		want             string // the Location; empty means no redirect and the not-found answer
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

		{name: "host that never served apps", host: "evil.example.net", path: "/u/" + alice + "/sales-app/"},
		{name: "host ending in the apps host", host: "evil" + appsHost, path: "/u/" + alice + "/sales-app/"},
		{name: "unknown owner", host: appsHost, path: "/u/nobody-00000000/sales-app/"},
		{name: "unknown app", host: appsHost, path: "/u/" + alice + "/no-such-app/"},
		{name: "renamed app's old name", host: uiHost, path: "/u/" + alice + "/forecast/"},
		{name: "deleted app", host: appsHost, path: "/u/" + alice + "/old-report/"},
		{name: "owner without an app", host: appsHost, path: "/u/" + alice + "/"},
		{name: "empty owner", host: appsHost, path: "/u//sales-app/"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://x"+tc.path, nil)
			r.Host = tc.host
			for k, v := range tc.header {
				r.Header[k] = v
			}
			w := httptest.NewRecorder()
			f.srv.ServeHTTP(w, r)
			loc := w.Header().Get("Location")
			if tc.want == "" {
				if w.Code != http.StatusNotFound || loc != "" {
					t.Fatalf("got %d to %q, want the not-found answer", w.Code, loc)
				}
				return
			}
			if w.Code != http.StatusPermanentRedirect || loc != tc.want {
				t.Fatalf("got %d to %q, want %d to %q", w.Code, loc, http.StatusPermanentRedirect, tc.want)
			}
		})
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
