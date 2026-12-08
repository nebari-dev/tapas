package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// A run's connector calls are counted per connector, tool and outcome, and
// listed for the run and for its job; they go with the run.
func TestRunToolCallsAreCountedPerOutcome(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	job := createJob(t, s, "alice", "nightly")
	run, err := s.Jobs().RecordRun(ctx, model.Run{JobID: job.ID, Handle: "nightly-1", Trigger: "schedule", Outcome: model.RunOutcomeRunning, StartTime: t0})
	if err != nil {
		t.Fatal(err)
	}
	for i, outcome := range []string{"ok", "ok", "not_connected"} {
		if err := s.Jobs().CountToolCall(ctx, run.ID, "github", "search_issues", outcome, t0.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Jobs().RunToolCalls(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []store.RunToolCall{
		{Connector: "github", Tool: "search_issues", Outcome: "not_connected", Calls: 1, LastAt: t0.Add(2 * time.Minute)},
		{Connector: "github", Tool: "search_issues", Outcome: "ok", Calls: 2, LastAt: t0.Add(time.Minute)},
	}
	if len(got) != len(want) {
		t.Fatalf("calls = %+v", got)
	}
	for i := range want {
		if got[i].Connector != want[i].Connector || got[i].Tool != want[i].Tool || got[i].Outcome != want[i].Outcome ||
			got[i].Calls != want[i].Calls || !got[i].LastAt.Equal(want[i].LastAt) {
			t.Fatalf("calls[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	byRun, err := s.Jobs().JobToolCalls(ctx, job.ID)
	if err != nil || len(byRun[run.ID]) != 2 {
		t.Fatalf("job's calls = %+v, %v", byRun, err)
	}

	found, err := s.Jobs().RunByHandle(ctx, job.ID, "nightly-1")
	if err != nil || found.ID != run.ID {
		t.Fatalf("RunByHandle = %+v, %v", found, err)
	}
	if _, err := s.Jobs().RunByHandle(ctx, job.ID, "nightly-2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown handle: %v", err)
	}

	if err := s.Jobs().CountToolCall(ctx, "no-such-run", "github", "search_issues", "ok", t0); err == nil {
		t.Fatal("a call counted for a run that does not exist")
	}
	if err := s.Jobs().MarkDeleted(ctx, alice, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Jobs().Purge(ctx, alice, job.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Jobs().RunToolCalls(ctx, run.ID); err != nil || len(got) != 0 {
		t.Fatalf("calls after the job went = %+v, %v", got, err)
	}
}

// LiveRun finds a job's run only while the job exists and the run is going.
func TestLiveRunIsAGoingRunOfALiveJob(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	job := createJob(t, s, "alice", "weekly")
	run, err := s.Jobs().RecordRun(ctx, model.Run{JobID: job.ID, Handle: "weekly-1", Trigger: "schedule", Outcome: model.RunOutcomeRunning, StartTime: t0})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Jobs().RecordRun(ctx, model.Run{JobID: job.ID, Handle: "weekly-0", Trigger: "schedule", Outcome: model.RunOutcomeSucceeded, StartTime: t0, FinishTime: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	gotJob, gotRun, err := s.Jobs().LiveRun(ctx, job.ID, "weekly-1")
	if err != nil || gotJob.ID != job.ID || gotRun.ID != run.ID {
		t.Fatalf("LiveRun = %+v, %+v, %v", gotJob, gotRun, err)
	}
	for what, handle := range map[string]string{"an ended run": "weekly-0", "no run": "weekly-9", "no handle": ""} {
		if _, _, err := s.Jobs().LiveRun(ctx, job.ID, handle); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, _, err := s.Jobs().LiveRun(ctx, "no-such-job", "weekly-1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("no job: %v", err)
	}
	if err := s.Jobs().MarkDeleted(ctx, alice, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Jobs().LiveRun(ctx, job.ID, "weekly-1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a deleted job: %v", err)
	}
}
