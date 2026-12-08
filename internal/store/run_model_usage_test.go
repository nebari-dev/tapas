package store_test

import (
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// A run's model use is summed per run: every request counts, its tokens
// add up, and the use goes with the run.
func TestRunModelUsageIsSummedPerRun(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	job := createJob(t, s, "alice", "weekly")
	run, err := s.Jobs().RecordRun(ctx, model.Run{JobID: job.ID, Handle: "weekly-1", Trigger: "schedule", Outcome: model.RunOutcomeRunning, StartTime: t0})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.Jobs().RecordRun(ctx, model.Run{JobID: job.ID, Handle: "weekly-2", Trigger: "manual", Outcome: model.RunOutcomeRunning, StartTime: t0})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Jobs().RunModelUsage(ctx, run.ID); err != nil || got != (store.RunModelUsage{}) {
		t.Fatalf("usage before any request = %+v, %v", got, err)
	}
	for i, u := range [][2]int64{{100, 20}, {0, 0}, {120, 30}} {
		if err := s.Jobs().AddModelUsage(ctx, run.ID, u[0], u[1], t0.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Jobs().AddModelUsage(ctx, other.ID, 5, 5, t0); err != nil {
		t.Fatal(err)
	}
	want := store.RunModelUsage{Requests: 3, TokensIn: 220, TokensOut: 50}
	if got, err := s.Jobs().RunModelUsage(ctx, run.ID); err != nil || got != want {
		t.Fatalf("usage = %+v, %v; want %+v", got, err, want)
	}
	byRun, err := s.Jobs().JobModelUsage(ctx, job.ID)
	if err != nil || byRun[run.ID] != want || byRun[other.ID] != (store.RunModelUsage{Requests: 1, TokensIn: 5, TokensOut: 5}) {
		t.Fatalf("job's usage = %+v, %v", byRun, err)
	}
	if err := s.Jobs().AddModelUsage(ctx, "no-such-run", 1, 1, t0); err == nil {
		t.Fatal("usage added for a run that does not exist")
	}
	if err := s.Jobs().MarkDeleted(ctx, alice, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Jobs().Purge(ctx, alice, job.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Jobs().RunModelUsage(ctx, run.ID); err != nil || got != (store.RunModelUsage{}) {
		t.Fatalf("usage after the job went = %+v, %v", got, err)
	}
}
