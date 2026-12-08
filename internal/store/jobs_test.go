package store_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func TestJobRoundTripAndSpecUpdate(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	in := newJob("alice", "nightly")
	in.Spec.Schedule = &model.JobSchedule{Cron: "0 2 * * *", TimeZone: "UTC", Concurrency: "Forbid"}
	in.Spec.Parameters = []model.JobParameter{{Name: "n", Type: "integer", Default: "3"}}
	created, err := s.Jobs().Create(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Jobs().Get(ctx, created.ID)
	if err != nil || got.Spec.Schedule == nil || got.Spec.Schedule.Cron != "0 2 * * *" || got.Spec.Parameters[0].Default != "3" ||
		got.Spec.History.KeepRuns != 20 || got.Version != 1 || got.CreatedAt.IsZero() {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	if _, err := s.Jobs().Create(ctx, alice, newJob("alice", "nightly")); !errors.Is(err, store.ErrExists) {
		t.Fatalf("duplicate name: %v", err)
	}
	updated, err := s.Jobs().UpdateSpec(ctx, alice, created.ID, 1, func(j *model.Job) error {
		j.Spec.Schedule.Paused = true
		return nil
	})
	if err != nil || updated.Version != 2 {
		t.Fatalf("UpdateSpec = %+v, %v", updated, err)
	}
	if _, err := s.Jobs().UpdateSpec(ctx, alice, created.ID, 1, func(*model.Job) error { return nil }); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale update = %v", err)
	}
	bad := newJob("alice", "bad")
	bad.Spec.Schedule = &model.JobSchedule{Cron: "not cron", TimeZone: "UTC", Concurrency: "Forbid"}
	var verr *model.ValidationError
	if _, err := s.Jobs().Create(ctx, alice, bad); !errors.As(err, &verr) {
		t.Fatalf("invalid cron: %v", err)
	}
	list, _ := s.Jobs().List(ctx, "alice")
	if len(list) != 1 {
		t.Fatalf("List = %d jobs", len(list))
	}
}

// A job keeps the size its runs use: a named size, or a custom CPU and
// memory, and moves between the two.
func TestJobSizeRoundTrip(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	in := newJob("alice", "nightly")
	in.Resources = &model.AppResources{CPU: resource.MustParse("2500m"), Memory: resource.MustParse("6Gi")}
	created, err := s.Jobs().Create(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Jobs().Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r := got.Resources; got.Size != "" || r == nil || r.CPU.Cmp(resource.MustParse("2.5")) != 0 || r.Memory.Cmp(resource.MustParse("6Gi")) != 0 {
		t.Fatalf("custom amount lost in the round trip: size %q, resources %+v", got.Size, got.Resources)
	}
	moved, err := s.Jobs().UpdateSpec(ctx, alice, got.ID, got.Version, func(j *model.Job) error {
		j.Size, j.Resources = "medium", nil
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ = s.Jobs().Get(ctx, moved.ID); got.Size != "medium" || got.Resources != nil {
		t.Fatalf("to medium: size %q, resources %+v", got.Size, got.Resources)
	}
	both := newJob("alice", "both")
	both.Size, both.Resources = "medium", &model.AppResources{CPU: resource.MustParse("1"), Memory: resource.MustParse("1Gi")}
	var verr *model.ValidationError
	if _, err := s.Jobs().Create(ctx, alice, both); !errors.As(err, &verr) {
		t.Fatalf("size and resources both: %v", err)
	}
}

func TestJobSetStatusKeepsSpec(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	if _, err := s.Jobs().UpdateSpec(ctx, alice, j.ID, 1, func(j *model.Job) error {
		j.Spec.Kernel = "python4"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	next := t0.Add(time.Hour)
	if err := s.Jobs().SetStatus(ctx, j.ID, 1, model.JobStatus{Phase: model.JobPhaseReady, NextRunTimes: []time.Time{next}, LastScheduleTime: t0}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Jobs().Get(ctx, j.ID)
	if got.Spec.Kernel != "python4" || got.Version != 2 || got.Status.Phase != model.JobPhaseReady ||
		got.Status.ObservedVersion != 1 || len(got.Status.NextRunTimes) != 1 || !got.Status.LastScheduleTime.Equal(t0) {
		t.Fatalf("got = %+v", got)
	}
}

func TestRequestRunAndCancel(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	run, err := s.Jobs().RequestRun(ctx, alice, j.ID, map[string]string{"n": "5"})
	if err != nil {
		t.Fatal(err)
	}
	if run.ID == "" || run.Trigger != "manual" || run.Outcome != "" || run.RequestedAt.IsZero() || run.Parameters["n"] != "5" {
		t.Fatalf("run = %+v", run)
	}
	if err := s.Jobs().RequestCancel(ctx, alice, run.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Jobs().Run(ctx, run.ID)
	if !got.CancelRequested {
		t.Fatalf("cancel not recorded: %+v", got)
	}
	// The controller reports progress; the cancel request stays.
	got.Handle, got.StartTime, got.Outcome = "nightly-abc", t0, model.RunOutcomeRunning
	if _, err := s.Jobs().RecordRun(ctx, got); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Jobs().Run(ctx, run.ID)
	if after.Handle != "nightly-abc" || after.Outcome != model.RunOutcomeRunning || !after.CancelRequested {
		t.Fatalf("after = %+v", after)
	}
	if _, err := s.Jobs().RequestRun(ctx, alice, "nope", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("run of a missing job = %v", err)
	}
	if err := s.Jobs().RequestCancel(ctx, alice, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cancel of a missing run = %v", err)
	}
}

func TestRecordRunCreatesScheduledRun(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	run, err := s.Jobs().RecordRun(ctx, model.Run{
		JobID: j.ID, Trigger: "schedule", Handle: "nightly-1", ScheduledTime: t0, StartTime: t0,
		Outcome: model.RunOutcomeSucceeded, FinishTime: t0.Add(time.Minute), OutputPath: "runs/1", Outputs: []string{"out.html"},
	})
	if err != nil || run.ID == "" {
		t.Fatalf("RecordRun = %+v, %v", run, err)
	}
	got, _ := s.Jobs().Run(ctx, run.ID)
	if got.Outputs[0] != "out.html" || !got.FinishTime.Equal(t0.Add(time.Minute)) || got.Trigger != "schedule" || !got.RequestedAt.IsZero() {
		t.Fatalf("got = %+v", got)
	}
	if _, err := s.Jobs().RecordRun(ctx, model.Run{ID: "nope", JobID: j.ID}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("update of a missing run = %v", err)
	}
}

func TestPruneRunsKeepsNewest(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	other := createJob(t, s, "alice", "other")
	record := func(job string, outcome string, finished bool) model.Run {
		t.Helper()
		r := model.Run{JobID: job, Trigger: "schedule", Outcome: outcome, StartTime: t0}
		if finished {
			r.FinishTime = t0.Add(time.Minute)
		}
		run, err := s.Jobs().RecordRun(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	var finished []model.Run
	for range 5 {
		finished = append(finished, record(j.ID, model.RunOutcomeSucceeded, true))
	}
	running := record(j.ID, model.RunOutcomeRunning, false)
	otherRun := record(other.ID, model.RunOutcomeSucceeded, true)
	n, err := s.Jobs().PruneRuns(ctx, model.Actor{System: model.SystemController}, j.ID, 2, nil)
	if err != nil || n != 3 {
		t.Fatalf("PruneRuns = %d, %v; want 3", n, err)
	}
	left, _ := s.Jobs().Runs(ctx, j.ID)
	if len(left) != 3 || left[0].ID != running.ID || left[1].ID != finished[4].ID || left[2].ID != finished[3].ID {
		ids := []string{}
		for _, r := range left {
			ids = append(ids, r.ID)
		}
		t.Fatalf("left %v, want the running run and the two newest finished ones", ids)
	}
	if _, err := s.Jobs().Run(ctx, otherRun.ID); err != nil {
		t.Fatalf("another job's run was pruned: %v", err)
	}
}

// A run whose Kubernetes Job still exists stays, even beyond keep: the
// controller would otherwise record that Job again as a new run.
func TestPruneRunsKeepsRunsOfLiveJobs(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	for _, k := range []string{"j-1", "j-2", "j-3", "j-4"} {
		if _, err := s.Jobs().RecordRun(ctx, model.Run{JobID: j.ID, Trigger: "schedule", Handle: k,
			Outcome: model.RunOutcomeFailed, StartTime: t0, FinishTime: t0.Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.Jobs().PruneRuns(ctx, model.Actor{System: model.SystemController}, j.ID, 1, []string{"j-1", "j-3"})
	if err != nil || n != 1 {
		t.Fatalf("PruneRuns = %d, %v; want 1 (only j-2 is neither newest nor live)", n, err)
	}
	left, _ := s.Jobs().Runs(ctx, j.ID)
	var got []string
	for _, r := range left {
		got = append(got, r.Handle)
	}
	if !slices.Equal(got, []string{"j-4", "j-3", "j-1"}) {
		t.Fatalf("left %v", got)
	}
}

// "Newest" is by when the run was scheduled or started, not by when its row
// was inserted: a re-recorded old run must not push a newer one out.
func TestPruneRunsOrdersByRunTimeNotInsertOrder(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	for i, k := range []string{"new", "old"} { // inserted newest first
		at := t0.Add(-time.Duration(i) * time.Hour)
		if _, err := s.Jobs().RecordRun(ctx, model.Run{JobID: j.ID, Trigger: "schedule", Handle: k,
			Outcome: model.RunOutcomeSucceeded, ScheduledTime: at, StartTime: at, FinishTime: at.Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.Jobs().PruneRuns(ctx, model.Actor{System: model.SystemController}, j.ID, 1, nil); err != nil || n != 1 {
		t.Fatalf("PruneRuns = %d, %v", n, err)
	}
	left, _ := s.Jobs().Runs(ctx, j.ID)
	if len(left) != 1 || left[0].Handle != "new" {
		t.Fatalf("left %+v, want the run scheduled last", left)
	}
}

func TestPurgeJobRemovesRuns(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	run, _ := s.Jobs().RequestRun(ctx, alice, j.ID, nil)
	if err := s.Jobs().MarkDeleted(ctx, alice, j.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Jobs().Purge(ctx, alice, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Jobs().Run(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("run outlived its job: %v", err)
	}
	all, _ := s.Jobs().ListAll(ctx)
	if len(all) != 0 {
		t.Fatalf("ListAll = %d", len(all))
	}
}

// A resync, a finalizer retry or a reconcile that runs twice records the same
// Kubernetes Job again: it must stay one run.
func TestRecordRunTwiceForTheSameHandleKeepsOneRun(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	first, err := s.Jobs().RecordRun(ctx, model.Run{
		JobID: j.ID, Trigger: "schedule", Handle: "nightly-1", ScheduledTime: t0, StartTime: t0, Outcome: model.RunOutcomeRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Jobs().RecordRun(ctx, model.Run{
		JobID: j.ID, Trigger: "schedule", Handle: "nightly-1", ScheduledTime: t0, StartTime: t0,
		FinishTime: t0.Add(time.Minute), Outcome: model.RunOutcomeSucceeded,
	})
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID || second.Outcome != model.RunOutcomeSucceeded {
		t.Fatalf("second = %+v, want the first run (%s) updated", second, first.ID)
	}
	runs, _ := s.Jobs().Runs(ctx, j.ID)
	if len(runs) != 1 {
		t.Fatalf("%d runs, want 1", len(runs))
	}
	// Another job may reuse the Kubernetes Job name.
	other := createJob(t, s, "alice", "other")
	if _, err := s.Jobs().RecordRun(ctx, model.Run{JobID: other.ID, Trigger: "schedule", Handle: "nightly-1"}); err != nil {
		t.Fatal(err)
	}
}

func TestRecordRunAgainKeepsNotifiedTimeOutputsAndTimes(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	first, err := s.Jobs().RecordRun(ctx, model.Run{
		JobID: j.ID, Trigger: "schedule", Handle: "nightly-1", StartTime: t0,
		FinishTime: t0.Add(time.Minute), Outcome: model.RunOutcomeSucceeded,
		OutputPath: "out/1", Outputs: []string{"a.csv"},
	})
	if err != nil {
		t.Fatal(err)
	}
	notified := t0.Add(2 * time.Minute)
	if err := s.Jobs().MarkRunNotified(ctx, first.ID, notified); err != nil {
		t.Fatal(err)
	}
	// A resync records the same Job again from the Job object alone, by
	// Handle and then by ID.
	for _, id := range []string{"", first.ID} {
		got, err := s.Jobs().RecordRun(ctx, model.Run{
			ID: id, JobID: j.ID, Trigger: "schedule", Handle: "nightly-1", Outcome: model.RunOutcomeSucceeded,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.ID != first.ID || !got.NotifiedAt.Equal(notified) || len(got.Outputs) != 1 || got.Outputs[0] != "a.csv" ||
			got.OutputPath != "out/1" || !got.StartTime.Equal(t0) || !got.FinishTime.Equal(t0.Add(time.Minute)) {
			t.Fatalf("id %q: got %+v, want notified time, outputs and times kept", id, got)
		}
	}
	if err := s.Jobs().MarkRunNotified(ctx, "nope", notified); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("notify a missing run = %v", err)
	}
}

func TestPruneRunsIsAudited(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	for range 3 {
		if _, err := s.Jobs().RecordRun(ctx, model.Run{JobID: j.ID, Trigger: "schedule", Outcome: model.RunOutcomeSucceeded, FinishTime: t0}); err != nil {
			t.Fatal(err)
		}
	}
	before := auditCount(t, s)
	ctl := model.Actor{System: model.SystemController}
	if n, err := s.Jobs().PruneRuns(ctx, ctl, j.ID, 3, nil); err != nil || n != 0 {
		t.Fatalf("PruneRuns(3) = %d, %v", n, err)
	}
	if auditCount(t, s) != before {
		t.Fatal("a prune that deleted nothing left an audit row")
	}
	if n, err := s.Jobs().PruneRuns(ctx, ctl, j.ID, 1, nil); err != nil || n != 2 {
		t.Fatalf("PruneRuns(1) = %d, %v", n, err)
	}
	events, _ := s.Audit().List(ctx, 1)
	if len(events) != 1 || events[0].Action != "job.prune_runs" || events[0].Actor != model.SystemController ||
		events[0].ObjectKind != "job" || events[0].ObjectName != j.Name {
		t.Fatalf("audit = %+v", events)
	}
}

// Two people may each have a job of the same short name, also in one namespace.
func TestTwoOwnersMayUseTheSameJobName(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	a := createJob(t, s, "alice", "nightly")
	b := createJob(t, s, "bob", "nightly")
	got, err := s.Jobs().GetByOwnerName(ctx, "bob", "nightly")
	if err != nil || got.ID != b.ID || got.ID == a.ID {
		t.Fatalf("bob's nightly = %+v, %v", got, err)
	}
	if _, err := s.Jobs().GetByOwnerName(ctx, "carol", "nightly"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("carol's nightly = %v, want ErrNotFound", err)
	}
}

func TestUnnotifiedFailedRunsListsOnlyFailuresNotYetTold(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	record := func(k8sJob, outcome string) model.Run {
		t.Helper()
		r, err := s.Jobs().RecordRun(ctx, model.Run{JobID: j.ID, Trigger: "schedule", Handle: k8sJob, Outcome: outcome, FinishTime: t0})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	failed := record("n-1", model.RunOutcomeFailed)
	timedOut := record("n-2", model.RunOutcomeTimedOut)
	lost := record("n-3", model.RunOutcomeLost)
	record("n-4", model.RunOutcomeSucceeded)
	record("n-5", model.RunOutcomeRunning)
	record("n-6", model.RunOutcomeSkipped)
	told := record("n-7", model.RunOutcomeFailed)
	if err := s.Jobs().MarkRunNotified(ctx, told.ID, t0); err != nil {
		t.Fatal(err)
	}

	got, err := s.Jobs().UnnotifiedFailedRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range got {
		ids = append(ids, r.ID)
	}
	want := []string{failed.ID, timedOut.ID, lost.ID}
	if len(ids) != len(want) || ids[0] != want[0] || ids[1] != want[1] || ids[2] != want[2] {
		t.Fatalf("runs %v, want %v (oldest first)", ids, want)
	}
}

func notifiedFalse(version int64) metav1.Condition {
	return metav1.Condition{Type: model.ConditionNotified, Status: metav1.ConditionFalse, Reason: "SendFailed", Message: "m", ObservedGeneration: version}
}

// The reconciler read the row before the notifier set Notified=False; its
// write must not drop the condition.
func TestSetStatusKeepsStoredNotifiedCondition(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	if err := s.Jobs().SetCondition(ctx, j.ID, notifiedFalse(1)); err != nil {
		t.Fatal(err)
	}
	if err := s.Jobs().SetStatus(ctx, j.ID, 1, model.JobStatus{Phase: model.JobPhaseReady}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Jobs().Get(ctx, j.ID)
	c := meta.FindStatusCondition(got.Status.Conditions, model.ConditionNotified)
	if c == nil || c.Status != metav1.ConditionFalse || got.Status.Phase != model.JobPhaseReady {
		t.Fatalf("status = %+v", got.Status)
	}
}

// The notifier read the row before the reconciler wrote a new phase; adding
// the condition must not bring back the old phase or observed version.
func TestSetConditionKeepsNewerPhase(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	if err := s.Jobs().SetStatus(ctx, j.ID, 1, model.JobStatus{Phase: model.JobPhaseBlocked}); err != nil {
		t.Fatal(err)
	}
	if err := s.Jobs().SetCondition(ctx, j.ID, notifiedFalse(1)); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Jobs().Get(ctx, j.ID)
	if got.Status.Phase != model.JobPhaseBlocked || got.Status.ObservedVersion != 1 ||
		meta.FindStatusCondition(got.Status.Conditions, model.ConditionNotified) == nil {
		t.Fatalf("status = %+v", got.Status)
	}
	if err := s.Jobs().SetCondition(ctx, "nope", notifiedFalse(1)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing job = %v", err)
	}
}

// A slot of a job's schedule is claimed once: whoever asks again, another
// controller or the same one after a retry, gets the run that holds it.
func TestASlotIsClaimedOnce(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	claim := model.Run{JobID: j.ID, Trigger: store.TriggerSchedule, Slot: t0, ScheduledTime: t0}
	first, claimed, err := s.Jobs().ClaimSlot(ctx, claim)
	if err != nil || !claimed || first.ID == "" || !first.Slot.Equal(t0) || first.Outcome != "" {
		t.Fatalf("first claim = %+v, %v, %v", first, claimed, err)
	}
	// The second claimant records another decision; the first one stands.
	claim.Outcome = model.RunOutcomeSkipped
	second, claimed, err := s.Jobs().ClaimSlot(ctx, claim)
	if err != nil || claimed || second.ID != first.ID || second.Outcome != "" {
		t.Fatalf("second claim = %+v, %v, %v", second, claimed, err)
	}
	if runs, _ := s.Jobs().Runs(ctx, j.ID); len(runs) != 1 {
		t.Fatalf("%d runs, want 1", len(runs))
	}
	// The next slot, and the same slot of another job, are free.
	claim.Slot = t0.Add(time.Hour)
	if _, claimed, err := s.Jobs().ClaimSlot(ctx, claim); err != nil || !claimed {
		t.Fatalf("next slot: %v, %v", claimed, err)
	}
	other := createJob(t, s, "alice", "other")
	if _, claimed, err := s.Jobs().ClaimSlot(ctx, model.Run{JobID: other.ID, Trigger: store.TriggerSchedule, Slot: t0}); err != nil || !claimed {
		t.Fatalf("another job: %v, %v", claimed, err)
	}
	if _, _, err := s.Jobs().ClaimSlot(ctx, model.Run{JobID: j.ID}); err == nil {
		t.Fatal("a claim without a slot was accepted")
	}
}

// A run something else started for a slot (a CronJob of an earlier version)
// holds that slot once it is recorded. When the slot is taken already, the
// run is still recorded: it exists.
func TestARecordedRunHoldsItsSlot(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	j := createJob(t, s, "alice", "nightly")
	adopted, err := s.Jobs().RecordRun(ctx, model.Run{
		JobID: j.ID, Trigger: store.TriggerSchedule, Handle: "nightly-1", Slot: t0, ScheduledTime: t0, Outcome: model.RunOutcomeRunning,
	})
	if err != nil || !adopted.Slot.Equal(t0) {
		t.Fatalf("RecordRun = %+v, %v", adopted, err)
	}
	if got, claimed, err := s.Jobs().ClaimSlot(ctx, model.Run{JobID: j.ID, Trigger: store.TriggerSchedule, Slot: t0}); err != nil || claimed || got.ID != adopted.ID {
		t.Fatalf("claim of a slot a recorded run holds = %+v, %v, %v", got, claimed, err)
	}
	second, err := s.Jobs().RecordRun(ctx, model.Run{
		JobID: j.ID, Trigger: store.TriggerSchedule, Handle: "nightly-2", Slot: t0, ScheduledTime: t0, Outcome: model.RunOutcomeRunning,
	})
	if err != nil || second.ID == adopted.ID || !second.Slot.IsZero() || !second.ScheduledTime.Equal(t0) {
		t.Fatalf("a second run for the slot = %+v, %v", second, err)
	}
}

// Rows written before the handle and the slot were split stay readable:
// the name of the Kubernetes Job is the handle, and none has a slot.
func TestUpgradeKeepsRunsReadable(t *testing.T) {
	t.Parallel()
	s := storetest.Open(t, storetest.Config(t))
	if err := s.MigrateTo(ctx, 25); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, s, `INSERT INTO jobs (id, namespace, name, owner, template, paused, spec, status, version, observed_version, created_at)
		VALUES ('job-1', 'javo', 'nightly', 'alice', 'lab', FALSE, '{}', '{}', 1, 0, 0)`)
	insert := func(id, k8sJob, outcome string) {
		storetest.Exec(t, s, `INSERT INTO job_runs (id, job_id, k8s_job, trigger, created_at, scheduled_at, outcome, reason, message,
			output_path, outputs, parameters, cancel_requested) VALUES (?, 'job-1', ?, 'schedule', 0, ?, ?, '', '', '', '[]', '{}', FALSE)`,
			id, k8sJob, t0.UnixMilli(), outcome)
	}
	insert("run-1", "alice-nightly-29384756", model.RunOutcomeSucceeded)
	insert("run-2", "skipped-1793253600", model.RunOutcomeSkipped)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	run, err := s.Jobs().Run(ctx, "run-1")
	if err != nil || run.Handle != "alice-nightly-29384756" || !run.Slot.IsZero() || !run.ScheduledTime.Equal(t0) {
		t.Fatalf("run = %+v, %v", run, err)
	}
	// A skipped start never had a Kubernetes Job: its key is no handle.
	skipped, err := s.Jobs().Run(ctx, "run-2")
	if err != nil || skipped.Handle != "" || skipped.Outcome != model.RunOutcomeSkipped || !skipped.ScheduledTime.Equal(t0) {
		t.Fatalf("skipped = %+v, %v", skipped, err)
	}
}

// grantOf is a valid grant for j as it is now, proposed by proposedBy.
func grantOf(j *model.Job, proposedBy string) model.JobConnectors {
	return model.JobConnectors{
		Calls: []model.JobConnectorCall{
			{Tool: "github__search_issues", ConnectorID: "c1", ConnectorURL: "https://mcp.example/github", Mode: "read"},
			{Tool: "slack__send_message", ConnectorID: "c2", ConnectorURL: "https://mcp.example/slack", Mode: "write"},
		},
		Rules:      []model.JobRuleUse{{Template: "recipient-is-owner", Params: json.RawMessage(`{"tool":"slack__send_message"}`)}},
		Described:  []model.JobRule{{Title: "Messages go to you", Description: "Only to the owner.", Template: "recipient-is-owner"}},
		Examples:   []model.JobRuleExample{{Title: "to you", Tool: "slack__send_message", Arguments: json.RawMessage(`{"to":"alice"}`), Expect: "allowed"}},
		Plan:       "plan-1",
		ApprovedBy: "alice",
		ApprovedAt: t0,
		ProposedBy: proposedBy, ProposedByName: proposedBy,
		OwnerEmail: "alice@example.com",
		RunsDigest: j.RunsDigest(),
	}
}

// createGranted stores a new job of alice with a grant, as the browser does
// when the owner approves a plan that makes one.
func createGranted(t *testing.T, s *store.Store, name string) (model.Job, model.JobConnectors) {
	t.Helper()
	in := newJob("alice", name)
	c := grantOf(in, "")
	j, err := s.Jobs().CreateWith(ctx, alice, in, store.JobExtras{Connectors: &c})
	if err != nil {
		t.Fatalf("create %s with connectors: %v", name, err)
	}
	return j, c
}

func TestUpdateSpecKeepsConnectors(t *testing.T) {
	t.Parallel()
	other := grantOf(newJob("alice", "x"), "")
	other.Plan = "plan-other"
	tests := []struct {
		name    string
		granted bool
		fn      func(*model.Job)
	}{
		{"a callback that sets connectors on a job with none stores none", false, func(j *model.Job) { j.Connectors = &other }},
		{"a callback that clears the stored connectors keeps them", true, func(j *model.Job) { j.Connectors = nil }},
		{"a callback that replaces the stored connectors keeps them", true, func(j *model.Job) { j.Connectors = &other }},
		{"a callback that changes the stored connectors in place keeps them", true, func(j *model.Job) {
			j.Connectors.Calls[0].Tool = "github__delete_repo"
			j.Connectors.Plan = "plan-other"
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			var j model.Job
			var want *model.JobConnectors
			if tt.granted {
				var c model.JobConnectors
				j, c = createGranted(t, s, "nightly")
				want = &c
			} else {
				j = createJob(t, s, "alice", "nightly")
			}
			got, err := s.Jobs().UpdateSpec(ctx, alice, j.ID, j.Version, func(job *model.Job) error {
				job.Spec.DisplayName = "Nightly"
				tt.fn(job)
				return nil
			})
			if err != nil || got.Spec.DisplayName != "Nightly" || got.Version != j.Version+1 {
				t.Fatalf("UpdateSpec = %+v, %v", got, err)
			}
			if !reflect.DeepEqual(got.Connectors, want) {
				t.Fatalf("returned connectors = %+v, want %+v", got.Connectors, want)
			}
			stored, err := s.Jobs().Get(ctx, j.ID)
			if err != nil || !reflect.DeepEqual(stored.Connectors, want) {
				t.Fatalf("stored connectors = %+v, %v, want %+v", stored.Connectors, err, want)
			}
		})
	}
}

func TestGrantWritesSpecAndConnectorsTogether(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		fn   func(*model.Job) error
		// display is the display name the job has after the grant.
		display string
	}{
		{"a grant with a spec change writes both", func(j *model.Job) error { j.Spec.DisplayName = "Nightly"; return nil }, "Nightly"},
		{"a grant with no callback writes the connectors alone", nil, ""},
		{"a callback that sets other connectors does not win over the grant", func(j *model.Job) error {
			j.Connectors = &model.JobConnectors{Plan: "not-this"}
			return nil
		}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			j := createJob(t, s, "alice", "nightly")
			c := grantOf(&j, "")
			before := auditCount(t, s)
			got, err := s.Jobs().Grant(ctx, alice, j.ID, j.Version, c, tt.fn)
			if err != nil || got.Version != j.Version+1 || got.Spec.DisplayName != tt.display {
				t.Fatalf("Grant = %+v, %v", got, err)
			}
			stored, err := s.Jobs().Get(ctx, j.ID)
			if err != nil || !reflect.DeepEqual(stored.Connectors, &c) || stored.Spec.DisplayName != tt.display {
				t.Fatalf("stored = %+v (connectors %+v), %v", stored, stored.Connectors, err)
			}
			if auditCount(t, s) != before+1 {
				t.Fatalf("audit rows: %d new, want 1", auditCount(t, s)-before)
			}
			events, _ := s.Audit().List(ctx, 1)
			var detail struct {
				Connectors struct {
					Plan  string   `json:"plan"`
					Calls []string `json:"calls"`
				} `json:"connectors"`
			}
			if len(events) != 1 {
				t.Fatalf("audit = %+v, want one row", events)
			}
			if events[0].Action != "job.update" || events[0].ObjectID != j.ID ||
				json.Unmarshal(events[0].Detail, &detail) != nil || detail.Connectors.Plan != "plan-1" ||
				!reflect.DeepEqual(detail.Connectors.Calls, []string{"github__search_issues", "slack__send_message"}) {
				t.Fatalf("audit = %+v (detail %s)", events, events[0].Detail)
			}
		})
	}
}

func TestGrantRefusesAStaleVersion(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		fn   func(*model.Job) error
	}{
		{name: "a grant with a spec change at a stale version is a conflict and writes nothing", fn: func(job *model.Job) error {
			job.Spec.DisplayName = "Stale"
			return nil
		}},
		{name: "a grant with no spec change at a stale version is a conflict and writes nothing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			j := createJob(t, s, "alice", "nightly")
			moved, err := s.Jobs().UpdateSpec(ctx, alice, j.ID, j.Version, func(job *model.Job) error {
				job.Spec.DisplayName = "Moved"
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			before := auditCount(t, s)
			_, err = s.Jobs().Grant(ctx, alice, j.ID, j.Version, grantOf(&j, ""), tt.fn)
			if !errors.Is(err, store.ErrConflict) {
				t.Fatalf("Grant at a stale version = %v, want ErrConflict", err)
			}
			stored, err := s.Jobs().Get(ctx, j.ID)
			if err != nil || stored.Connectors != nil || stored.Spec.DisplayName != "Moved" || stored.Version != moved.Version {
				t.Fatalf("stored = %+v, %v", stored, err)
			}
			if auditCount(t, s) != before {
				t.Fatal("a refused grant left an audit row")
			}
		})
	}
}

func TestGrantRefusesInvalidConnectors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		spoil func(*model.JobConnectors)
	}{
		{"no calls", func(c *model.JobConnectors) { c.Calls = nil; c.Rules, c.Described = nil, nil }},
		{"a tool listed twice", func(c *model.JobConnectors) { c.Calls = append(c.Calls, c.Calls[0]) }},
		{"a write call no rule names", func(c *model.JobConnectors) { c.Rules, c.Described = nil, nil }},
		{"an approval without its approver", func(c *model.JobConnectors) { c.ApprovedBy = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			j := createJob(t, s, "alice", "nightly")
			c := grantOf(&j, "")
			tt.spoil(&c)
			before := auditCount(t, s)
			_, err := s.Jobs().Grant(ctx, alice, j.ID, j.Version, c, nil)
			var verr *model.ValidationError
			if !errors.As(err, &verr) {
				t.Fatalf("Grant = %v, want a validation error", err)
			}
			stored, err := s.Jobs().Get(ctx, j.ID)
			if err != nil || stored.Connectors != nil || stored.Version != j.Version || auditCount(t, s) != before {
				t.Fatalf("stored = %+v, %v; a refused grant wrote something", stored, err)
			}
			if _, err := s.Jobs().CreateWith(ctx, alice, newJob("alice", "other"), store.JobExtras{Connectors: &c}); !errors.As(err, &verr) {
				t.Fatalf("CreateWith = %v, want a validation error", err)
			}
			if _, err := s.Jobs().GetByOwnerName(ctx, "alice", "other"); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("a refused create left a job: %v", err)
			}
		})
	}
}

func TestDropConnectors(t *testing.T) {
	t.Parallel()
	// setup makes the job and returns it with the version the drop names.
	type setup func(t *testing.T, s *store.Store) (model.Job, int64)
	granted := func(t *testing.T, s *store.Store) (model.Job, int64) {
		j, _ := createGranted(t, s, "nightly")
		return j, j.Version
	}
	tests := []struct {
		name    string
		setup   setup
		wantErr error
		// After the call: whether the job still has its grant, how far its
		// version moved, and whether a job.connectors.remove row was written.
		wantGrant bool
		moved     int64
		audited   bool
	}{
		{name: "a job with a grant loses it at a new version, audited", setup: granted, moved: 1, audited: true},
		{name: "dropping again writes nothing and answers the same", setup: func(t *testing.T, s *store.Store) (model.Job, int64) {
			j, _ := createGranted(t, s, "nightly")
			dropped, err := s.Jobs().DropConnectors(ctx, alice, j.ID, j.Version)
			if err != nil {
				t.Fatal(err)
			}
			return dropped, dropped.Version
		}},
		{name: "a job with no grant is returned as it is", setup: func(t *testing.T, s *store.Store) (model.Job, int64) {
			j := createJob(t, s, "alice", "nightly")
			return j, j.Version
		}},
		{name: "a stale version is a conflict and keeps the grant", setup: func(t *testing.T, s *store.Store) (model.Job, int64) {
			j, _ := createGranted(t, s, "nightly")
			moved, err := s.Jobs().UpdateSpec(ctx, alice, j.ID, j.Version, func(job *model.Job) error { job.Spec.DisplayName = "W"; return nil })
			if err != nil {
				t.Fatal(err)
			}
			return moved, j.Version
		}, wantErr: store.ErrConflict, wantGrant: true},
		{name: "a deleted job is not found and keeps its grant", setup: func(t *testing.T, s *store.Store) (model.Job, int64) {
			j, _ := createGranted(t, s, "nightly")
			if err := s.Jobs().MarkDeleted(ctx, alice, j.ID); err != nil {
				t.Fatal(err)
			}
			deleted, err := s.Jobs().Get(ctx, j.ID)
			if err != nil {
				t.Fatal(err)
			}
			return deleted, deleted.Version
		}, wantErr: store.ErrNotFound, wantGrant: true},
		{name: "a missing job is not found", setup: func(*testing.T, *store.Store) (model.Job, int64) {
			return model.Job{ID: "nope"}, 1
		}, wantErr: store.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			j, version := tt.setup(t, s)
			before := auditCount(t, s)
			got, err := s.Jobs().DropConnectors(ctx, alice, j.ID, version)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("DropConnectors = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && (got.Connectors != nil || got.Version != j.Version+tt.moved) {
				t.Fatalf("DropConnectors = %+v", got)
			}
			if j.Version != 0 {
				stored, err := s.Jobs().Get(ctx, j.ID)
				if err != nil || (stored.Connectors != nil) != tt.wantGrant || stored.Version != j.Version+tt.moved ||
					!reflect.DeepEqual(stored.Spec, j.Spec) {
					t.Fatalf("stored = %+v (connectors %v), %v", stored, stored.Connectors != nil, err)
				}
			}
			n := auditCount(t, s) - before
			if !tt.audited {
				if n != 0 {
					t.Fatalf("%d audit rows, want none", n)
				}
				return
			}
			events, err := s.Audit().List(ctx, 1)
			if err != nil || n != 1 || len(events) != 1 {
				t.Fatalf("%d audit rows (%+v, %v), want one", n, events, err)
			}
			if events[0].Action != "job.connectors.remove" || events[0].ObjectID != j.ID {
				t.Fatalf("audit = %+v", events[0])
			}
		})
	}
}

// Grant, like any spec write, refuses a job that is gone or marked deleted,
// and writes nothing.
func TestGrantRefusesAMissingOrDeletedJob(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		deleted bool
	}{
		{name: "a missing job is not found"},
		{name: "a deleted job is not found and gets no grant", deleted: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			j := model.Job{ID: "nope", Version: 1}
			if tt.deleted {
				made := createJob(t, s, "alice", "nightly")
				if err := s.Jobs().MarkDeleted(ctx, alice, made.ID); err != nil {
					t.Fatal(err)
				}
				var err error
				if j, err = s.Jobs().Get(ctx, made.ID); err != nil {
					t.Fatal(err)
				}
			}
			before := auditCount(t, s)
			if _, err := s.Jobs().Grant(ctx, alice, j.ID, j.Version, grantOf(&j, ""), nil); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("Grant = %v, want ErrNotFound", err)
			}
			if auditCount(t, s) != before {
				t.Fatal("a refused grant left an audit row")
			}
			if tt.deleted {
				if stored, err := s.Jobs().Get(ctx, j.ID); err != nil || stored.Connectors != nil || stored.Version != j.Version {
					t.Fatalf("stored = %+v, %v", stored, err)
				}
			}
		})
	}
}

// SetEnv is the other spec write with a callback; it keeps the stored grant
// as UpdateSpec does.
func TestSetEnvKeepsConnectors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		plain []model.EnvVar
	}{
		{name: "new variables keep the grant", plain: []model.EnvVar{{Name: "MODE", Value: "fast"}}},
		{name: "no variables keep the grant", plain: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			j, c := createGranted(t, s, "nightly")
			got, err := s.Jobs().SetEnv(ctx, alice, j.ID, j.Version, tt.plain, nil)
			if err != nil || got.Version != j.Version+1 || !reflect.DeepEqual(got.Spec.Env, tt.plain) {
				t.Fatalf("SetEnv = %+v, %v", got, err)
			}
			stored, err := s.Jobs().Get(ctx, j.ID)
			if err != nil || !reflect.DeepEqual(stored.Connectors, &c) {
				t.Fatalf("stored connectors = %+v, %v, want %+v", stored.Connectors, err, &c)
			}
		})
	}
}

func TestCreateWithConnectors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		in     *model.JobConnectors // on the job handed in
		extras bool
	}{
		{"connectors in the extras are stored", nil, true},
		{"connectors on the job handed in are not stored", ptrTo(grantOf(newJob("alice", "x"), "")), false},
		{"the extras win over connectors on the job handed in", &model.JobConnectors{Plan: "not-this"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			in := newJob("alice", "nightly")
			in.Connectors = tt.in
			var extras store.JobExtras
			var want *model.JobConnectors
			if tt.extras {
				c := grantOf(in, "")
				extras.Connectors, want = &c, &c
			}
			created, err := s.Jobs().CreateWith(ctx, alice, in, extras)
			if err != nil || !reflect.DeepEqual(created.Connectors, want) {
				t.Fatalf("CreateWith = %+v (connectors %+v), %v", created, created.Connectors, err)
			}
			stored, err := s.Jobs().Get(ctx, created.ID)
			if err != nil || !reflect.DeepEqual(stored.Connectors, want) {
				t.Fatalf("stored connectors = %+v, %v, want %+v", stored.Connectors, err, want)
			}
		})
	}
}

// The store sets a grant's RunsDigest from the job as it is stored, after
// the spec change it is written with; what the caller put there is
// ignored. A slice stored empty reads back nil, and the digest is the same.
func TestGrantSetsTheRunsDigest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		create bool                   // CreateWith with the grant, else Grant on a job made before
		job    func(*model.Job)       // on the job handed to CreateWith
		fn     func(*model.Job) error // Grant's spec change
		digest string                 // what the caller puts in the grant
	}{
		{name: "Grant overwrites a wrong digest from the caller", digest: "wrong"},
		{name: "Grant fills an empty digest from the caller", digest: ""},
		{name: "Grant digests the job after its spec change", digest: "wrong", fn: func(j *model.Job) error {
			j.Spec.Source.Path = "other.ipynb"
			return nil
		}},
		{name: "Grant with an empty env digests the job as read back", digest: "wrong", fn: func(j *model.Job) error {
			j.Spec.Env, j.Spec.Parameters = []model.EnvVar{}, []model.JobParameter{}
			return nil
		}},
		{name: "CreateWith overwrites a wrong digest from the caller", create: true, digest: "wrong"},
		{name: "CreateWith with an empty env digests the job as read back", create: true, digest: "wrong", job: func(j *model.Job) {
			j.Spec.Env, j.Spec.Parameters = []model.EnvVar{}, []model.JobParameter{}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			var got model.Job
			var err error
			if tt.create {
				in := newJob("alice", "nightly")
				if tt.job != nil {
					tt.job(in)
				}
				c := grantOf(in, "")
				c.RunsDigest = tt.digest
				got, err = s.Jobs().CreateWith(ctx, alice, in, store.JobExtras{Connectors: &c})
			} else {
				j := createJob(t, s, "alice", "nightly")
				c := grantOf(&j, "")
				c.RunsDigest = tt.digest
				got, err = s.Jobs().Grant(ctx, alice, j.ID, j.Version, c, tt.fn)
			}
			if err != nil || got.Connectors == nil {
				t.Fatalf("write = %+v, %v", got, err)
			}
			stored, err := s.Jobs().Get(ctx, got.ID)
			if err != nil || stored.Connectors == nil {
				t.Fatalf("Get = %+v, %v", stored, err)
			}
			want := stored.RunsDigest()
			if stored.Connectors.RunsDigest != want || got.Connectors.RunsDigest != want {
				t.Fatalf("stored digest %q, returned %q; want the read-back job's %q",
					stored.Connectors.RunsDigest, got.Connectors.RunsDigest, want)
			}
		})
	}
}

func ptrTo[T any](v T) *T { return &v }
