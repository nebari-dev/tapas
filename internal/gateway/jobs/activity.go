package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/executor"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workload"
)

// RunStep is one thing that happened in a run, in Tapas's words.
type RunStep struct {
	ID    string     `json:"id" doc:"Names the step the same way on every read"`
	Kind  string     `json:"kind" enum:"stage,call" doc:"stage: a step of the run's own; call: a connector call it made (see call)"`
	Stage string     `json:"stage" enum:"queued,waiting,starting,pulling,installing,running,finished,failed,stopped" doc:"What the run was doing"`
	At    time.Time  `json:"at"`
	Until *time.Time `json:"until,omitempty" doc:"When the step ended; absent for a moment, or a step still going"`
	Text  string     `json:"text" doc:"What happened, in plain words"`
	// Detail is the platform's own text: a Kubernetes event's message, a
	// failed step's last words, the run's message.
	Detail  string `json:"detail,omitempty" doc:"The platform's or the run's own words for it: untrusted plain text, never markup"`
	Problem bool   `json:"problem,omitempty" doc:"Something went wrong here, even if the run went on"`
	// Call is set for a connector call.
	Call *RunCallView `json:"call,omitempty"`
}

// RunCallView is a connector call a run made.
type RunCallView struct {
	Tool      string `json:"tool" doc:"The call's full name, <connector>__<tool>, as the run called it"`
	Connector string `json:"connector" doc:"The connector's name on this install: the part of tool before __"`
	Allowed   bool   `json:"allowed" doc:"False for a call Tapas refused"`
	Outcome   string `json:"outcome" doc:"How the call ended, as its audit row says: ok, tool_error, upstream_error, timeout, or a denied_ outcome"`
	// Rule is why it was let through or refused.
	Rule string `json:"rule" doc:"Why the call was allowed (the job's rules that guard the tool, as worded when approved) or refused (the words it was answered with); plain text"`
	// Asked is what the call asked, in short.
	Asked []model.Asked `json:"asked" doc:"A short summary of the call's arguments: only those that say what it is about (recipient, subject, repository, search), never a body, a file or a credential; untrusted plain text"`
}

// RunActivity is what a run did so far.
type RunActivity struct {
	Run   RunView   `json:"run"`
	Steps []RunStep `json:"steps" doc:"Oldest first: every step when reset is true, else the ones after those the cursor names"`
	Reset bool      `json:"reset" doc:"Steps replace every step the client has, rather than following them"`
	// Cursor names the steps sent so far, so the next read sends only what
	// is new.
	Cursor    string `json:"cursor" doc:"Pass it back as cursor to get only the steps that came since"`
	Done      bool   `json:"done" doc:"The run has ended: nothing more will happen"`
	WaitingOn string `json:"waitingOn,omitempty" doc:"While the run goes: what it waits on now, in plain words"`
}

type activityInput struct {
	Name   string `path:"name" maxLength:"63"`
	Owner  string `query:"owner" maxLength:"253" doc:"Identity name of the job's owner; default the caller"`
	Run    string `path:"run" maxLength:"253"`
	Cursor string `query:"cursor" maxLength:"64" doc:"The cursor of the last read; empty for every step"`
}

type activityOutput struct{ Body RunActivity }

// activity says what the run did so far: the run's row (asked for, started,
// ended and why) and, while the executor still has it, what happened to
// each attempt (executor.RunMoments). Only those who may read the run's
// log may read it.
func (s *API) activity(ctx context.Context, in *activityInput) (*activityOutput, error) {
	job, err := s.authorized(ctx, in.Owner, in.Name)
	if err != nil {
		return nil, err
	}
	run, err := s.runOf(ctx, job, in.Run)
	if err != nil {
		return nil, err
	}
	var moments []workload.Moment
	if m, ok := s.Runs.(executor.RunMoments); ok && run.Handle != "" {
		ref := workload.Ref{Namespace: job.Namespace, Name: run.Handle, ID: job.ID, Owner: job.Owner}
		if moments, err = m.Moments(ctx, ref); err != nil {
			return nil, problem.Internal("read the run's activity", err)
		}
	}
	calls, err := s.DB.Jobs().RunCallLog(ctx, run.ID)
	if err != nil {
		return nil, problem.Internal("read the run's calls", err)
	}
	steps := runSteps(run, moments, callSteps(job, calls))
	out := RunActivity{Run: runView(run), Done: !runActive(run), Cursor: cursorOf(steps)}
	if !out.Done {
		out.WaitingOn = waitingOn(steps)
	}
	out.Steps, out.Reset = since(steps, in.Cursor)
	return &activityOutput{Body: out}, nil
}

// runSteps are the run's steps: the row's, around what the executor saw
// and the connector calls the run made.
func runSteps(run model.Run, moments []workload.Moment, calls []RunStep) []RunStep {
	var steps []RunStep
	asked := run.RequestedAt
	switch {
	case run.Trigger == store.TriggerManual && !run.RequestedAt.IsZero():
		steps = append(steps, RunStep{ID: "asked", Kind: stepStage, Stage: workload.StageQueued, At: run.RequestedAt, Text: "You asked for this run"})
	case run.Trigger == store.TriggerAnswer && !run.RequestedAt.IsZero():
		steps = append(steps, RunStep{ID: "asked", Kind: stepStage, Stage: workload.StageQueued, At: run.RequestedAt, Text: "A question it asked was answered, declined or passed its due date"})
	case !run.ScheduledTime.IsZero():
		asked = run.ScheduledTime
		steps = append(steps, RunStep{ID: "asked", Kind: stepStage, Stage: workload.StageQueued, At: run.ScheduledTime, Text: "Its schedule came due"})
	}
	if !run.StartTime.IsZero() {
		if len(steps) > 0 {
			steps[0].Until = timeOrNil(run.StartTime)
		}
		steps = append(steps, RunStep{ID: "started", Kind: stepStage, Stage: workload.StageStarting, At: run.StartTime, Text: "Tapas started the run"})
	}
	steps = append(steps, calls...)
	for _, m := range moments {
		steps = append(steps, RunStep{ID: "k/" + m.Key, Kind: stepStage, Stage: m.Stage, At: m.At, Until: timeOrNil(m.Until), Text: m.Text, Detail: m.Detail, Problem: m.Problem})
	}
	if end, ok := endStep(run, asked); ok {
		steps = append(steps, end)
	}
	slices.SortStableFunc(steps, func(a, b RunStep) int { return a.At.Compare(b.At) })
	return steps
}

// The kinds of step.
const (
	stepStage = "stage"
	stepCall  = "call"
)

// callSteps are the connector calls the run made, oldest first, each with
// why it was let through or refused.
func callSteps(job *model.Job, calls []model.RunCallEntry) []RunStep {
	out := make([]RunStep, 0, len(calls))
	for i, c := range calls {
		connector, _, _ := strings.Cut(c.Tool, "__")
		v := &RunCallView{Tool: c.Tool, Connector: connector, Allowed: c.Allowed, Outcome: c.Outcome, Rule: c.Message, Asked: c.Asked}
		if v.Asked == nil {
			v.Asked = []model.Asked{}
		}
		step := RunStep{ID: fmt.Sprintf("call/%d", i), Kind: stepCall, Stage: workload.StageRunning, At: c.At, Text: "Called " + c.Tool, Call: v}
		switch {
		case !c.Allowed:
			step.Text, step.Problem = "Tapas refused "+c.Tool, true
		case c.Outcome != "ok":
			step.Text, step.Problem = "Called "+c.Tool+": the connector answered with an error", true
		}
		if c.Allowed {
			v.Rule = allowedBy(job, c.Tool)
		}
		out = append(out, step)
	}
	return out
}

// allowedBy says why a call of tool was let through: the job's rules that
// guard it, as Tapas worded them when they were approved, else its place
// on the approved list.
func allowedBy(job *model.Job, tool string) string {
	var titles []string
	if c := job.Connectors; c != nil {
		for i, r := range c.Rules {
			if r.Tool() == tool && i < len(c.Described) && c.Described[i].Title != "" {
				titles = append(titles, c.Described[i].Title)
			}
		}
	}
	if len(titles) == 0 {
		return "On the list of calls you approved"
	}
	return strings.Join(titles, "; ")
}

// endStep is how the run ended, once it has.
func endStep(run model.Run, asked time.Time) (RunStep, bool) {
	if !runActive(run) && run.FinishTime.IsZero() {
		// Ended without running (skipped, refused before it started): the
		// row has no time of its own.
		for _, t := range []time.Time{run.RequestedAt, run.ScheduledTime, run.StartTime} {
			if t.After(run.FinishTime) {
				run.FinishTime = t
			}
		}
	}
	if runActive(run) || run.FinishTime.IsZero() {
		return RunStep{}, false
	}
	took := ""
	if !asked.IsZero() {
		took = " in " + inWords(run.FinishTime.Sub(asked))
	}
	step := RunStep{ID: "ended", Kind: stepStage, At: run.FinishTime, Detail: strings.TrimSpace(run.Message)}
	switch run.Outcome {
	case model.RunOutcomeSucceeded:
		step.Stage, step.Text = workload.StageFinished, "Finished"+took
	case model.RunOutcomeCancelled:
		step.Stage, step.Text = workload.StageStopped, "Cancelled"+took
	default:
		step.Stage, step.Problem = workload.StageFailed, true
		step.Text = "Failed" + took
		if r, ok := reasons.Lookup(reasons.Code(run.Reason)); ok && r.Title != "" {
			step.Text += ": " + r.Title
		}
	}
	return step, true
}

// inWords is a duration as "2m 43s", to the second.
func inWords(d time.Duration) string {
	s := int(max(d, 0).Round(time.Second).Seconds())
	switch {
	case s >= 3600:
		return fmt.Sprintf("%dh %dm", s/3600, s%3600/60)
	case s >= 60:
		return fmt.Sprintf("%dm %ds", s/60, s%60)
	}
	return fmt.Sprintf("%ds", s)
}

// waitingOn says what a run that goes waits on now, from its newest step.
func waitingOn(steps []RunStep) string {
	if len(steps) == 0 {
		return "Waiting for Tapas to start the run."
	}
	last := steps[len(steps)-1]
	if last.Problem || last.Stage == workload.StageWaiting {
		return last.Text + "."
	}
	switch last.Stage {
	case workload.StageQueued:
		return "Waiting for Tapas to start the run."
	case workload.StagePulling:
		return "Waiting for the image to download."
	case workload.StageInstalling:
		return "Waiting for the packages to install."
	case workload.StageRunning:
		return "Waiting for the command to finish."
	}
	return "Waiting for the machine to get the run going."
}

// cursorOf names steps: how many there are, and a hash of all of them.
func cursorOf(steps []RunStep) string {
	return strconv.Itoa(len(steps)) + "." + hashOf(steps)
}

func hashOf(steps []RunStep) string {
	h := fnv.New64a()
	for _, s := range steps {
		b, _ := json.Marshal(s) // plain fields: cannot fail
		_, _ = h.Write(b)
	}
	return strconv.FormatUint(h.Sum64(), 36)
}

// since are the steps that came after those cursor names, or every step
// (reset) when it names none, or steps that have changed since.
func since(steps []RunStep, cursor string) ([]RunStep, bool) {
	n, hash, ok := strings.Cut(cursor, ".")
	i, err := strconv.Atoi(n)
	if !ok || err != nil || i < 0 || i > len(steps) || hashOf(steps[:i]) != hash {
		return steps, true
	}
	return steps[i:], false
}
