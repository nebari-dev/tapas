package gateway_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
)

// newLockFixture is newAgentFixtureWith o, with deploy rights, and two
// templates with the platform's files: static-site, which builds its site,
// and custom, which runs a command in the platform's environment.
func newLockFixture(t *testing.T, o apitest.Options) agentFixture {
	t.Helper()
	f := newAgentFixtureWith(t, true, o)
	site := gatewaytest.Template("static-site", "static")
	site.Spec.FileExtensions, site.Spec.PodFiles = []string{".html"}, true
	site.Spec.Build = &model.TemplateBuild{Image: "example.org/node:1", Command: "npm run build", Output: "dist", ServeDir: "/srv"}
	custom := gatewaytest.Template("custom", "custom")
	custom.Spec.PodFiles, custom.Spec.UserCommand = true, model.UserCommandRequired
	site.Source, custom.Source = "builtin", "builtin"
	for _, tpl := range []*model.Template{site, custom} {
		if _, err := f.Db.Templates().Put(context.Background(), model.Actor{System: model.SystemController}, *tpl, 0); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

const (
	sitePage   = `{"displayName":"Hello page","template":"static-site","file":"projects/hello/index.html"}`
	customPage = `{"displayName":"Hello page","template":"custom","command":"python -m http.server {{.Port}}"}`
)

// Where the platform locks coding agents in, an app an agent makes starts
// in that agent's lock. One that cannot (a built site here) is refused when
// the agent asks for it, created or proposed, and not made and then left
// unable to start. The agent is told why and what to make instead, and
// makes the page on custom.
func TestALockedAgentIsRefusedAnAppThatCannotStartInItsLock(t *testing.T) {
	f := newLockFixture(t, apitest.Options{LockAgents: true})
	apps := f.WorkspaceCount()
	for _, c := range []struct{ what, path, body string }{
		{"create", "/api/workspaces", sitePage},
		{"propose", "/api/plans", createAppPlan("Hello page", `{"template":"static-site","file":"projects/hello/index.html"}`)},
	} {
		w := f.agent("POST", c.path, c.body)
		title := apitest.Decode[apitest.Problem](t, w).Title
		if w.Code != http.StatusForbidden || !strings.Contains(title, `"static-site"`) || !strings.Contains(title, "outside the lock") || !strings.Contains(title, "custom") {
			t.Fatalf("%s: %d %q, want it refused with the template, why, and what to use instead", c.what, w.Code, title)
		}
	}
	if f.WorkspaceCount() != apps {
		t.Fatal("an app was created")
	}
	wantCode(t, "the same page on custom", f.agent("POST", "/api/workspaces", customPage), http.StatusCreated)
}

// The refusal is the lock's: the person makes the same app themselves, and
// where no agent is locked in the agent makes it too.
func TestOnlyALockedAgentIsRefusedABuiltSite(t *testing.T) {
	f := newLockFixture(t, apitest.Options{LockAgents: true})
	wantCode(t, "alice creates it", f.Do("POST", "/api/workspaces", sitePage, f.alice), http.StatusCreated)

	open := newLockFixture(t, apitest.Options{})
	wantCode(t, "an agent that is not locked in creates it", open.agent("POST", "/api/workspaces", sitePage), http.StatusCreated)
}
