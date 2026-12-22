package releasecheck

import (
	"strconv"
	"strings"
	"testing"
)

const binaries = "release-binaries.yml"

func binariesRun(id, event, headSHA, status, conclusion string) string {
	return `{"id":` + id + `,"event":"` + event + `","head_sha":"` + headSHA + `","status":"` + status +
		`","conclusion":"` + conclusion + `","html_url":"https://github.example/run/` + id + `"}`
}

func binariesRuns(runs ...string) map[string]string {
	return map[string]string{binaries: `{"total_count":` + strconv.Itoa(len(runs)) + `,"workflow_runs":[` + strings.Join(runs, ",") + `]}`}
}

// The newest run is first, as GitHub lists them.
func TestTheNewestPassingRunAtTheCommitIsChosen(t *testing.T) {
	for _, event := range []string{"push", "workflow_dispatch"} {
		out, calls, err := runScript(t, "binaries-run.sh", binariesRuns(
			binariesRun("30", event, sha, "completed", "success"),
			binariesRun("20", "push", sha, "completed", "success"),
		), sha)
		if err != nil {
			t.Fatalf("%s: refused: %v\n%s", event, err, out)
		}
		if got := lastLine(out); got != "30" {
			t.Errorf("%s: printed %q last, want the run id 30\n%s", event, got, out)
		}
		if want := "repos/org/javo/actions/workflows/" + binaries + "/runs?head_sha=" + sha; !strings.Contains(calls, want) {
			t.Errorf("never asked for %s; calls:\n%s", want, calls)
		}
	}
}

// A failed or cancelled newer run does not hide an older one that passed.
func TestAnOlderPassingRunIsChosenOverANewerFailedOne(t *testing.T) {
	out, _, err := runScript(t, "binaries-run.sh", binariesRuns(
		binariesRun("30", "workflow_dispatch", sha, "completed", "failure"),
		binariesRun("20", "push", sha, "completed", "success"),
	), sha)
	if err != nil || lastLine(out) != "20" {
		t.Fatalf("want run 20, got err=%v\n%s", err, out)
	}
}

// Only runs that built this exact commit from the workflow's own triggers
// count: a pull request's run builds a merge of it, not the commit.
func TestRunsOfOtherCommitsOrEventsAreRefused(t *testing.T) {
	other := "1111111111111111111111111111111111111111"
	cases := map[string]struct {
		runs map[string]string
		want string
	}{
		"none":            {binariesRuns(), "no " + binaries + " run"},
		"pull request":    {binariesRuns(binariesRun("30", "pull_request", sha, "completed", "success")), "no " + binaries + " run"},
		"another commit":  {binariesRuns(binariesRun("30", "push", other, "completed", "success")), "no " + binaries + " run"},
		"failed":          {binariesRuns(binariesRun("30", "push", sha, "completed", "failure")), "did not pass"},
		"still compiling": {binariesRuns(binariesRun("30", "push", sha, "in_progress", "")), "has not finished"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			out, _, err := runScript(t, "binaries-run.sh", c.runs, sha)
			if err == nil || !strings.Contains(out, c.want) {
				t.Fatalf("want a refusal containing %q, got err=%v\n%s", c.want, err, out)
			}
		})
	}
}

func TestBinariesRunRefusesAnythingButAFullCommitSHA(t *testing.T) {
	for _, bad := range []string{"", "main", "0123456", strings.ToUpper(sha)} {
		out, calls, err := runScript(t, "binaries-run.sh", binariesRuns(), bad)
		if err == nil || calls != "" {
			t.Errorf("%q: err=%v calls=%q\n%s", bad, err, calls, out)
		}
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}
