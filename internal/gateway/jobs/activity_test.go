package jobs_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	apitypes "k8s.io/apimachinery/pkg/types"

	"github.com/nebari-dev/javo/internal/executor/kube"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	jobsapi "github.com/nebari-dev/javo/internal/gateway/jobs"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/pixienv"
)

// pressed is when alice pressed Run now on the Morning PR summary.
var pressed = time.Date(2026, 12, 14, 7, 0, 0, 0, time.UTC)

func sec(s int) metav1.Time { return metav1.NewTime(pressed.Add(time.Duration(s) * time.Second)) }

// morningPRSummary is a run of a script that alice started by hand: Tapas
// started it 2s later, it waited 19s for a machine with enough memory,
// downloaded its image, installed its packages for 1m 17s and ran for 46s,
// 2m 43s in all.
func morningPRSummary(outcome string) gatewaytest.WithRuns {
	job := apitest.JobObj(apitest.AliceID, "morning-pr-summary")
	job.Spec.DisplayName, job.Spec.Engine, job.Spec.Source = "Morning PR summary", "command", model.JobSource{}
	job.Spec.Command = []string{"python", "samples/chat/pr-summary/run.py"}
	run := model.Run{Handle: "morning-pr-summary-7", Trigger: "manual", RequestedAt: pressed, StartTime: sec(2).Time, Outcome: outcome}
	if outcome == model.RunOutcomeSucceeded {
		run.FinishTime = sec(163).Time
	}
	return gatewaytest.WithRuns{Job: job, Runs: []model.Run{run}}
}

// addMorningPod puts the run's pod and the cluster's events about it in the
// fake cluster; running leaves the command going.
func addMorningPod(t *testing.T, f *apitest.Fixture, running bool) {
	t.Helper()
	app := corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{StartedAt: sec(117), FinishedAt: sec(163), Reason: "Completed"}}
	if running {
		app = corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: sec(117)}}
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "morning-pr-summary-7-x2f9", Namespace: gatewaytest.Namespace, UID: "pod-1", CreationTimestamp: sec(2),
			Labels: map[string]string{kube.LabelJobName: "morning-pr-summary-7", model.LabelOwner: apitest.AliceID}},
		Status: corev1.PodStatus{
			Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: sec(21)}},
			InitContainerStatuses: []corev1.ContainerStatus{
				{Name: "runner-install", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{StartedAt: sec(35), FinishedAt: sec(37)}}},
				{Name: pixienv.InstallContainer, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{StartedAt: sec(38), FinishedAt: sec(115)}}},
			},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: app}},
		},
	}
	f.AddRunPod(apitest.AliceID, "morning-pr-summary", pod)
	for i, e := range []struct {
		reason, typ, container, msg string
		at                          int
	}{
		{"FailedScheduling", corev1.EventTypeWarning, "", "0/3 nodes are available: 3 Insufficient memory.", 3},
		{"Pulling", corev1.EventTypeNormal, "app", `Pulling image "ghcr.io/example/jobs-python:1.4"`, 22},
		{"Pulled", corev1.EventTypeNormal, "app", `Successfully pulled image "ghcr.io/example/jobs-python:1.4" in 12.3s (12.3s including waiting). Image size: 412345678 bytes.`, 34},
	} {
		ref := corev1.ObjectReference{Kind: "Pod", Name: pod.Name, Namespace: pod.Namespace, UID: pod.UID}
		if e.container != "" {
			ref.FieldPath = "spec.containers{" + e.container + "}"
		}
		ev := &corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: fmt.Sprintf("%s.%d", pod.Name, i), Namespace: pod.Namespace, UID: apitypes.UID(fmt.Sprint("ev-", i))},
			InvolvedObject: ref, Reason: e.reason, Type: e.typ, Message: e.msg, FirstTimestamp: sec(e.at), LastTimestamp: sec(e.at), Count: 1,
		}
		if err := f.Client.Create(context.Background(), ev); err != nil {
			t.Fatal(err)
		}
	}
}

// told is each step as one line: its stage, its seconds after pressed, and
// its words.
func told(steps []jobsapi.RunStep) string {
	var b strings.Builder
	for _, s := range steps {
		until := "-"
		if s.Until != nil {
			until = fmt.Sprint(s.Until.Sub(pressed).Seconds())
		}
		fmt.Fprintf(&b, "%s %v..%s %s\n", s.Stage, s.At.Sub(pressed).Seconds(), until, s.Text)
	}
	return b.String()
}

func TestActivitySaysWhereTheRunsTimeWent(t *testing.T) {
	t.Parallel()
	f := apitest.JobFixture(t, apitest.Options{}, morningPRSummary(model.RunOutcomeSucceeded))
	addMorningPod(t, f, false)
	run := f.RunsOf(apitest.AliceID, "morning-pr-summary")[0]

	w := f.Do("GET", "/api/jobs/morning-pr-summary/runs/"+run.ID+"/activity", "", f.Session(apitest.AliceID))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	got := apitest.Decode[jobsapi.RunActivity](t, w)
	want := `queued 0..2 You asked for this run
starting 2..- Tapas started the run
waiting 3..21 Waiting for a machine with enough memory
starting 21..- Placed on a machine
pulling 22..34 Downloaded the image ghcr.io/example/jobs-python:1.4 in 12.3s
starting 35..37 Prepared the run
installing 38..115 Installed the packages
running 117..163 Ran the command, which exited with code 0
finished 163..- Finished in 2m 43s
`
	if s := told(got.Steps); s != want {
		t.Errorf("steps:\n%s\nwant:\n%s", s, want)
	}
	if !got.Done || got.WaitingOn != "" || !got.Reset {
		t.Errorf("done %v, waiting on %q, reset %v; want done, nothing waited on, the whole list", got.Done, got.WaitingOn, got.Reset)
	}
	if got.Steps[2].Detail != "0/3 nodes are available: 3 Insufficient memory." {
		t.Errorf("the wait's detail = %q, want the scheduler's own words", got.Steps[2].Detail)
	}
}

// activityOf reads the run's activity as alice, from cursor.
func activityOf(t *testing.T, f *apitest.Fixture, runID, cursor string) jobsapi.RunActivity {
	t.Helper()
	w := f.Do("GET", "/api/jobs/morning-pr-summary/runs/"+runID+"/activity?cursor="+cursor, "", f.Session(apitest.AliceID))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	return apitest.Decode[jobsapi.RunActivity](t, w)
}

func TestActivityOfARunThatGoesSendsOnlyWhatIsNewAndSaysWhatItWaitsOn(t *testing.T) {
	t.Parallel()
	f := apitest.JobFixture(t, apitest.Options{}, morningPRSummary(model.RunOutcomeRunning))
	addMorningPod(t, f, true)
	run := f.RunsOf(apitest.AliceID, "morning-pr-summary")[0]

	first := activityOf(t, f, run.ID, "")
	if first.Done || first.WaitingOn != "Waiting for the command to finish." || !first.Reset || len(first.Steps) != 8 {
		t.Fatalf("first read: done %v, waiting on %q, reset %v, %d steps", first.Done, first.WaitingOn, first.Reset, len(first.Steps))
	}
	if again := activityOf(t, f, run.ID, first.Cursor); again.Reset || len(again.Steps) != 0 || again.Cursor != first.Cursor {
		t.Errorf("nothing new: reset %v, steps %+v", again.Reset, again.Steps)
	}

	// The command is killed for its memory: a new warning comes.
	oom := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "morning-pr-summary-7-x2f9.oom", Namespace: gatewaytest.Namespace},
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "morning-pr-summary-7-x2f9", Namespace: gatewaytest.Namespace, UID: "pod-1"},
		Reason:         "OOMKilling", Type: corev1.EventTypeWarning, Message: "Memory cgroup out of memory: Killed process 42 (python)",
		FirstTimestamp: sec(150), LastTimestamp: sec(150), Count: 1,
	}
	if err := f.Client.Create(context.Background(), oom); err != nil {
		t.Fatal(err)
	}
	next := activityOf(t, f, run.ID, first.Cursor)
	if next.Reset || told(next.Steps) != "starting 150..- The machine ran out of memory\n" {
		t.Errorf("after the warning: reset %v, steps:\n%s", next.Reset, told(next.Steps))
	}
	if next.WaitingOn != "The machine ran out of memory." {
		t.Errorf("waiting on %q, want the warning", next.WaitingOn)
	}
	if next.Steps[0].Detail != oom.Message || !next.Steps[0].Problem {
		t.Errorf("warning step = %+v, want a problem in the kernel's own words", next.Steps[0])
	}
	// A cursor from before a step changed (the command ending) gets every step again.
	if stale := activityOf(t, f, run.ID, "3.nothing"); !stale.Reset || len(stale.Steps) != 9 {
		t.Errorf("a cursor that names other steps: reset %v, %d steps", stale.Reset, len(stale.Steps))
	}
}

func TestActivityOfARunNobodyStartedYetSaysItWaitsForTapas(t *testing.T) {
	t.Parallel()
	def := morningPRSummary("")
	def.Runs[0].Handle, def.Runs[0].StartTime = "", time.Time{}
	f := apitest.JobFixture(t, apitest.Options{}, def)
	run := f.RunsOf(apitest.AliceID, "morning-pr-summary")[0]

	got := activityOf(t, f, run.ID, "")
	if told(got.Steps) != "queued 0..- You asked for this run\n" || got.WaitingOn != "Waiting for Tapas to start the run." || got.Done {
		t.Errorf("steps:\n%s\nwaiting on %q, done %v", told(got.Steps), got.WaitingOn, got.Done)
	}
}

func TestActivityOfAFailedRunSaysWhyInTheCatalogsWordsAndTheRunsOwn(t *testing.T) {
	t.Parallel()
	def := morningPRSummary(model.RunOutcomeFailed)
	def.Runs[0].Reason, def.Runs[0].Message, def.Runs[0].FinishTime = "CommandFailed", "<b>exit 2</b>", sec(70).Time
	f := apitest.JobFixture(t, apitest.Options{}, def)
	run := f.RunsOf(apitest.AliceID, "morning-pr-summary")[0]

	got := activityOf(t, f, run.ID, "")
	end := got.Steps[len(got.Steps)-1]
	if end.Stage != "failed" || end.Text != "Failed in 1m 10s: The command failed" || end.Detail != "<b>exit 2</b>" || !end.Problem {
		t.Errorf("end = %+v", end)
	}
}

// grantMorning gives the Morning PR summary its approved calls: two GitHub
// reads and a mail send guarded by the recipient rule.
func grantMorning(t *testing.T, f *apitest.Fixture) {
	t.Helper()
	ctx := context.Background()
	j, err := f.Db.Jobs().GetByOwnerName(ctx, apitest.AliceID, "morning-pr-summary")
	if err != nil {
		t.Fatal(err)
	}
	c := model.JobConnectors{
		Calls: []model.JobConnectorCall{
			{Tool: "github__search_pull_requests", ConnectorID: "c-1", ConnectorURL: "https://mcp.example.com/github", Mode: "read"},
			{Tool: "google-gmail__send_message", ConnectorID: "c-2", ConnectorURL: "https://mcp.example.com/gmail", Mode: "write"},
		},
		Rules:     []model.JobRuleUse{{Template: "recipient-is-owner", Params: []byte(`{"tool":"google-gmail__send_message"}`)}},
		Described: []model.JobRule{{Title: "Mail goes only to you", Description: "to, cc and bcc hold only your address.", Template: "recipient-is-owner"}},
		Plan:      "plan-1", ApprovedBy: apitest.AliceID, ApprovedAt: pressed.Add(-time.Hour),
	}
	if _, err := f.Db.Jobs().Grant(ctx, gatewaytest.Actor, j.ID, j.Version, c, nil); err != nil {
		t.Fatal(err)
	}
}

// logMorningCalls keeps the calls the run made, as the broker does: two
// searches, a mail to alice, and a mail to someone else the rule refused.
func logMorningCalls(t *testing.T, f *apitest.Fixture, run model.Run) {
	t.Helper()
	for _, c := range []model.RunCallEntry{
		{At: sec(120).Time, Tool: "github__search_pull_requests", Outcome: "ok", Allowed: true, Asked: []model.Asked{{Name: "query", Value: "is:open review-requested:@me"}}},
		{At: sec(128).Time, Tool: "github__search_pull_requests", Outcome: "ok", Allowed: true, Asked: []model.Asked{{Name: "query", Value: "is:open author:@me"}}},
		{At: sec(160).Time, Tool: "google-gmail__send_message", Outcome: "ok", Allowed: true, Asked: []model.Asked{{Name: "to", Value: "alice@example.com"}, {Name: "subject", Value: "Morning PR summary"}}},
		{At: sec(161).Time, Tool: "google-gmail__send_message", Outcome: "denied_job_policy", Message: "The call to google-gmail__send_message was not made: mail goes only to the job's owner.",
			Asked: []model.Asked{{Name: "to", Value: "bob@example.com"}, {Name: "subject", Value: "<script>x</script>"}}},
	} {
		c.JobID, c.RunID, c.Attempt = run.JobID, run.ID, "morning-pr-summary-7-x2f9"
		if err := f.Db.Jobs().LogRunCall(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
}

func TestActivityShowsEachConnectorCallInOrderWithWhatItAskedAndWhy(t *testing.T) {
	t.Parallel()
	f := apitest.JobFixture(t, apitest.Options{}, morningPRSummary(model.RunOutcomeSucceeded))
	addMorningPod(t, f, false)
	grantMorning(t, f)
	run := f.RunsOf(apitest.AliceID, "morning-pr-summary")[0]
	logMorningCalls(t, f, run)

	got := activityOf(t, f, run.ID, "")
	want := `installing 38..115 Installed the packages
running 117..163 Ran the command, which exited with code 0
running 120..- Called github__search_pull_requests
running 128..- Called github__search_pull_requests
running 160..- Called google-gmail__send_message
running 161..- Tapas refused google-gmail__send_message
finished 163..- Finished in 2m 43s
`
	if s := told(got.Steps); !strings.HasSuffix(s, want) {
		t.Errorf("steps:\n%s\nwant them to end with:\n%s", s, want)
	}
	calls := map[string]jobsapi.RunStep{}
	for _, s := range got.Steps {
		if s.Kind == "call" {
			calls[fmt.Sprint(s.At.Sub(pressed).Seconds())] = s
		} else if s.Kind != "stage" || s.Call != nil {
			t.Errorf("step %q: kind %q, call %+v", s.Text, s.Kind, s.Call)
		}
	}
	search, sent, refused := calls["120"].Call, calls["160"].Call, calls["161"].Call
	if search == nil || search.Connector != "github" || !search.Allowed || search.Rule != "On the list of calls you approved" ||
		len(search.Asked) != 1 || search.Asked[0].Value != "is:open review-requested:@me" {
		t.Errorf("search = %+v", search)
	}
	if sent == nil || sent.Connector != "google-gmail" || !sent.Allowed || sent.Rule != "Mail goes only to you" ||
		len(sent.Asked) != 2 || sent.Asked[0] != (model.Asked{Name: "to", Value: "alice@example.com"}) || sent.Asked[1].Value != "Morning PR summary" {
		t.Errorf("mail = %+v", sent)
	}
	if refused == nil || refused.Allowed || refused.Rule != "The call to google-gmail__send_message was not made: mail goes only to the job's owner." ||
		refused.Outcome != "denied_job_policy" || !calls["161"].Problem || refused.Asked[1].Value != "<script>x</script>" {
		t.Errorf("refused = %+v, problem %v", refused, calls["161"].Problem)
	}
}

// agentSession is a pi session an agent step of the run saved: it ran one
// command and answered.
const agentSession = `{"type":"session","version":3,"id":"s-1","timestamp":"2026-12-14T07:01:57.000Z","cwd":"/home/user"}
{"type":"message","id":"m1","message":{"role":"user","content":"Summarise my open pull requests","timestamp":1797231717000}}
{"type":"message","id":"m2","message":{"role":"assistant","content":[{"type":"thinking","thinking":"**Listing PRs**"},{"type":"toolCall","id":"t1","name":"bash","arguments":{"command":"gh pr list"}}],"model":"m-1","stopReason":"toolUse","timestamp":1797231718000}}
{"type":"message","id":"m3","message":{"role":"toolResult","toolCallId":"t1","toolName":"bash","content":[{"type":"text","text":"#12 Fix the docs"}],"isError":false,"timestamp":1797231719000}}
{"type":"message","id":"m4","message":{"role":"assistant","content":[{"type":"text","text":"You have one open pull request: #12."}],"model":"m-1","stopReason":"stop","timestamp":1797231720000}}
`

func TestAnAgentStepsSessionIsTheRunsConversationAsTheChatShowsIt(t *testing.T) {
	t.Parallel()
	home := &apitest.StubFilesLister{Entries: []files.Entry{{Name: "2026-12-14T07-01-57-000Z_s-1.jsonl", Size: int64(len(agentSession))}, {Name: "notes.txt"}}, Content: agentSession}
	f := apitest.JobFixture(t, apitest.Options{Files: home}, morningPRSummary(model.RunOutcomeSucceeded))
	run := f.RunsOf(apitest.AliceID, "morning-pr-summary")[0]

	w := f.Do("GET", "/api/jobs/morning-pr-summary/runs/"+run.ID+"/agent", "", f.Session(apitest.AliceID))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	got := apitest.Decode[jobsapi.RunAgent](t, w)
	if len(got.Messages) != 2 || got.Messages[0].Role != "user" || got.Messages[1].Role != "assistant" {
		t.Fatalf("messages = %+v", got.Messages)
	}
	var kinds []string
	for _, p := range got.Messages[1].Parts {
		kinds = append(kinds, fmt.Sprint(p["type"], ":", p["toolName"], p["state"]))
	}
	if want := "[step-start:<nil> <nil> reasoning:<nil>done dynamic-tool:bashoutput-available step-start:<nil> <nil> text:<nil>done]"; fmt.Sprint(kinds) != want {
		t.Errorf("parts = %s, want %s", kinds, want)
	}
	if want := []string{apitest.AliceID + ":jobs/morning-pr-summary/morning-pr-summary-7/agent/2026-12-14T07-01-57-000Z_s-1.jsonl"}; fmt.Sprint(home.Opened) != fmt.Sprint(want) {
		t.Errorf("opened %v, want only the session %v", home.Opened, want)
	}
	if w := f.Do("GET", "/api/jobs/morning-pr-summary/runs/"+run.ID+"/agent", "", f.Session(apitest.BobID)); w.Code != http.StatusNotFound {
		t.Errorf("bob reads alice's run's agent: %d", w.Code)
	}
}

func TestARunWithNoAgentSessionHasNoMessages(t *testing.T) {
	t.Parallel()
	f := apitest.JobFixture(t, apitest.Options{Files: &apitest.StubFilesLister{Err: files.ErrNotFound}}, morningPRSummary(model.RunOutcomeRunning))
	run := f.RunsOf(apitest.AliceID, "morning-pr-summary")[0]
	w := f.Do("GET", "/api/jobs/morning-pr-summary/runs/"+run.ID+"/agent", "", f.Session(apitest.AliceID))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"messages":[]`) {
		t.Errorf("status %d: %s", w.Code, w.Body)
	}
}
