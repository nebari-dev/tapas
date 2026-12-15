package workflows_test

import (
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/reasons"
)

// The publisher withdraws a workflow in the browser: nobody can read or
// install it any more, and copies already installed stay their owners'.
// Nobody else may, and no token may.
func TestPublisherWithdrawsAWorkflow(t *testing.T) {
	t.Parallel()
	f, _, id := published(t)
	got := install(t, f, id)
	path := "/api/workflows/" + id
	if w := f.Do("DELETE", path, "", f.Session(apitest.BobID)); w.Code != http.StatusNotFound {
		t.Fatalf("bob withdraws: %d %s", w.Code, w.Body)
	}
	tok := f.NewToken(f.Session(apitest.AliceID), `{"name":"cli","scope":"read-write"}`)
	w := f.Bearer("DELETE", path, "", tok.Token, nil)
	if w.Code != http.StatusForbidden || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgWorkflowSessionOnly) {
		t.Fatalf("alice's token: %d %s", w.Code, w.Body)
	}
	if w := f.Do("DELETE", path, "", f.Session(apitest.AliceID)); w.Code != http.StatusNoContent {
		t.Fatalf("alice withdraws: %d %s", w.Code, w.Body)
	}
	for _, p := range []string{path, path + "/versions/1"} {
		if w := f.Do("GET", p, "", f.Session(apitest.BobID)); w.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d %s", p, w.Code, w.Body)
		}
	}
	if job, err := f.Db.Jobs().GetByOwnerName(t.Context(), apitest.BobID, got.Name); err != nil || !job.DeletedAt.IsZero() {
		t.Fatalf("bob's copy after the withdrawal: %+v, %v", job, err)
	}
}

// A platform admin may withdraw anyone's workflow, in the browser.
func TestAdminWithdrawsAWorkflow(t *testing.T) {
	t.Parallel()
	f, _, id := published(t)
	if w := f.Do("DELETE", "/api/workflows/"+id, "", f.Session(apitest.BobID, "javo-admins")); w.Code != http.StatusNoContent {
		t.Fatalf("admin withdraws: %d %s", w.Code, w.Body)
	}
}
