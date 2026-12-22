package main

import (
	"strings"
	"testing"
)

func result(scenario string, run int, ok bool, tools, narration int) Result {
	return Result{Scenario: scenario, Run: run, OK: ok, ReplySeconds: 60, Metrics: Metrics{ToolCalls: tools, NarrationWords: narration}}
}

// line is the table row of the summary that starts with the scenario's name.
func line(t *testing.T, md, scenario string) []string {
	t.Helper()
	for l := range strings.SplitSeq(md, "\n") {
		if strings.HasPrefix(l, "| "+scenario+" |") {
			cells := strings.Split(strings.Trim(l, "| "), "|")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			return cells
		}
	}
	t.Fatalf("no row for %s in:\n%s", scenario, md)
	return nil
}

func TestSummaryHasOneRowPerScenarioWithMedians(t *testing.T) {
	t.Parallel()
	r := Report{Label: "main", Results: []Result{
		result("html-page", 1, true, 9, 40),
		result("html-page", 2, false, 21, 80),
		result("html-page", 3, true, 11, 50),
		{Scenario: "container-image", Run: 1, Skipped: "no container template"},
	}}
	r.Results[1].Why = "no app was created"
	md := r.Summary()

	got := line(t, md, "html-page")
	// scenario, passed, reply, ready, model calls, tool calls, ...
	if got[1] != "2/3" || got[5] != "11" || got[10] != "50" {
		t.Errorf("html-page row = %v, want 2/3 passed, median 11 tool calls and 50 words of narration", got)
	}
	if skipped := line(t, md, "container-image"); !strings.Contains(skipped[1], "no container template") {
		t.Errorf("container-image row = %v, want it marked skipped with the reason", skipped)
	}
	if !strings.Contains(md, "2 of 3 runs passed.") {
		t.Errorf("summary does not total the runs:\n%s", md)
	}
	if !strings.Contains(md, "- html-page, run 2: no app was created") {
		t.Errorf("summary does not say why run 2 failed:\n%s", md)
	}
}

// An app that came up only after pi said it was done is counted: that is a
// reply that told the person to open a page that was not there yet.
func TestSummaryCountsAnswersGivenBeforeTheAppRan(t *testing.T) {
	t.Parallel()
	early := result("html-page", 1, true, 5, 0)
	early.ReadySeconds, early.ReadyAtReply = 90, false
	onTime := result("html-page", 2, true, 5, 0)
	onTime.ReadySeconds, onTime.ReadyAtReply = 50, true
	md := Report{Results: []Result{early, onTime}}.Summary()
	if !strings.Contains(md, "In 1 of them pi answered before the work was running.") {
		t.Errorf("summary does not count the early answer:\n%s", md)
	}
}

func TestCompareShowsBeforeAndAfter(t *testing.T) {
	t.Parallel()
	before := Report{Label: "main", Results: []Result{result("html-page", 1, false, 20, 100), result("question", 1, true, 1, 0)}}
	after := Report{Label: "quiet", Results: []Result{result("html-page", 1, true, 8, 10), result("question", 1, true, 1, 0), result("new-one", 1, true, 1, 0)}}
	md := Compare(before, after)

	got := line(t, md, "html-page")
	if got[1] != "0/1 → 1/1" || got[3] != "20 → 8" || got[6] != "100 → 10" {
		t.Errorf("html-page row = %v, want passed 0/1 → 1/1, tool calls 20 → 8, words 100 → 10", got)
	}
	// Unchanged numbers are printed once.
	if same := line(t, md, "question"); same[1] != "1/1" || same[3] != "1" {
		t.Errorf("question row = %v, want unchanged cells without an arrow", same)
	}
	if strings.Contains(md, "new-one") {
		t.Errorf("a scenario only one report ran is compared:\n%s", md)
	}
}
