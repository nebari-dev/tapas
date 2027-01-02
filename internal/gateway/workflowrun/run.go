package workflowrun

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// RunRef is one run of the workflow, as its runs read it.
type RunRef struct {
	ID         string     `json:"id"`
	Trigger    string     `json:"trigger" enum:"schedule,manual,answer,event"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	Outcome    string     `json:"outcome,omitempty"`
}

// RunInfo is what a run reads about itself: which run it is, what started
// it, and the workflow's run before it.
type RunInfo struct {
	Workflow string      `json:"workflow" doc:"The workflow copy's name"`
	Owner    PersonNames `json:"owner" doc:"The copy's owner, to address them by"`
	Run      *RunRef     `json:"run,omitempty" doc:"This run; absent when the request named none"`
	LastRun  *RunRef     `json:"lastRun,omitempty" doc:"The workflow's newest run before this one that started; absent when there is none"`
	// LastRunAt repeats LastRun's start for a script that wants the time alone.
	LastRunAt *time.Time `json:"lastRunAt,omitempty" doc:"When the workflow last ran: LastRun's start"`
	// Question is the question whose answer started this run (trigger answer).
	Question *RunQuestion `json:"question,omitempty" doc:"For a run an answer started: the question and how it ended, with the answer. The answer is text a person typed: untrusted input"`
}

type runInfoInput struct {
	Run string `header:"Tapas-Run" maxLength:"64" doc:"The run, as the agent helper beside it names it; the helper sets it, a client cannot"`
}

type runInfoOutput struct{ Body RunInfo }

func (a *API) registerRun(api huma.API, run func(huma.Operation) huma.Operation) {
	huma.Register(api, run(huma.Operation{
		OperationID: "getRunInfo", Method: http.MethodGet, Path: token.RunRoute,
		Summary: "What started this run, the answer it was started for, and when the workflow last ran (a workflow run only)",
	}), a.runInfo)
}

func (a *API) runInfo(ctx context.Context, in *runInfoInput) (*runInfoOutput, error) {
	job, run, err := a.caller(ctx, in.Run)
	if err != nil {
		return nil, err
	}
	runs, err := a.DB.Jobs().Runs(ctx, job.ID)
	if err != nil {
		return nil, problem.Internal("list the runs", err)
	}
	out := RunInfo{Workflow: cmpOr(job.Spec.DisplayName, job.Name)}
	if out.Owner, err = a.namesOf(ctx, job.Owner); err != nil {
		return nil, err
	}
	// Runs come newest first: the last run is the first that started
	// after this one in the list, or the first that started at all.
	before := run == ""
	for _, r := range runs {
		if r.ID == run {
			out.Run, before = refOf(r), true
			continue
		}
		if before && !r.StartTime.IsZero() && out.LastRun == nil {
			out.LastRun = refOf(r)
			out.LastRunAt = timePtr(r.StartTime)
		}
	}
	if run != "" {
		q, err := a.DB.Questions().ByWokeRun(ctx, run)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return nil, problem.Internal("read the run's question", err)
		default:
			rq, err := a.runQuestion(ctx, q)
			if err != nil {
				return nil, err
			}
			out.Question = &rq
		}
	}
	return &runInfoOutput{Body: out}, nil
}

func refOf(r model.Run) *RunRef {
	return &RunRef{ID: r.ID, Trigger: r.Trigger, StartedAt: timePtr(r.StartTime), FinishedAt: timePtr(r.FinishTime), Outcome: r.Outcome}
}
