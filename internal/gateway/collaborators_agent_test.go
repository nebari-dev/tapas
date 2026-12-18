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
func TestTrustedAgentDoesNotChangeCollaborators(t *testing.T) {
	f := newTrustFixture(t, apitest.Options{Collaboration: true})
	f.trust(f.alice, 8)
	w := f.agent("PUT", "/api/workspaces/plain/collaborators", `{"users":["bob-0000"],"collaboratorsMayMerge":true}`)
	wantCode(t, "trusted agent", w, http.StatusForbidden)
	if !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgAgentBrowserOnly)) {
		t.Fatalf("refused for another reason: %s", w.Body)
	}
}

// Merging deploys code that runs with the app's secrets: no app's token
// merges, not even a coding agent's its owner trusts.
func TestTrustedAgentDoesNotMerge(t *testing.T) {
	f := newTrustFixture(t, apitest.Options{Collaboration: true})
	f.trust(f.alice, 8)
	w := f.agent("POST", "/api/workspaces/plain/changes/any/merge", `{"head":"abc"}`)
	wantCode(t, "trusted agent", w, http.StatusForbidden)
	if !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgAgentBrowserOnly)) {
		t.Fatalf("refused for another reason: %s", w.Body)
	}
}
