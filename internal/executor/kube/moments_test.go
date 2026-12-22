package kube

import (
	"fmt"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	apitypes "k8s.io/apimachinery/pkg/types"

	"github.com/nebari-dev/javo/internal/pixienv"
	"github.com/nebari-dev/javo/internal/workload"
)

// at is a time s seconds after runT0, when the run's Job was made.
func at(s int) metav1.Time { return mt(time.Duration(s) * time.Second) }

func podEvent(pod *corev1.Pod, reason, typ, container, msg string, s int) corev1.Event {
	ref := corev1.ObjectReference{Kind: "Pod", Name: pod.Name, UID: pod.UID}
	if container != "" {
		ref.FieldPath = "spec.containers{" + container + "}"
	}
	return corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: fmt.Sprintf("%s.%s.%d", pod.Name, reason, s), UID: apitypes.UID(fmt.Sprintf("%s-%s-%d", pod.Name, reason, s))},
		InvolvedObject: ref, Reason: reason, Type: typ, Message: msg,
		FirstTimestamp: at(s), LastTimestamp: at(s), Count: 1,
	}
}

// morningRun is the cluster's view of a run of a script that waited for
// room, pulled its image, installed its packages and ran for 46s: 2m 43s
// from the Job being made to the command's end.
func morningRun() SeenRun {
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "morning-pr-summary-7", CreationTimestamp: at(0)},
		Status:     batchv1.JobStatus{StartTime: &metav1.Time{Time: runT0}},
	}
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "morning-pr-summary-7-x2f9", UID: "pod-1", CreationTimestamp: at(0)},
		Status: corev1.PodStatus{
			Phase:      corev1.PodSucceeded,
			Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: at(21)}},
			InitContainerStatuses: []corev1.ContainerStatus{
				{Name: "runner-install", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{StartedAt: at(35), FinishedAt: at(37)}}},
				{Name: pixienv.InstallContainer, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{StartedAt: at(38), FinishedAt: at(115)}}},
			},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{
				Terminated: &corev1.ContainerStateTerminated{StartedAt: at(117), FinishedAt: at(163), ExitCode: 0, Reason: "Completed"},
			}}},
		},
	}
	evs := []corev1.Event{
		podEvent(&pod, "FailedScheduling", corev1.EventTypeWarning, "", "0/3 nodes are available: 3 Insufficient memory.", 1),
		podEvent(&pod, "Scheduled", corev1.EventTypeNormal, "", "Successfully assigned alice/morning-pr-summary-7-x2f9 to node-2", 21),
		podEvent(&pod, "Pulling", corev1.EventTypeNormal, "app", `Pulling image "ghcr.io/example/jobs-python:1.4"`, 22),
		podEvent(&pod, "Pulled", corev1.EventTypeNormal, "app", `Successfully pulled image "ghcr.io/example/jobs-python:1.4" in 12.3s (12.3s including waiting). Image size: 412345678 bytes.`, 34),
	}
	return SeenRun{Job: job, Pods: []corev1.Pod{pod}, Events: evs}
}

// said is each moment as one line: its stage, its seconds after runT0 and
// its words.
func said(ms []workload.Moment) string {
	var b strings.Builder
	for _, m := range ms {
		until := "-"
		if !m.Until.IsZero() {
			until = fmt.Sprint(m.Until.Sub(runT0).Seconds())
		}
		fmt.Fprintf(&b, "%s %v..%s %s\n", m.Stage, m.At.Sub(runT0).Seconds(), until, m.Text)
	}
	return b.String()
}

func TestRunMomentsSayWhereTheTimeWent(t *testing.T) {
	got := said(RunMoments(morningRun()))
	want := `waiting 1..21 Waiting for a machine with enough memory
starting 21..- Placed on a machine
pulling 22..34 Downloaded the image ghcr.io/example/jobs-python:1.4 in 12.3s
starting 35..37 Prepared the run
installing 38..115 Installed the packages
running 117..163 Ran the command, which exited with code 0
`
	if got != want {
		t.Errorf("moments:\n%s\nwant:\n%s", got, want)
	}
}

func TestRunMomentsSayWhatWentWrongOnEachAttempt(t *testing.T) {
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "nightly-3", CreationTimestamp: at(0)}}
	first := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "nightly-3-a", UID: "pod-a", CreationTimestamp: at(0)},
		Status: corev1.PodStatus{
			Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: at(1)}},
			InitContainerStatuses: []corev1.ContainerStatus{{Name: pixienv.InstallContainer, State: corev1.ContainerState{
				Terminated: &corev1.ContainerStateTerminated{StartedAt: at(2), FinishedAt: at(9), ExitCode: 0}}}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{
				Terminated: &corev1.ContainerStateTerminated{StartedAt: at(10), FinishedAt: at(40), ExitCode: 137, Reason: "OOMKilled"}}}},
		},
	}
	second := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "nightly-3-b", UID: "pod-b", CreationTimestamp: at(41)},
		Status: corev1.PodStatus{
			Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: at(42)}},
			InitContainerStatuses: []corev1.ContainerStatus{{Name: pixienv.InstallContainer, State: corev1.ContainerState{
				Terminated: &corev1.ContainerStateTerminated{StartedAt: at(43), FinishedAt: at(50), ExitCode: 1, Message: "pixi: no such task\n"}}}},
		},
	}
	backoff := podEvent(&second, "BackOff", corev1.EventTypeWarning, "env-install", "Back-off restarting failed container env-install", 51)
	backoff.Count = 3
	got := said(RunMoments(SeenRun{Job: job, Pods: []corev1.Pod{second, first}, Events: []corev1.Event{
		backoff,
		// An event about another pod of the same name is not this run's.
		{InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "nightly-3-a", UID: "old"}, Reason: "Evicted", Type: corev1.EventTypeWarning, LastTimestamp: at(5)},
	}}))
	want := `starting 1..- Placed on a machine
installing 2..9 Installed the packages
running 10..40 The command was stopped: it ran out of memory
starting 41..- Trying again: attempt 2
starting 42..- Placed on a machine
installing 43..50 Installing the packages failed with exit code 1
starting 51..- Waiting before trying again (3 times)
`
	if got != want {
		t.Errorf("moments:\n%s\nwant:\n%s", got, want)
	}
	for _, m := range RunMoments(SeenRun{Job: job, Pods: []corev1.Pod{second}}) {
		if m.Stage == workload.StageInstalling && (!m.Problem || m.Detail != "pixi: no such task") {
			t.Errorf("failed install = %+v, want a problem with the step's own words", m)
		}
	}
}
