package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

// An agent reports a gap with the MCP tool report_gap: it answers with a plan
// waiting for the person, which the chat shows as a card, and files nothing.
func TestReportGapToolProposesAReportForThePersonToApprove(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{Mcp: true, GapReports: true})
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	mf := &mcpFixture{Fixture: f, url: s.URL, alice: f.LoginAlice()}
	cs := mf.connect(t, f.NewToken(mf.alice, `{"name":"agent","scope":"propose"}`).Token)

	res, text := callTool(t, cs, "report_gap", map[string]any{
		"kind": "feature", "title": "Export reports as PDF", "problem": "People print reports by hand",
	})
	var plan struct{ PlanID, State, Summary string }
	if err := json.Unmarshal([]byte(text), &plan); err != nil || res.IsError || plan.State != "awaiting_approval" || plan.Summary != "Ask for a feature: Export reports as PDF" {
		t.Fatalf("report_gap: %s", text)
	}
	if got := apitest.Decode[[]struct{}](t, f.Do("GET", "/api/gaps", "", mf.alice)); len(got) != 0 {
		t.Fatalf("filed before approval: %d reports", len(got))
	}
	wantCode(t, "alice approves", f.Do("POST", "/api/plans/"+plan.PlanID+"/approve", "", mf.alice), http.StatusOK)
	if got := apitest.Decode[[]struct{ Title string }](t, f.Do("GET", "/api/gaps", "", mf.alice)); len(got) != 1 || got[0].Title != "Export reports as PDF" {
		t.Fatalf("reports %+v", got)
	}
}

// While Report a gap is off, agents are not offered report_gap at all.
func TestReportGapToolIsOfferedOnlyWhenReportsAreOn(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{Mcp: true})
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	mf := &mcpFixture{Fixture: f, url: s.URL, alice: f.LoginAlice()}
	cs := mf.connect(t, f.NewToken(mf.alice, `{"name":"agent","scope":"propose"}`).Token)
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if tl.Name == "report_gap" {
			t.Fatal("report_gap offered while Report a gap is off")
		}
	}
}
