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
		if err := s.Jobs().SettleModelUsage(ctx, run.ID, 0, u[0], u[1], t0.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Jobs().SettleModelUsage(ctx, other.ID, 0, 5, 5, t0); err != nil {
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
	if err := s.Jobs().SettleModelUsage(ctx, "no-such-run", 0, 1, 1, t0); err == nil {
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

// A request holds tokens of its run's cap before it is sent, only while the
// cap has room for them, and settling it counts what it used and lets the
// hold go. A run that does not exist holds nothing.
func TestAModelRequestHoldsTokensOfItsRunsCap(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	job := createJob(t, s, "alice", "weekly")
	run, err := s.Jobs().RecordRun(ctx, model.Run{JobID: job.ID, Handle: "weekly-1", Trigger: "schedule", Outcome: model.RunOutcomeRunning, StartTime: t0})
	if err != nil {
		t.Fatal(err)
	}
	reserve := func(amount int64) bool {
		t.Helper()
		ok, err := s.Jobs().ReserveModelTokens(ctx, run.ID, amount, 1000, t0)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !reserve(600) || reserve(600) {
		t.Fatal("a second hold past the cap was taken")
	}
	if got, err := s.Jobs().RunModelUsage(ctx, run.ID); err != nil || got != (store.RunModelUsage{Reserved: 600}) {
		t.Fatalf("usage while held = %+v, %v", got, err)
	}
	if err := s.Jobs().SettleModelUsage(ctx, run.ID, 600, 100, 50, t0); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Jobs().RunModelUsage(ctx, run.ID); got != (store.RunModelUsage{Requests: 1, TokensIn: 100, TokensOut: 50}) {
		t.Fatalf("usage settled = %+v", got)
	}
	if !reserve(850) || reserve(1) {
		t.Fatal("the cap less what was used is not what may be held")
	}
	if ok, err := s.Jobs().ReserveModelTokens(ctx, "no-such-run", 1, 1000, t0); ok || err == nil {
		t.Fatalf("a hold for no run: %v %v", ok, err)
	}
}
