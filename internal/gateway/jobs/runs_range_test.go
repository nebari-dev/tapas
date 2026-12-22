package jobs_test

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

type rangeRun struct {
	ID            string     `json:"id"`
	ScheduledTime *time.Time `json:"scheduledTime"`
	StartTime     *time.Time `json:"startTime"`
}

type jobRuns struct {
	Job           string      `json:"job"`
	Runs          []rangeRun  `json:"runs"`
	Scheduled     []time.Time `json:"scheduled"`
	MoreScheduled bool        `json:"moreScheduled"`
	RunsFrom      *time.Time  `json:"runsFrom"`
}

func runsIn(t *testing.T, f *apitest.Fixture, c *http.Cookie, from, to time.Time) map[string]jobRuns {
	t.Helper()
	w := f.Do("GET", "/api/job-runs?from="+url.QueryEscape(from.Format(time.RFC3339))+"&to="+url.QueryEscape(to.Format(time.RFC3339)), "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("job runs: %d %s", w.Code, w.Body)
	}
	out := map[string]jobRuns{}
	for _, j := range apitest.Decode[struct{ Items []jobRuns }](t, w).Items {
		out[j.Job] = j
	}
	return out
}

func scheduled(owner, short, cron string, paused bool) *model.Job {
	j := apitest.JobObj(owner, short)
	j.Spec.Schedule = &model.JobSchedule{Cron: cron, TimeZone: "UTC", Paused: paused}
	return j
}

// A range of days lists each of the person's jobs with the runs that
// happened in it and the times it is still to run in it, so Home can show a
// day other than today in full.
func TestJobRunsListsARangesRunsAndTheTimesStillToCome(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC().Truncate(time.Hour)
	from, to := now.Add(-24*time.Hour), now.Add(24*time.Hour)
	run := func(id string, at time.Time, outcome string) model.Run {
		return model.Run{Handle: id, Trigger: "schedule", Outcome: outcome, ScheduledTime: at, StartTime: at, FinishTime: at.Add(time.Minute)}
	}
	f := apitest.JobFixture(t, apitest.Options{},
		gatewaytest.WithRuns{Job: scheduled(apitest.AliceID, "hourly", "0 * * * *", false), Runs: []model.Run{
			run("hourly-old", from.Add(-2*time.Hour), "Succeeded"),
			run("hourly-a", now.Add(-3*time.Hour), "Succeeded"),
			run("hourly-b", now.Add(-2*time.Hour), "Failed"),
		}},
		scheduled(apitest.AliceID, "paused", "0 * * * *", true),
		apitest.JobObj(apitest.AliceID, "on-demand"),
		gatewaytest.WithRuns{Job: scheduled(apitest.BobID, "bobs", "0 * * * *", false), Runs: []model.Run{run("bobs-a", now.Add(-time.Hour), "Succeeded")}},
	)
	got := runsIn(t, f, f.Session(apitest.AliceID), from, to)

	if _, ok := got["bobs"]; ok || len(got) != 3 {
		t.Fatalf("jobs listed: %v, want Alice's three", got)
	}
	h := got["hourly"]
	// The runs in the range, newest first; the one before it is left out.
	if len(h.Runs) != 2 || !h.Runs[0].ScheduledTime.Equal(now.Add(-2*time.Hour)) || !h.Runs[1].ScheduledTime.Equal(now.Add(-3*time.Hour)) {
		t.Errorf("hourly runs: %+v", h.Runs)
	}
	// Every hour still to come before to: after now, in order.
	if len(h.Scheduled) != 23 || !h.Scheduled[0].Equal(now.Add(time.Hour)) || !h.Scheduled[22].Equal(to.Add(-time.Hour)) || h.MoreScheduled {
		t.Errorf("hourly scheduled: %d %v more %v", len(h.Scheduled), h.Scheduled, h.MoreScheduled)
	}
	// All of its runs are kept, so none are missing from the range.
	if h.RunsFrom != nil {
		t.Errorf("hourly runsFrom %v, want none", h.RunsFrom)
	}
	// A paused schedule and a job without one have nothing to come.
	for _, name := range []string{"paused", "on-demand"} {
		if j := got[name]; len(j.Runs) != 0 || len(j.Scheduled) != 0 {
			t.Errorf("%s: %+v", name, j)
		}
	}
}

// A job that runs often lists at most 200 times to come, and says there are
// more; one whose older runs were pruned says from when its runs are kept.
func TestJobRunsLimitsTheTimesToComeAndSaysWhereHistoryStarts(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC().Truncate(time.Hour)
	from, to := now.Add(-48*time.Hour), now.Add(48*time.Hour)
	pruned := scheduled(apitest.AliceID, "pruned", "0 * * * *", false)
	pruned.Spec.History.KeepRuns = 2
	kept := now.Add(-5 * time.Hour)
	f := apitest.JobFixture(t, apitest.Options{},
		scheduled(apitest.AliceID, "often", "*/5 * * * *", false),
		gatewaytest.WithRuns{Job: pruned, Runs: []model.Run{
			{Handle: "pruned-a", Trigger: "schedule", Outcome: "Succeeded", ScheduledTime: kept, StartTime: kept, FinishTime: kept.Add(time.Minute)},
			{Handle: "pruned-b", Trigger: "schedule", Outcome: "Succeeded", ScheduledTime: now.Add(-time.Hour), StartTime: now.Add(-time.Hour), FinishTime: now},
		}},
	)
	got := runsIn(t, f, f.Session(apitest.AliceID), from, to)
	if o := got["often"]; len(o.Scheduled) != 200 || !o.MoreScheduled {
		t.Errorf("often: %d scheduled, more %v", len(o.Scheduled), o.MoreScheduled)
	}
	if p := got["pruned"]; p.RunsFrom == nil || !p.RunsFrom.Equal(kept) {
		t.Errorf("pruned runsFrom %v, want %v", p.RunsFrom, kept)
	}
	// A range that starts after the oldest kept run is complete.
	if p := runsIn(t, f, f.Session(apitest.AliceID), kept.Add(time.Minute), to)["pruned"]; p.RunsFrom != nil {
		t.Errorf("pruned runsFrom for a later range %v, want none", p.RunsFrom)
	}
}

func TestJobRunsRefusesABadRange(t *testing.T) {
	t.Parallel()
	f := apitest.JobFixture(t, apitest.Options{})
	alice := f.Session(apitest.AliceID)
	now := time.Now().UTC()
	for _, r := range [][2]time.Time{{now, now}, {now, now.Add(-time.Hour)}, {now, now.Add(7*24*time.Hour + time.Second)}} {
		w := f.Do("GET", "/api/job-runs?from="+url.QueryEscape(r[0].Format(time.RFC3339))+"&to="+url.QueryEscape(r[1].Format(time.RFC3339)), "", alice)
		if w.Code != http.StatusUnprocessableEntity || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgJobRunsRange) {
			t.Errorf("range %v: %d %s", r, w.Code, w.Body)
		}
	}
}
