package gateway_test

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// The UI may send page views to the configured analytics host and to no
// other, and may not run that host's scripts. Without the config nothing
// changes.
func TestUIMayOnlyConnectToTheAnalyticsHost(t *testing.T) {
	t.Parallel()
	ui := fstest.MapFS{"index.html": {Data: []byte("<html>index</html>")}}
	on := config.AnalyticsCfg{URL: "https://analytics.example.com/", WebsiteID: "e818221e-c910-52c4-8164-7aa8e911e55d"}
	for name, tc := range map[string]struct {
		cfg     config.AnalyticsCfg
		connect string
	}{
		"off": {config.AnalyticsCfg{}, ""},
		"on":  {on, "connect-src 'self' https://analytics.example.com"},
	} {
		f := apitest.New(t, apitest.Options{UI: ui, Analytics: tc.cfg})
		csp := f.Do("GET", "/", "", nil).Header().Get("Content-Security-Policy")
		got := ""
		for _, d := range strings.Split(csp, ";") {
			d = strings.TrimSpace(d)
			if strings.HasPrefix(d, "connect-src") {
				got = d
			} else if strings.Contains(d, "analytics.example.com") {
				t.Errorf("%s: %q allows the analytics host", name, d)
			}
		}
		if got != tc.connect || !strings.Contains(csp, "default-src 'self'") {
			t.Errorf("%s: csp %q, want connect-src %q", name, csp, tc.connect)
		}
	}
}

// The sign-in page counts too, so the answer needs no session.
func TestAnalyticsSettingsAreServedWithoutSignIn(t *testing.T) {
	t.Parallel()
	type view struct{ URL, WebsiteID string }
	id := "e818221e-c910-52c4-8164-7aa8e911e55d"
	for name, tc := range map[string]struct {
		cfg  config.AnalyticsCfg
		want view
	}{
		"off": {config.AnalyticsCfg{}, view{}},
		"on":  {config.AnalyticsCfg{URL: "https://analytics.example.com/", WebsiteID: id}, view{"https://analytics.example.com", id}},
	} {
		f := apitest.New(t, apitest.Options{Analytics: tc.cfg})
		w := f.Do("GET", "/api/analytics", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d %s", name, w.Code, w.Body)
		}
		if got := apitest.Decode[view](t, w); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}
