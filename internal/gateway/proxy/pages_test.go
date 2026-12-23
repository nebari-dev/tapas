package proxy

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/features/exposuresubdomain"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/branding"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

func brandingOf(t *testing.T, c config.BrandingCfg) *branding.Branding {
	t.Helper()
	b, err := branding.Load(c)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func show(ps pages, code reasons.MessageCode, platformAdmin bool) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	ps.show(w, http.StatusForbidden, code, platformAdmin)
	return w
}

// visibleText is the page's text as a person reads it: no tags, no style.
func visibleText(body string) string {
	body = regexp.MustCompile(`(?s)<style>.*?</style>|<title>.*?</title>`).ReplaceAllString(body, " ")
	return html.UnescapeString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(body, " "))
}

// A page in place of an app looks like the web UI: its brand, its heading,
// a card for the text and a primary button, in the UI's sizes, light and
// dark, under a policy that runs no script.
func TestPagesLookLikeTheWebUI(t *testing.T) {
	t.Parallel()
	var c config.BrandingCfg
	c.Name, c.Accent = "Acme Cloud | Hub", "#0a7d55"
	w := show(newPages(brandingOf(t, c), nil), reasons.MsgOwnerOnlyOpens, false)
	body := w.Body.String()
	p := reasons.PageFor(reasons.MsgOwnerOnlyOpens)
	for _, want := range []string{
		"<h1>" + html.EscapeString(p.Title) + "</h1>",
		html.EscapeString(p.What), html.EscapeString(p.Todo),
		`class="card"`, `class="btn primary"`, ">Acme Cloud<",
		"prefers-color-scheme:dark", "font-size:24px;line-height:32px", "height:36px", "--accent:#0a7d55",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<script") || regexp.MustCompile(`\son[a-z]+=`).MatchString(body) {
		t.Errorf("page has script:\n%s", body)
	}
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.HasPrefix(csp, "default-src 'none'") || strings.Contains(csp, "script-src") {
		t.Errorf("CSP %q", csp)
	}
}

// Without branding the page shows the built-in mark and short name, drawn in
// the page itself; it never names the code base.
func TestDefaultPagesShowTheBuiltInMark(t *testing.T) {
	t.Parallel()
	body := show(newPages(branding.Default(), nil), reasons.MsgAppNotFound, false).Body.String()
	if !strings.Contains(body, "<svg") || !strings.Contains(body, ">PowerShift<") {
		t.Errorf("no built-in mark and name:\n%s", body)
	}
	if text := strings.ToLower(visibleText(body)); strings.Contains(text, "tapas") || strings.Contains(text, "javo") {
		t.Errorf("page names the code base: %q", text)
	}
}

// A logo the gateway serves is carried in the page, since an app's host
// cannot load it from the UI's; a logo at a URL loads from its own host.
func TestPagesAllowTheLogosTheyShow(t *testing.T) {
	t.Parallel()
	var c config.BrandingCfg
	logo := filepath.Join(t.TempDir(), "logo.svg")
	if err := os.WriteFile(logo, []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"/>`), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Logo.Light.File = logo
	c.Logo.Dark.URL = "https://cdn.example.com/dark.svg"
	w := show(newPages(brandingOf(t, c), nil), reasons.MsgAppNotFound, false)
	body, csp := html.UnescapeString(w.Body.String()), w.Header().Get("Content-Security-Policy")
	if !strings.Contains(body, `src="data:image/svg+xml;base64,`) || !strings.Contains(body, `src="https://cdn.example.com/dark.svg"`) {
		t.Errorf("logos missing:\n%s", body)
	}
	if !strings.Contains(csp, "img-src 'self' data: https://cdn.example.com;") {
		t.Errorf("CSP %q does not allow the logos", csp)
	}
}

// How to lift a refusal is a platform admin's business: only they get the
// line that points at the admin guide.
func TestOnlyPlatformAdminsGetTheAdminLine(t *testing.T) {
	t.Parallel()
	ps := newPages(branding.Default(), nil)
	doc := reasons.PageFor(reasons.MsgPreviewNeedsAppsHost).AdminDoc
	if body := show(ps, reasons.MsgPreviewNeedsAppsHost, true).Body.String(); !strings.Contains(body, `href="`+doc+`"`) {
		t.Errorf("platform admin has no link to %s:\n%s", doc, body)
	}
	if body := show(ps, reasons.MsgPreviewNeedsAppsHost, false).Body.String(); strings.Contains(body, doc) {
		t.Errorf("someone else sees the admin line:\n%s", body)
	}
}

// On an app's own host a path alone would open on that host: the page's
// button names the web UI's.
func TestNotFoundOnAnAppHostLinksToTheWebUI(t *testing.T) {
	t.Parallel()
	f := setup(t, http.NotFoundHandler())
	urls := config.URLs{Mode: "subdomain", UIHost: "javo.example.com", AppsDomain: "apps.example.com"}
	f.proxy = New(Config{
		Store: f.db, Sessions: f.store, Activity: f.activity, Exposure: exposuresubdomain.New(urls), URLs: urls,
		Revalidator: authn.NewRevalidator(nil, f.store, nil, 0, nil),
		Resolve: func(context.Context, *model.App, *model.Template) (Backend, error) {
			return Backend{}, errors.New("no address")
		},
	})
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = "apps.example.com"
	w := f.do(r)
	if body := w.Body.String(); w.Code != http.StatusNotFound || !strings.Contains(body, `href="https://javo.example.com/apps"`) {
		t.Fatalf("got %d %s", w.Code, body)
	}
}
