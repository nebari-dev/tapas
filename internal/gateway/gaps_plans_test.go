package gateway_test

import (
	"context"
	"net/http"
	"testing"
	"time"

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

// The team that works on reports lists every report, newest first, with who
// sent it; nobody else can, and each such list is recorded.
func TestReviewersListEveryReport(t *testing.T) {
	at := time.Now()
	f := apitest.New(t, apitest.Options{GapReports: true, GapReviewers: []string{gapReviewers}, Now: func() time.Time {
		at = at.Add(time.Second)
		return at
	}})
	alice := f.LoginAlice()
	wantCode(t, "alice reports", f.Do("POST", "/api/gaps", bugReport, alice), http.StatusCreated)
	bob := f.Session("bob-0000", "other")
	wantCode(t, "bob reports", f.Do("POST", "/api/gaps", `{"kind":"feature","title":"Export as PDF","problem":"Printing by hand"}`, bob), http.StatusCreated)

	carol := f.Session("carol-0000", gapReviewers)
	w := f.Do("GET", "/api/gaps?all=true", "", carol)
	wantCode(t, "reviewer lists all", w, http.StatusOK)
	got := apitest.Decode[[]struct {
		Title    string `json:"title"`
		Reporter struct {
			Username string `json:"username"`
		} `json:"reporter"`
	}](t, w)
	if len(got) != 2 || got[0].Title != "Export as PDF" || got[0].Reporter.Username != "bob-0000" || got[1].Reporter.Username != "alice" {
		t.Fatalf("all reports %+v", got)
	}
	wantCode(t, "a reporter cannot list all", f.Do("GET", "/api/gaps?all=true", "", bob), http.StatusForbidden)
	for c, who := range map[*http.Cookie]bool{carol: true, bob: false} {
		if st := apitest.Decode[struct{ Reviewer bool }](t, f.Do("GET", "/api/gaps/status", "", c)); st.Reviewer != who {
			t.Fatalf("status reviewer = %v, want %v", st.Reviewer, who)
		}
	}

	evs, err := f.Db.Audit().List(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	listed := 0
	for _, e := range evs {
		if e.Action == "gap_report.list_all" && e.Actor == "carol-0000" {
			listed++
		}
	}
	if listed != 1 {
		t.Fatalf("gap_report.list_all recorded %d times", listed)
	}
}
