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
