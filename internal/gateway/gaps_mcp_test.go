//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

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
	// The agent reads the text: it says the report waits for the person,
	// so the agent does not tell them it is filed.
	if res.IsError || !strings.HasPrefix(text, "Drafted; waiting for your approval on the card.") {
		t.Fatalf("report_gap text: %s", text)
	}
	var plan struct{ PlanID, State, Summary string }
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, &plan); err != nil || plan.State != "awaiting_approval" || plan.Summary != "Ask for a feature: Export reports as PDF" {
		t.Fatalf("report_gap: %s", b)
	}
	if got := apitest.Decode[[]struct{}](t, f.Do("GET", "/api/gaps", "", mf.alice)); len(got) != 0 {
		t.Fatalf("filed before approval: %d reports", len(got))
	}
	wantCode(t, "alice approves", f.Do("POST", "/api/plans/"+plan.PlanID+"/approve", "", mf.alice), http.StatusOK)
	if got := apitest.Decode[[]struct{ Title string }](t, f.Do("GET", "/api/gaps", "", mf.alice)); len(got) != 1 || got[0].Title != "Export reports as PDF" {
		t.Fatalf("reports %+v", got)
	}
}

// A report missing a field its kind needs is refused with a message that
// names the field, so the agent fixes it in one more call.
func TestReportGapToolRefusalNamesTheMissingField(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{Mcp: true, GapReports: true})
	s := httptest.NewServer(f.Srv)
	t.Cleanup(s.Close)
	mf := &mcpFixture{Fixture: f, url: s.URL, alice: f.LoginAlice()}
	cs := mf.connect(t, f.NewToken(mf.alice, `{"name":"agent","scope":"propose"}`).Token)

	res, text := callTool(t, cs, "report_gap", map[string]any{
		"kind": "bug", "title": "Save button does nothing", "happened": "Clicking Save leaves the page as it was",
	})
	if !res.IsError || !strings.Contains(text, "expected: ") || strings.Contains(text, "happened") {
		t.Fatalf("refusal: %s", text)
	}
	res, text = callTool(t, cs, "report_gap", map[string]any{
		"kind": "bug", "title": "Save button does nothing", "happened": "Clicking Save leaves the page as it was",
		"expected": "The page is saved", "context": "Since Monday",
	})
	if !res.IsError || !strings.Contains(text, "context: ") {
		t.Fatalf("refusal of a feature's field on a bug: %s", text)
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
