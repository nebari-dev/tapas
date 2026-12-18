package gateway_test

import (
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// The owner's coding agent, which pushed an app's folder to a repository,
// moves the app there itself while the app holds no credentials; it never
// gives the app a repository token, and never moves an app that holds a
// secret or another person's app.
func TestAgentMovesItsOwnersAppToARepository(t *testing.T) {
	f := newAgentFixture(t, true)
	body := `{"url":"https://github.com/example-org/plain","file":"app.py"}`
	wantCode(t, "plain app", f.agent("PUT", "/api/workspaces/plain/source", body), http.StatusOK)
	if app := f.GetWorkspace(apitest.LocalAlice(), "plain"); app.Source == nil || app.MadeBy != "pi" {
		t.Fatalf("stored source %+v made by %q", app.Source, app.MadeBy)
	}
	wantCode(t, "app holding a secret", f.agent("PUT", "/api/workspaces/keyed/source", body), http.StatusForbidden)
	wantCode(t, "with a token", f.agent("PUT", "/api/workspaces/keyed/source", `{"url":"https://github.com/example-org/plain","file":"app.py","tokenSecret":"API_KEY"}`), http.StatusForbidden)
	wantCode(t, "bob's app", f.agent("PUT", "/api/workspaces/bobs/source?owner=bob-0000", body), http.StatusNotFound)
}
