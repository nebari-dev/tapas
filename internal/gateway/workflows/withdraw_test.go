package workflows_test

import (
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// The publisher withdraws a workflow: nobody can read or install it after,
// and copies already installed stay their owners' jobs. Nobody else may.
func TestThePublisherWithdrawsAWorkflow(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t)
	id := withInput(t, f, homes)
	alice, bob := f.Session(apitest.AliceID), f.Session(apitest.BobID)
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{}`, bob); w.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	if w := f.Do("DELETE", "/api/workflows/"+id, "", bob); w.Code != http.StatusNotFound {
		t.Fatalf("bob withdraws: %d %s", w.Code, w.Body)
	}
	tok := f.NewToken(alice, `{"name":"cli","scope":"read-write"}`)
	if w := f.Bearer("DELETE", "/api/workflows/"+id, "", tok.Token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("alice's token withdraws: %d %s", w.Code, w.Body)
	}
	if w := f.Do("DELETE", "/api/workflows/"+id, "", alice); w.Code != http.StatusNoContent {
		t.Fatalf("alice withdraws: %d %s", w.Code, w.Body)
	}
	if w := f.Do("GET", "/api/workflows/"+id, "", bob); w.Code != http.StatusNotFound {
		t.Fatalf("read after withdraw: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/workflows/"+id+"/install", `{"displayName":"Again"}`, bob); w.Code != http.StatusNotFound {
		t.Fatalf("install after withdraw: %d %s", w.Code, w.Body)
	}
	kept := 0
	for _, j := range f.Jobs() {
		if j.Owner == apitest.BobID && j.Installed != nil {
			kept++
		}
	}
	if kept != 1 {
		t.Fatalf("bob's copies after withdraw: %d", kept)
	}
	if len(homes.Under(apitest.BobID, "Workflows/sales-report/v1")) == 0 {
		t.Fatal("bob's files went with the withdraw")
	}
}
