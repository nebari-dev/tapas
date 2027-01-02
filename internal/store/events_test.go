package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// eventJob stores alice's installed copy triage, whose version takes events
// filling title when onEvent.
func eventJob(t *testing.T, db *store.Store, onEvent bool) model.Job {
	t.Helper()
	inst := &model.JobInstalled{Workflow: "w-1", Version: 1}
	if onEvent {
		inst.OnEvent, inst.EventInputs = true, []string{"title"}
	}
	job, err := db.Jobs().CreateWith(context.Background(), model.Actor{Person: "alice"}, &model.Job{
		Namespace: "javo-apps", Name: "triage", Owner: "alice",
		Spec: model.JobSpec{DisplayName: "Triage", Template: "lab", Engine: model.EngineWorkflow, Source: model.JobSource{Path: "Workflows/triage/v1"}, Command: []string{"run"},
			Parameters: []model.JobParameter{{Name: "title", Type: "string"}, {Name: "team", Type: "string", Default: "core"}}},
	}, store.JobExtras{Installed: inst})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func event(id, body string) model.WorkflowEvent {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal([]byte(body), &fields)
	return model.WorkflowEvent{Source: model.EventSourceAddress, ID: id, At: time.Unix(1700000000, 0), Fields: fields}
}

var roomy = store.EventLimit{Runs: 100, Per: time.Hour}

// An event requests one run of the copy, started by its trigger, with the
// inputs it fills and the event recorded on the run; the same event again
// starts nothing and names the same run.
func TestAnEventRequestsOneRunOfACopy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := eventJob(t, db, true)
	ev := event("ev-1", `{"title": "Disk full", "team": "intruders"}`)
	got, err := db.Events().Deliver(ctx, job.ID, ev, roomy)
	if err != nil || got.Duplicate || got.Run == "" {
		t.Fatalf("Deliver = %+v, %v", got, err)
	}
	again, err := db.Events().Deliver(ctx, job.ID, ev, roomy)
	if err != nil || !again.Duplicate || again.Run != got.Run {
		t.Fatalf("the same event again = %+v, %v; want the same run, marked a duplicate", again, err)
	}
	runs, err := db.Jobs().Runs(ctx, job.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs %+v, %v", runs, err)
	}
	r := runs[0]
	if r.ID != got.Run || r.Trigger != store.TriggerEvent || r.RequestedAt.IsZero() {
		t.Errorf("run %+v", r)
	}
	if len(r.Parameters) != 1 || r.Parameters["title"] != "Disk full" {
		t.Errorf("parameters %v, want title only: team is the installer's", r.Parameters)
	}
	if r.Event == nil || r.Event.Source != model.EventSourceAddress || r.Event.ID != "ev-1" || !r.Event.At.Equal(ev.At) {
		t.Errorf("event on the run %+v", r.Event)
	}
	events, err := db.Audit().List(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		if e.Action == "job.event" && e.ObjectID == job.ID {
			n++
		}
	}
	if n != 1 {
		t.Errorf("job.event audited %d times, want once", n)
	}
}

// Another copy may get an event of the same id: the id is the sender's,
// one per copy.
func TestAnEventIDIsPerCopy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	a := eventJob(t, db, true)
	b, err := db.Jobs().CreateWith(ctx, model.Actor{Person: "bob"}, &model.Job{
		Namespace: "javo-apps", Name: "triage", Owner: "bob",
		Spec: a.Spec,
	}, store.JobExtras{Installed: a.Installed})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a.ID, b.ID} {
		if got, err := db.Events().Deliver(ctx, id, event("ev-1", `{}`), roomy); err != nil || got.Duplicate {
			t.Errorf("Deliver to %s = %+v, %v", id, got, err)
		}
	}
}

func TestAnEventReachesOnlyALiveCopyWithTheEventTrigger(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	off := eventJob(t, db, false)
	if _, err := db.Events().Deliver(ctx, off.ID, event("ev-1", `{}`), roomy); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a copy without the trigger: %v, want ErrNotFound", err)
	}
	if _, err := db.Events().Deliver(ctx, "no-such-job", event("ev-1", `{}`), roomy); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("no job: %v, want ErrNotFound", err)
	}
	db2 := storetest.New(t)
	gone := eventJob(t, db2, true)
	if err := db2.Jobs().MarkDeleted(ctx, model.Actor{Person: "alice"}, gone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db2.Events().Deliver(ctx, gone.ID, event("ev-1", `{}`), roomy); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a deleted copy: %v, want ErrNotFound", err)
	}
}

// An event with a bad id or value starts nothing.
func TestABadEventStartsNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := eventJob(t, db, true)
	for _, ev := range []model.WorkflowEvent{event("", `{}`), event("ev-1", `{"title": {"nested": true}}`)} {
		var invalid *model.ValidationError
		if _, err := db.Events().Deliver(ctx, job.ID, ev, roomy); !errors.As(err, &invalid) {
			t.Errorf("Deliver(%+v) = %v, want a validation error", ev, err)
		}
	}
	if runs, _ := db.Jobs().Runs(ctx, job.ID); len(runs) != 0 {
		t.Errorf("runs %+v", runs)
	}
}

// A copy starts at most limit.Runs runs from events in limit.Per; a
// duplicate is still answered with its run.
func TestEventsAreRateLimitedPerCopy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := eventJob(t, db, true)
	limit := store.EventLimit{Runs: 2, Per: time.Hour}
	first, err := db.Events().Deliver(ctx, job.ID, event("ev-1", `{}`), limit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Events().Deliver(ctx, job.ID, event("ev-2", `{}`), limit); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Events().Deliver(ctx, job.ID, event("ev-3", `{}`), limit); !errors.Is(err, store.ErrLimit) {
		t.Errorf("a third event in the hour: %v, want ErrLimit", err)
	}
	if got, err := db.Events().Deliver(ctx, job.ID, event("ev-1", `{}`), limit); err != nil || got.Run != first.Run {
		t.Errorf("a duplicate at the limit = %+v, %v; want its run", got, err)
	}
}

// Events wait for room as a schedule's slots do, MaxWaitingEvents of them at
// most: one more is refused and not remembered, so the same event sent again
// starts its run once there is room. Waiting events take none of the room a
// person's own runs have.
func TestEventsWaitForRoomUpToABound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	db.SetLimits(store.Limits{RunsPerJob: 1, RunsPerPerson: 1})
	job := eventJob(t, db, true)
	limit := store.EventLimit{Runs: 10 * store.MaxWaitingEvents, Per: time.Hour}
	for i := range store.MaxWaitingEvents {
		if _, err := db.Events().Deliver(ctx, job.ID, event(fmt.Sprint("ev-", i), `{}`), limit); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
	}
	late := event("ev-late", `{}`)
	if got, err := db.Events().Deliver(ctx, job.ID, late, limit); !errors.Is(err, store.ErrEventsWaiting) {
		t.Fatalf("one more event than may wait = %+v, %v; want ErrEventsWaiting", got, err)
	}
	if got, err := db.Events().Deliver(ctx, job.ID, event("ev-0", `{}`), limit); err != nil || !got.Duplicate {
		t.Errorf("an event already taken, sent again while full = %+v, %v; want its run", got, err)
	}
	if _, err := db.Jobs().RequestRun(ctx, model.Actor{Person: "alice"}, job.ID, nil); err != nil {
		t.Errorf("a run by hand while events wait: %v", err)
	}
	runs, err := db.Jobs().Runs(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	started := runs[len(runs)-1]
	started.Handle, started.Outcome = "run-0", model.RunOutcomeRunning
	if _, err := db.Jobs().RecordRun(ctx, started); err != nil {
		t.Fatal(err)
	}
	if got, err := db.Events().Deliver(ctx, job.ID, late, limit); err != nil || got.Duplicate {
		t.Errorf("the refused event again with room = %+v, %v; want a new run", got, err)
	}
}

// A paused copy takes no event, with a schedule or without one, and does not
// remember it: sent again once the copy is resumed, it starts its run.
func TestAPausedCopyTakesNoEvent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, pause := range map[string]func(*model.JobSpec, bool){
		"on a schedule": func(s *model.JobSpec, paused bool) {
			s.Schedule = &model.JobSchedule{Cron: "0 8 * * *", TimeZone: "UTC", Paused: paused}
		},
		"with no schedule": func(s *model.JobSpec, paused bool) { s.Paused = paused },
	} {
		db := storetest.New(t)
		job := eventJob(t, db, true)
		set := func(paused bool) {
			t.Helper()
			var err error
			if job, err = db.Jobs().UpdateSpec(ctx, model.Actor{Person: "alice"}, job.ID, job.Version, func(j *model.Job) error {
				pause(&j.Spec, paused)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.Events().Deliver(ctx, job.ID, event("ev-0", `{}`), roomy); err != nil {
			t.Fatal(err)
		}
		set(true)
		if got, err := db.Events().Deliver(ctx, job.ID, event("ev-1", `{}`), roomy); !errors.Is(err, store.ErrPaused) {
			t.Errorf("%s: an event to a paused copy = %+v, %v; want ErrPaused", name, got, err)
		}
		if got, err := db.Events().Deliver(ctx, job.ID, event("ev-0", `{}`), roomy); err != nil || !got.Duplicate {
			t.Errorf("%s: an event already taken = %+v, %v; want its run", name, got, err)
		}
		set(false)
		if got, err := db.Events().Deliver(ctx, job.ID, event("ev-1", `{}`), roomy); err != nil || got.Duplicate {
			t.Errorf("%s: the event again once resumed = %+v, %v; want a new run", name, got, err)
		}
	}
}

// A sender tries an event again for days: one taken more than three days ago
// is still known.
func TestAnEventIsRememberedForDays(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := eventJob(t, db, true)
	first, err := db.Events().Deliver(ctx, job.ID, event("ev-1", `{}`), roomy)
	if err != nil {
		t.Fatal(err)
	}
	lastTry := 76 * time.Hour // of the retry schedule Standard Webhooks suggests
	if _, err := db.DB().ExecContext(ctx, "UPDATE workflow_event_deliveries SET created_at = created_at - $1", lastTry.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	if got, err := db.Events().Deliver(ctx, job.ID, event("ev-1", `{}`), roomy); err != nil || !got.Duplicate || got.Run != first.Run {
		t.Errorf("the last try = %+v, %v; want the duplicate of %s", got, err, first.Run)
	}
}

// Pruning finished runs forgets neither an event already delivered nor the
// runs events started within the limit's time: the same id stays one run
// and the limit still holds once the runs are gone.
func TestPrunedRunsKeepEventsDeliveredAndCounted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := eventJob(t, db, true)
	limit := store.EventLimit{Runs: 2, Per: time.Hour}
	first, err := db.Events().Deliver(ctx, job.ID, event("ev-1", `{}`), limit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Events().Deliver(ctx, job.ID, event("ev-2", `{}`), limit); err != nil {
		t.Fatal(err)
	}
	runs, err := db.Jobs().Runs(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		r.StartTime, r.FinishTime, r.Outcome = time.Now(), time.Now(), model.RunOutcomeSucceeded
		if _, err := db.Jobs().RecordRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := db.Jobs().PruneRuns(ctx, model.Actor{System: model.SystemController}, job.ID, 0, nil); err != nil || n != 2 {
		t.Fatalf("PruneRuns = %d, %v; want 2", n, err)
	}
	if got, err := db.Events().Deliver(ctx, job.ID, event("ev-1", `{}`), roomy); err != nil || !got.Duplicate || got.Run != first.Run {
		t.Errorf("ev-1 again after its run was pruned = %+v, %v; want the duplicate of %s", got, err, first.Run)
	}
	if _, err := db.Events().Deliver(ctx, job.ID, event("ev-3", `{}`), limit); !errors.Is(err, store.ErrLimit) {
		t.Errorf("a third event in the hour after pruning: %v, want ErrLimit", err)
	}
}

// A copy's address is made with a secret shown once and stored sealed; one
// an API token made waits for its owner, who turns on the address they saw;
// removing it ends it.
func TestACopysEventAddress(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := eventJob(t, db, true)
	alice := model.Actor{Person: "alice"}
	if _, err := db.Events().Hook(ctx, job.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("before any address: %v, want ErrNotFound", err)
	}
	first, _, err := db.Events().SetHook(ctx, alice, job.ID, false, time.Hour)
	if err != nil || first.ID == "" || first.Approved {
		t.Fatalf("SetHook = %+v, %v", first, err)
	}
	waiting, secret, err := db.Events().SetHook(ctx, alice, job.ID, false, time.Hour)
	if err != nil || waiting.ID == first.ID || waiting.Approved {
		t.Fatalf("made again while it waits = %+v, %v; want another address, so the owner turns on the one they saw", waiting, err)
	}
	if _, _, err := db.Events().ByHook(ctx, waiting.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an address waiting for its owner resolves: %v", err)
	}
	if err := db.Events().ApproveHook(ctx, alice, job.ID, first.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("approving an address replaced meanwhile: %v, want ErrNotFound", err)
	}
	if err := db.Events().ApproveHook(ctx, alice, job.ID, waiting.ID); err != nil {
		t.Fatal(err)
	}
	jobID, got, err := db.Events().ByHook(ctx, waiting.ID)
	if err != nil || jobID != job.ID || !slices.Equal(got, []string{secret}) {
		t.Fatalf("ByHook = %q, %v; want the job and the secret", jobID, err)
	}
	if h, err := db.Events().Hook(ctx, job.ID); err != nil || !h.Approved || h.ID != waiting.ID || h.CreatedAt.IsZero() || len(h.OldSecretsUntil) != 0 {
		t.Errorf("Hook = %+v, %v", h, err)
	}
	if err := db.Events().RemoveHook(ctx, alice, job.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.Events().ByHook(ctx, waiting.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a removed address resolves: %v", err)
	}
	if err := db.Events().RemoveHook(ctx, alice, job.ID, true); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("removing it twice: %v, want ErrNotFound", err)
	}
}

// A new secret keeps the address, and each secret before it works for its
// own time, however often a new one is made; the owner may end them at once.
// Nobody but the owner makes one.
func TestANewSecretKeepsTheAddressAndForAWhileTheOldSecrets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := eventJob(t, db, true)
	alice := model.Actor{Person: "alice"}
	h, one, err := db.Events().SetHook(ctx, alice, job.ID, true, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	work := func(when string, want ...string) {
		t.Helper()
		_, got, err := db.Events().ByHook(ctx, h.ID)
		slices.Sort(got)
		slices.Sort(want)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("%s: %d secrets work, %v; want these %d", when, len(got), err, len(want))
		}
	}
	again := func(keep time.Duration) string {
		t.Helper()
		next, secret, err := db.Events().SetHook(ctx, alice, job.ID, true, keep)
		if err != nil || next.ID != h.ID || !next.Approved {
			t.Fatalf("a new secret = %+v, %v; want the same address", next, err)
		}
		return secret
	}
	if _, _, err := db.Events().SetHook(ctx, alice, job.ID, false, time.Hour); !errors.Is(err, store.ErrHookLive) {
		t.Errorf("a token replaces a working secret: %v, want ErrHookLive", err)
	}
	work("after the refusal", one)
	two := again(time.Hour)
	three := again(2 * time.Hour)
	work("made twice", one, two, three)
	if seen, err := db.Events().Hook(ctx, job.ID); err != nil || len(seen.OldSecretsUntil) != 2 || time.Until(seen.OldSecretsUntil[0]) < 90*time.Minute || time.Until(seen.OldSecretsUntil[1]) > time.Hour {
		t.Errorf("Hook = %+v, %v; want until when each old secret works, the last first", seen, err)
	}
	four := again(0)
	work("with one whose time is over", one, two, four)
	if err := db.Events().EndOldSecrets(ctx, alice, job.ID); err != nil {
		t.Fatal(err)
	}
	work("with the old ones ended", four)
	last := four
	want := []string{four}
	for range store.MaxOldEventSecrets {
		last = again(time.Hour)
		want = append(want, last)
	}
	if _, _, err := db.Events().SetHook(ctx, alice, job.ID, true, time.Hour); !errors.Is(err, store.ErrOldSecrets) {
		t.Errorf("one more old secret than are kept: %v, want ErrOldSecrets", err)
	}
	work("after that refusal", want...)
}

// Two new secrets made at once lose none: every secret anybody was shown
// works.
func TestNewSecretsMadeAtOnceAllWork(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := eventJob(t, db, true)
	alice := model.Actor{Person: "alice"}
	h, first, err := db.Events().SetHook(ctx, alice, job.ID, true, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	shown := make(chan string, 4)
	for range cap(shown) {
		go func() {
			_, s, err := db.Events().SetHook(ctx, alice, job.ID, true, time.Hour)
			if err != nil {
				t.Error(err)
			}
			shown <- s
		}()
	}
	want := []string{first}
	for range cap(shown) {
		want = append(want, <-shown)
	}
	_, got, err := db.Events().ByHook(ctx, h.ID)
	slices.Sort(got)
	slices.Sort(want)
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%d secrets work, %v; want the %d shown", len(got), err, len(want))
	}
}

// Moving a copy to another version ends the events that wait for the one it
// leaves, in the same write, with a reason; a run already going stays.
func TestMovingACopyEndsItsWaitingEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := eventJob(t, db, true)
	going, err := db.Events().Deliver(ctx, job.ID, event("ev-going", `{}`), roomy)
	if err != nil {
		t.Fatal(err)
	}
	waits, err := db.Events().Deliver(ctx, job.ID, event("ev-waits", `{"title": "from version 1"}`), roomy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Jobs().RecordRun(ctx, model.Run{ID: going.Run, Handle: "run-0", Outcome: model.RunOutcomeRunning}); err != nil {
		t.Fatal(err)
	}
	move := func(version int64, fn func(*model.Job) error) error {
		_, err := db.Jobs().InstallVersion(ctx, model.Actor{Person: "alice"}, job.ID, job.Version, model.JobInstalled{Workflow: "w-1", Version: version}, fn)
		return err
	}
	if err := move(2, func(*model.Job) error { return errors.New("refused") }); err == nil {
		t.Fatal("moved")
	}
	if r, err := db.Jobs().Run(ctx, waits.Run); err != nil || r.Outcome != "" {
		t.Errorf("after a move that failed: %+v, %v; want it waiting", r, err)
	}
	if err := move(2, func(*model.Job) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if r, err := db.Jobs().Run(ctx, waits.Run); err != nil || r.Outcome != model.RunOutcomeCancelled || r.Reason != string(reasons.RunVersionChanged) || r.FinishTime.IsZero() {
		t.Errorf("the waiting event's run = %+v, %v; want it cancelled with the reason", r, err)
	}
	if r, err := db.Jobs().Run(ctx, going.Run); err != nil || r.Outcome != model.RunOutcomeRunning {
		t.Errorf("the run going = %+v, %v; want it left alone", r, err)
	}
}

// Only a live copy whose version takes events gets an address, and a
// copy deleted afterwards no longer answers at it.
func TestOnlyACopyThatTakesEventsGetsAnAddress(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	alice := model.Actor{Person: "alice"}
	if _, _, err := db.Events().SetHook(ctx, alice, eventJob(t, db, false).ID, true, time.Hour); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a copy without the event trigger: %v, want ErrNotFound", err)
	}
	db2 := storetest.New(t)
	job := eventJob(t, db2, true)
	h, _, err := db2.Events().SetHook(ctx, alice, job.ID, true, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := db2.Jobs().MarkDeleted(ctx, alice, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db2.Events().ByHook(ctx, h.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a deleted copy's address resolves: %v", err)
	}
}
