package kube

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/nebari-dev/javo/internal/pixienv"
	"github.com/nebari-dev/javo/internal/podread"
	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/workload"
)

// quotedImage is the image a kubelet pull event names: `Pulling image "x"`.
var quotedImage = regexp.MustCompile(`image "([^"]+)"`)

// RunMoments is what happened to the run's attempts so far, oldest first:
// for each attempt its wait for a machine, the image
// downloads, the steps before the command (the runner's install, the
// packages' install), the command itself and every warning the cluster gave
// about the attempt's pod. The words are Tapas's; what the cluster said is
// kept, untrusted, in Detail.
func RunMoments(s SeenRun) []workload.Moment {
	var out []workload.Moment
	pods := slices.Clone(s.Pods)
	slices.SortStableFunc(pods, func(a, b corev1.Pod) int { return a.CreationTimestamp.Compare(b.CreationTimestamp.Time) })
	for i := range pods {
		out = append(out, attemptMoments(&pods[i], i+1, eventsOfPod(&pods[i], s.Events))...)
	}
	slices.SortStableFunc(out, func(a, b workload.Moment) int { return a.At.Compare(b.At) })
	return out
}

// eventsOfPod are the events about this exact pod, oldest first.
func eventsOfPod(p *corev1.Pod, evs []corev1.Event) []corev1.Event {
	var out []corev1.Event
	for _, e := range evs {
		if e.InvolvedObject.Name == p.Name && (e.InvolvedObject.UID == "" || e.InvolvedObject.UID == p.UID) {
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, b corev1.Event) int { return firstTime(&a).Compare(firstTime(&b)) })
	return out
}

// firstTime is when an event first happened.
func firstTime(e *corev1.Event) time.Time {
	if !e.FirstTimestamp.IsZero() {
		return e.FirstTimestamp.Time
	}
	return podread.EventTime(e)
}

// attemptMoments are the moments of attempt n, whose pod is p.
func attemptMoments(p *corev1.Pod, n int, evs []corev1.Event) []workload.Moment {
	key := func(s string) string { return fmt.Sprintf("%d/%s", n, s) }
	var out []workload.Moment
	add := func(m workload.Moment) { out = append(out, m) }
	if n > 1 {
		add(workload.Moment{Key: key("attempt"), Stage: workload.StageStarting, At: p.CreationTimestamp.Time, Text: fmt.Sprintf("Trying again: attempt %d", n)})
	}

	placed := scheduledAt(p)
	if e := firstOf(evs, "FailedScheduling"); e != nil {
		last := newest(evs, "FailedScheduling")
		m := workload.Moment{Key: key("room"), Stage: workload.StageWaiting, At: firstTime(e), Until: placed, Text: roomWords(last.Message), Detail: last.Message}
		add(m)
	}
	if !placed.IsZero() {
		add(workload.Moment{Key: key("placed"), Stage: workload.StageStarting, At: placed, Text: "Placed on a machine"})
	}

	out = append(out, pullMoments(evs, key)...)

	for _, cs := range p.Status.InitContainerStatuses {
		if m, ok := stepMoment(cs, key); ok {
			add(m)
		}
	}
	if cs := podread.ContainerStatus(p, podspec.ContainerName); cs != nil {
		if m, ok := commandMoment(*cs, key); ok {
			add(m)
		}
	}
	for _, e := range evs {
		if m, ok := warningMoment(e, key); ok {
			add(m)
		}
	}
	return out
}

// scheduledAt is when the pod was placed on a machine; zero while it is not.
func scheduledAt(p *corev1.Pod) time.Time {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionTrue {
			return c.LastTransitionTime.Time
		}
	}
	return time.Time{}
}

// firstOf is the oldest of evs (oldest first) whose reason is one of names.
func firstOf(evs []corev1.Event, names ...string) *corev1.Event {
	for i := range evs {
		if slices.Contains(names, evs[i].Reason) {
			return &evs[i]
		}
	}
	return nil
}

// roomWords says what a pod the scheduler could not place waits for, from
// the scheduler's message.
func roomWords(msg string) string {
	cpu, mem, gpu := strings.Contains(msg, "Insufficient cpu"), strings.Contains(msg, "Insufficient memory"), strings.Contains(msg, "gpu")
	switch {
	case gpu:
		return "Waiting for a machine with a free GPU"
	case cpu && mem:
		return "Waiting for a machine with enough CPU and memory"
	case cpu:
		return "Waiting for a machine with enough CPU"
	case mem:
		return "Waiting for a machine with enough memory"
	}
	return "Waiting for a machine it can run on"
}

// pullMoments are the image downloads of a pod's containers: one moment per
// container from its first Pulling to its Pulled event.
func pullMoments(evs []corev1.Event, key func(string) string) []workload.Moment {
	var out []workload.Moment
	open := map[string]int{} // container to its moment in out
	for i := range evs {
		e := &evs[i]
		c := e.InvolvedObject.FieldPath
		if c == "" || e.Reason != "Pulling" && e.Reason != "Pulled" {
			continue
		}
		image := e.Message
		if m := quotedImage.FindStringSubmatch(e.Message); m != nil {
			image = m[1]
		}
		j, seen := open[c]
		if !seen {
			out = append(out, workload.Moment{Key: key("pull:" + c), Stage: workload.StagePulling, At: firstTime(e)})
			j = len(out) - 1
			open[c] = j
		}
		m := &out[j]
		if e.Reason == "Pulling" {
			m.Text = "Downloading the image " + image
			continue
		}
		m.Until = podread.EventTime(e)
		switch {
		case strings.Contains(e.Message, "already present"):
			m.Text = "The image " + image + " was already on the machine"
		case pullTime.MatchString(e.Message):
			m.Text = "Downloaded the image " + image + " in " + pullTime.FindStringSubmatch(e.Message)[1]
		default:
			m.Text = "Downloaded the image " + image
		}
	}
	return out
}

// stepMoment is a step before the command: the packages' install, or the
// platform's own preparation.
func stepMoment(cs corev1.ContainerStatus, key func(string) string) (workload.Moment, bool) {
	start, end, code, done := containerTimes(cs)
	if start.IsZero() {
		return workload.Moment{}, false
	}
	m := workload.Moment{Key: key("step:" + cs.Name), Stage: workload.StageStarting, At: start, Until: end, Text: "Preparing the run"}
	if done {
		m.Text = "Prepared the run"
	}
	if cs.Name == pixienv.InstallContainer {
		m.Stage, m.Text = workload.StageInstalling, "Installing the packages"
		if done {
			m.Text = "Installed the packages"
		}
	}
	if done && code != 0 {
		m.Problem = true
		m.Text = fmt.Sprintf("Preparing the run failed with exit code %d", code)
		if cs.Name == pixienv.InstallContainer {
			m.Text = fmt.Sprintf("Installing the packages failed with exit code %d", code)
		}
		m.Detail = strings.TrimSpace(cs.State.Terminated.Message)
	}
	return m, true
}

// commandMoment is the run's own command.
func commandMoment(cs corev1.ContainerStatus, key func(string) string) (workload.Moment, bool) {
	start, end, code, done := containerTimes(cs)
	if start.IsZero() {
		return workload.Moment{}, false
	}
	m := workload.Moment{Key: key("command"), Stage: workload.StageRunning, At: start, Until: end, Text: "Running the command"}
	switch t := cs.State.Terminated; {
	case !done:
	case t.Reason == "OOMKilled":
		m.Problem, m.Text = true, "The command was stopped: it ran out of memory"
	default:
		m.Problem = code != 0
		m.Text = fmt.Sprintf("Ran the command, which exited with code %d", code)
	}
	return m, true
}

// containerTimes are when the container started and ended, its exit code
// and whether it ended.
func containerTimes(cs corev1.ContainerStatus) (start, end time.Time, code int32, done bool) {
	switch {
	case cs.State.Running != nil:
		return cs.State.Running.StartedAt.Time, time.Time{}, 0, false
	case cs.State.Terminated != nil:
		t := cs.State.Terminated
		return t.StartedAt.Time, t.FinishedAt.Time, t.ExitCode, true
	}
	return time.Time{}, time.Time{}, 0, false
}

// warningWords are the cluster's warnings Tapas words itself; any other
// warning is said as the cluster's reason.
var warningWords = map[string]string{
	"Failed":                 "Something failed while getting the run going",
	"BackOff":                "Waiting before trying again",
	"Evicted":                "The machine removed the run",
	"Preempting":             "The run gave up its machine to more important work",
	"FailedMount":            "Could not attach the run's storage yet",
	"FailedAttachVolume":     "Could not attach the run's storage yet",
	"FailedCreatePodSandBox": "The machine could not set up the run yet",
	"OOMKilling":             "The machine ran out of memory",
}

// warningMoment is a warning the cluster gave about the pod; scheduling
// waits are their own moment (attemptMoments).
func warningMoment(e corev1.Event, key func(string) string) (workload.Moment, bool) {
	if e.Type != corev1.EventTypeWarning || e.Reason == "FailedScheduling" {
		return workload.Moment{}, false
	}
	text, ok := warningWords[e.Reason]
	if !ok {
		text = "The cluster reported " + e.Reason
	}
	if e.Reason == "BackOff" && strings.Contains(e.Message, "pulling image") {
		text = "Waiting before trying to download the image again"
	}
	if e.Reason == "Failed" && strings.Contains(e.Message, "pull") {
		text = "Could not download the image"
	}
	if n := eventCount(&e); n > 1 {
		text = fmt.Sprintf("%s (%d times)", text, n)
	}
	return workload.Moment{Key: key("event:" + string(e.UID)), Stage: stageOfWarning(e), At: firstTime(&e), Text: text, Detail: e.Message, Problem: true}, true
}

func stageOfWarning(e corev1.Event) string {
	if strings.Contains(e.Message, "image") {
		return workload.StagePulling
	}
	return workload.StageStarting
}
