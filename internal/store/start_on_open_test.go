package store_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

var bob = model.Actor{Person: "bob"}

// idleStopped is alice's app "lab", stopped by the idle check.
func idleStopped(t *testing.T, s *store.Store) model.App {
	t.Helper()
	in := newApp("alice", "lab")
	in.IdleStopMinutes = 30
	created, err := s.Apps().Create(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	stopped, err := s.Apps().StopIdle(ctx, created.ID, created.Version)
	if err != nil {
		t.Fatal(err)
	}
	return stopped
}

// Someone opening an app the idle check stopped starts it; the audit log
// names them, and the app says when it was started that way.
func TestStartOnOpenStartsAnIdleAppAndRecordsWho(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := idleStopped(t, s)
	got, err := s.Apps().StartOnOpen(ctx, bob, app.ID, app.Version)
	if err != nil {
		t.Fatal(err)
	}
	if got.Paused || got.StoppedIdleAfter != 0 || got.StartedOnOpenAt.IsZero() {
		t.Fatalf("after StartOnOpen: paused %v, stopped idle after %d, started on open at %v", got.Paused, got.StoppedIdleAfter, got.StartedOnOpenAt)
	}
	events, err := s.Audit().Page(ctx, store.AuditFilter{Action: "app.start_on_open"}, store.AuditCursor{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Actor != "bob" || events[0].ObjectID != app.ID || events[0].ObjectOwner != "alice" {
		t.Fatalf("audit: %+v", events)
	}
}

// An app a person stopped, or one that runs, is not started by opening it.
func TestStartOnOpenLeavesOtherAppsAlone(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	running := createApp(t, s, "alice", "running")
	stopped, err := s.Apps().UpdateSpec(ctx, alice, createApp(t, s, "alice", "stopped").ID, 1, func(a *model.App) error {
		a.Paused = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, app := range []model.App{running, stopped} {
		if _, err := s.Apps().StartOnOpen(ctx, bob, app.ID, app.Version); !errors.Is(err, store.ErrConflict) {
			t.Errorf("%s: err = %v, want ErrConflict", app.Name, err)
		}
		if got, _ := s.Apps().Get(ctx, app.ID); got.Paused != app.Paused || got.Version != app.Version {
			t.Errorf("%s changed: %+v", app.Name, got)
		}
	}
}

// The owner's cap on running apps holds as it does for the owner's own start.
func TestStartOnOpenCountsAgainstTheOwnersRunningApps(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := idleStopped(t, s)
	createApp(t, s, "alice", "other")
	s.SetLimits(store.Limits{RunningApps: 1})
	_, err := s.Apps().StartOnOpen(ctx, bob, app.ID, app.Version)
	wantLimit(t, err, store.LimitRunningApps, 1)
}

// Two people opening the app at once start it once.
func TestStartOnOpenTwiceAtOnceStartsOnce(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := idleStopped(t, s)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, who := range []model.Actor{bob, {Person: "carol"}} {
		wg.Go(func() { _, errs[i] = s.Apps().StartOnOpen(ctx, who, app.ID, app.Version) })
	}
	wg.Wait()
	var ok int
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, store.ErrConflict):
			t.Fatal(err)
		}
	}
	events, err := s.Audit().Page(ctx, store.AuditFilter{Action: "app.start_on_open"}, store.AuditCursor{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if ok != 1 || len(events) != 1 {
		t.Fatalf("%d starts succeeded, %d recorded", ok, len(events))
	}
}

// Any later change to the app ends what the start on open says: a restart
// afterwards is not that start.
func TestAnotherChangeEndsTheStartOnOpen(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := idleStopped(t, s)
	started, err := s.Apps().StartOnOpen(ctx, bob, app.ID, app.Version)
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := s.Apps().UpdateSpec(ctx, alice, app.ID, started.Version, func(a *model.App) error {
		a.RestartRequestedAt = started.StartedOnOpenAt
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !restarted.StartedOnOpenAt.IsZero() {
		t.Fatalf("still started on open at %v", restarted.StartedOnOpenAt)
	}
}

// An app of a channel started by opening it is still the channel's, with its
// files fixed: without either it would run with its owner's home.
func TestStartOnOpenKeepsTheAppsChannel(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	in := newApp("alice", "board")
	in.IdleStopMinutes, in.Sharing = 30, model.Sharing{Access: model.AccessSignedIn}
	in.Channel, in.FixedFiles = ensureChannel(t, s, "alice", "T1/C1").ID, "copy-1"
	created, err := s.Apps().Create(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	stopped, err := s.Apps().StopIdle(ctx, created.ID, created.Version)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apps().StartOnOpen(ctx, bob, stopped.ID, stopped.Version); err != nil {
		t.Fatal(err)
	}
	got, err := s.Apps().Get(ctx, stopped.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Paused || got.StartedOnOpenAt.IsZero() || got.Channel != in.Channel || got.FixedFiles != in.FixedFiles || got.Template != in.Template {
		t.Fatalf("after the start: %+v", got)
	}
	if c, err := s.Channels().Get(ctx, in.Channel); err != nil || c.Closed() {
		t.Fatalf("a visitor starting the app closed its channel: %+v, %v", c, err)
	}
}
