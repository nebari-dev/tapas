package jobs

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/jobs/schedule"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// MaxRunsSpan is the longest range GET /api/job-runs answers.
const MaxRunsSpan = 7 * 24 * time.Hour

// maxScheduled is how many times still to come one job lists in a range.
const maxScheduled = 200

// JobRuns is one job's runs in a range and the times it is still to run in it.
type JobRuns struct {
	Job           string      `json:"job" doc:"The job's short name"`
	Runs          []RunView   `json:"runs" doc:"The runs whose time (scheduled, else started, else requested) is in the range, newest first"`
	Scheduled     []time.Time `json:"scheduled" doc:"Times its schedule runs it after now and in the range, RFC 3339 UTC, in order; none while paused"`
	MoreScheduled bool        `json:"moreScheduled" doc:"true when the range holds more times than scheduled lists"`
	RunsFrom      *time.Time  `json:"runsFrom,omitempty" doc:"Set when older runs were pruned and the range starts before the oldest kept: the time of that run. Runs before it are not listed"`
}

type runsRangeInput struct {
	From time.Time `query:"from" required:"true" doc:"Start of the range, RFC 3339"`
	To   time.Time `query:"to" required:"true" doc:"End of the range, RFC 3339; after from, and at most 7 days after it"`
}

type runsRangeOutput struct {
	Body struct {
		Items []JobRuns `json:"items" doc:"Each of your jobs, newest first"`
	}
}

func (s *API) registerRunsRange(api huma.API, tagged func(huma.Operation) huma.Operation) {
	huma.Register(api, tagged(huma.Operation{
		OperationID: "listJobRuns", Method: http.MethodGet, Path: "/api/job-runs",
		Summary:     "Your jobs' runs in a range, and the times they are still to run in it",
		Description: "The runs listed are those still kept: a job keeps its newest history.keepRuns finished runs, and says from when in runsFrom.",
		Errors:      []int{http.StatusUnprocessableEntity},
	}), s.runsRange)
}

func (s *API) runsRange(ctx context.Context, in *runsRangeInput) (*runsRangeOutput, error) {
	if !in.To.After(in.From) || in.To.Sub(in.From) > MaxRunsSpan {
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgJobRunsRange))
	}
	u := authn.User(ctx)
	jobs, err := s.DB.Jobs().List(ctx, u.ID) // newest first
	if err != nil {
		return nil, problem.Internal("list jobs", err)
	}
	now := time.Now()
	out := &runsRangeOutput{}
	out.Body.Items = []JobRuns{}
	roles := authz.RolesOf(u, s.Roles)
	for i := range jobs {
		job := &jobs[i]
		if dec := authz.Decide(u, roles, authz.ActManageJob, authz.Object{Job: job}); !dec.Allowed || dec.Via != "owner" {
			continue
		}
		runs, err := s.DB.Jobs().Runs(ctx, job.ID)
		if err != nil {
			return nil, problem.Internal("list runs", err)
		}
		item := JobRuns{Job: job.Name, Runs: []RunView{}, Scheduled: []time.Time{}}
		for _, r := range runs {
			if t := runAt(r); !t.Before(in.From) && t.Before(in.To) {
				item.Runs = append(item.Runs, runView(r))
			}
		}
		item.RunsFrom = keptFrom(job, runs, in.From)
		if sc := job.Spec.Schedule; sc != nil && !sc.Paused && in.To.After(now) {
			// Times already past either ran (and are in runs) or were missed.
			start := in.From
			if now.After(start) {
				start = now
			}
			times, more, err := schedule.Between(sc.Cron, sc.TimeZone, start, in.To, maxScheduled)
			if err == nil {
				item.Scheduled, item.MoreScheduled = append(item.Scheduled, times...), more
			}
		}
		out.Body.Items = append(out.Body.Items, item)
	}
	return out, nil
}

// runAt is when a run belongs: the slot it was scheduled for, else when it
// started, else when a person asked for it.
func runAt(r model.Run) time.Time {
	for _, t := range []time.Time{r.ScheduledTime, r.StartTime, r.RequestedAt} {
		if !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}

// keptFrom is the time of the oldest finished run the job keeps, when its
// history is full (older ones were, or will be, pruned) and the range starts
// before it; else nil.
func keptFrom(job *model.Job, runs []model.Run, from time.Time) *time.Time {
	keep := int(job.Spec.History.KeepRuns)
	if keep == 0 {
		keep = 20
	}
	var oldest time.Time
	finished := 0
	for _, r := range runs {
		if r.FinishTime.IsZero() {
			continue
		}
		finished++
		if t := runAt(r); oldest.IsZero() || t.Before(oldest) {
			oldest = t
		}
	}
	if finished < keep || !from.Before(oldest) {
		return nil
	}
	return &oldest
}
