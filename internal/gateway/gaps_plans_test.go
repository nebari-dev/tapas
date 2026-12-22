package gateway_test

import (
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// reportProposal is a coding agent's report, as POST /api/plans takes it.
const reportProposal = `{"source":"mcp:pi","proposal":{"action":"report-gap","target":"report","params":{` +
	`"kind":"bug","title":"Saving a job fails","happened":"An error toast","expected":"The job is saved","steps":"1. Open a job"}}}`

// A person's agent drafts a report from the chat; nothing is filed until the
// person approves it, and then it is theirs, as if they had sent it.
func TestAnAgentsReportIsFiledOnlyOnceThePersonApprovesIt(t *testing.T) {
	f := gapFixture(t)
	alice := f.LoginAlice()
	tok := f.NewToken(alice, `{"name":"agent","scope":"propose"}`)

	w := f.Bearer("POST", "/api/plans", reportProposal, tok.Token, nil)
	wantCode(t, "agent proposes", w, http.StatusCreated)
	plan := apitest.Decode[struct {
		ID      string `json:"id"`
		Planned struct {
			Summary string `json:"summary"`
		} `json:"planned"`
	}](t, w)
	if plan.Planned.Summary != "Report a bug: Saving a job fails" {
		t.Fatalf("summary %q", plan.Planned.Summary)
	}
	if got := apitest.Decode[[]struct{}](t, f.Do("GET", "/api/gaps", "", alice)); len(got) != 0 {
		t.Fatalf("filed before approval: %d reports", len(got))
	}

	wantCode(t, "alice approves", f.Do("POST", "/api/plans/"+plan.ID+"/approve", "", alice), http.StatusOK)
	got := apitest.Decode[[]struct {
		Kind     string `json:"kind"`
		Title    string `json:"title"`
		Happened string `json:"happened"`
	}](t, f.Do("GET", "/api/gaps", "", alice))
	if len(got) != 1 || got[0].Kind != "bug" || got[0].Title != "Saving a job fails" || got[0].Happened != "An error toast" {
		t.Fatalf("reports %+v", got)
	}
}

// A report missing what its kind needs is refused when the agent proposes
// it, so the person is never asked to approve a report that cannot be filed.
func TestAnAgentsIncompleteReportIsRefusedWhenProposed(t *testing.T) {
	f := gapFixture(t)
	alice := f.LoginAlice()
	tok := f.NewToken(alice, `{"name":"agent","scope":"propose"}`)
	body := `{"source":"mcp:pi","proposal":{"action":"report-gap","target":"report","params":{"kind":"bug","title":"No details"}}}`
	wantCode(t, "incomplete", f.Bearer("POST", "/api/plans", body, tok.Token, nil), http.StatusUnprocessableEntity)
}
