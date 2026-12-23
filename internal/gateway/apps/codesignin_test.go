package apps_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apps"
)

// Git shows the sign-in prompt to the person cloning: it names the install
// as it brands itself, with a quote in the name escaped so the header holds.
func TestCodeSignInAsksUnderTheBrandsName(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"Acme Lab":     `Basic realm="Acme Lab"`,
		`Acme "Lab" \`: `Basic realm="Acme \"Lab\" \\"`,
	} {
		h := apps.CodeSignIn(name, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("let in without a token") }))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/code/alice/report.git/info/refs", nil))
		if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != want {
			t.Errorf("%s: %d %q, want %q", name, w.Code, w.Header().Get("WWW-Authenticate"), want)
		}
		if body := w.Body.String(); !strings.Contains(body, name+" API token") || strings.Contains(body, "Tapas") {
			t.Errorf("%s: body %q", name, body)
		}
	}
}
