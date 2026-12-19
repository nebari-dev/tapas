package gateway_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/reasons"
)

// Even a coding agent its owner trusts to act without asking never changes
// who collaborates on an app: that lets people into the app, which is the
// owner's choice in person.
func TestTrustedAgentDoesNotChangeEditors(t *testing.T) {
	f := newTrustFixture(t, apitest.Options{Editing: true})
	f.trust(f.alice, 8)
	w := f.agent("PUT", "/api/workspaces/plain/editors", `{"users":["bob-0000"],"editorsCanPublish":true}`)
	wantCode(t, "trusted agent", w, http.StatusForbidden)
	if !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgAgentBrowserOnly)) {
		t.Fatalf("refused for another reason: %s", w.Body)
	}
}

// What goes live is a person's decision: no app's token publishes a draft
// or brings back a version, not even a coding agent its owner trusts.
func TestTrustedAgentDoesNotPublish(t *testing.T) {
	f := newTrustFixture(t, apitest.Options{Editing: true})
	f.trust(f.alice, 8)
	for _, path := range []string{"/api/workspaces/plain/drafts/bob-0000/x/publish", "/api/workspaces/plain/versions/v1/restore"} {
		w := f.agent("POST", path, `{"head":"abc"}`)
		wantCode(t, path, w, http.StatusForbidden)
		if !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgAgentBrowserOnly)) {
			t.Fatalf("%s refused for another reason: %s", path, w.Body)
		}
	}
}
