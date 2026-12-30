package store_test

import (
	"errors"
	"maps"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// Of many presses at once one is taken, of its own person; once it ended,
// no other is, and what it said is gone.
func TestASlackPostIsPressedOnce(t *testing.T) {
	t.Parallel()
	x := storetest.New(t).SlackPosts()
	now := time.Now()
	if _, err := x.Add(ctx, "p1", "alice", []byte("hello"), now); err != nil {
		t.Fatal(err)
	}
	// Kept as it was first shown.
	if p, err := x.Add(ctx, "p1", "alice", []byte("other"), now); err != nil || string(p.Post) != "hello" {
		t.Fatalf("added again: %+v, %v", p, err)
	}
	if _, err := x.Get(ctx, "p1", "bob"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob reads it: %v", err)
	}
	if ok, err := x.Press(ctx, "p1", "bob", "c", now, now); err != nil || ok {
		t.Fatalf("bob presses it: %v, %v", ok, err)
	}
	var taken atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if ok, err := x.Press(ctx, "p1", "alice", "c", now, now.Add(time.Minute)); err != nil {
				t.Error(err)
			} else if ok {
				taken.Add(1)
			}
		})
	}
	wg.Wait()
	if taken.Load() != 1 {
		t.Fatalf("%d presses taken, want 1", taken.Load())
	}
	if ok, err := x.Send(ctx, "p1"); err != nil || !ok {
		t.Fatalf("send: %v, %v", ok, err)
	}
	if ok, err := x.Send(ctx, "p1"); err != nil || ok {
		t.Fatalf("sent twice: %v, %v", ok, err)
	}
	if ok, err := x.End(ctx, "p1", "alice", store.SlackPostSending, map[string]any{"outcome": "posted"}); err != nil || !ok {
		t.Fatalf("end: %v, %v", ok, err)
	}
	// Also long after.
	p, err := x.Add(ctx, "p1", "alice", []byte("hello"), now.Add(2*store.SlackPostsKept))
	if err != nil || p.State != store.SlackPostEnded || len(p.Post) != 0 {
		t.Fatalf("ended: %+v, %v", p, err)
	}
	if ok, err := x.Press(ctx, "p1", "alice", "c", now, now); err != nil || ok {
		t.Fatalf("pressed again: %v, %v", ok, err)
	}
}

// A press whose gateway stopped is taken up by one other, once its hold ran
// out or was given up; one that waits for its person is not.
func TestAPressedSlackPostIsTakenUpAgain(t *testing.T) {
	t.Parallel()
	x := storetest.New(t).SlackPosts()
	now := time.Now()
	for _, id := range []string{"p1", "p2"} {
		if _, err := x.Add(ctx, id, "alice", []byte("hello"), now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := x.Press(ctx, "p1", "alice", "c", now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	claim := func(at time.Time, want int) {
		t.Helper()
		got, err := x.Claim(ctx, at, at.Add(time.Minute), 10)
		if err != nil || len(got) != want || want == 1 && (got[0].ID != "p1" || got[0].Card != "c") {
			t.Fatalf("claimed %+v, %v; want %d", got, err, want)
		}
	}
	claim(now, 0)
	claim(now.Add(2*time.Minute), 1)
	claim(now.Add(2*time.Minute), 0)
	if err := x.Release(ctx, "p1"); err != nil {
		t.Fatal(err)
	}
	claim(now.Add(2*time.Minute), 1)
	if err := x.Reopen(ctx, "p1", "alice", false, nil); err != nil {
		t.Fatal(err)
	}
	claim(now.Add(time.Hour), 0)
	if ok, err := x.Press(ctx, "p1", "alice", "c", now, now); err != nil || !ok {
		t.Fatalf("pressed after a failure: %v, %v", ok, err)
	}
}

// What became of a press, and a cancel, is audited once, by the person,
// with what the caller says of it; a change that is not made is not.
func TestSlackPostsAreAudited(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	x := s.SlackPosts()
	now := time.Now()
	for _, id := range []string{"p1", "p2"} {
		if _, err := x.Add(ctx, id, "alice", []byte("the text"), now); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := x.Cancel(ctx, "p1", "bob", false, nil); err != nil || ok {
		t.Fatalf("bob cancels it: %v, %v", ok, err)
	}
	if ok, err := x.Cancel(ctx, "p1", "alice", false, map[string]any{"channel": "C1"}); err != nil || !ok {
		t.Fatalf("cancel: %v, %v", ok, err)
	}
	if ok, err := x.Cancel(ctx, "p1", "alice", false, nil); err != nil || ok {
		t.Fatalf("canceled twice: %v, %v", ok, err)
	}
	if _, err := x.Press(ctx, "p2", "alice", "c", now, now); err != nil {
		t.Fatal(err)
	}
	if err := x.Reopen(ctx, "p2", "alice", false, map[string]any{"outcome": "refused"}); err != nil {
		t.Fatal(err)
	}
	// Forgotten, it can be added again.
	if ok, err := x.Cancel(ctx, "p2", "alice", true, map[string]any{}); err != nil || !ok {
		t.Fatalf("cancel: %v, %v", ok, err)
	}
	if _, err := x.Get(ctx, "p2", "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("still there: %v", err)
	}
	events, err := s.Audit().Page(ctx, store.AuditFilter{ObjectKind: "slack_post"}, store.AuditCursor{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, e := range events {
		if e.Actor != "alice" || e.ObjectOwner != "alice" {
			t.Errorf("event %+v", e)
		}
		got[e.Action+" "+e.ObjectID+" "+string(e.Detail)]++
	}
	want := map[string]int{`slack_post.cancel p1 {"channel":"C1"}`: 1, `slack_post.post p2 {"outcome":"refused"}`: 1, "slack_post.cancel p2 {}": 1}
	if !maps.Equal(got, want) {
		t.Errorf("audited %v, want %v", got, want)
	}
}

// A share is kept as pressed by the first of many presses, for its place; one
// that failed is forgotten, so that the next press may be for another.
func TestASharedSlackPostIsTakenOnce(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	x := s.SlackPosts()
	now := time.Now()
	if _, err := x.Add(ctx, "old", "alice", []byte("hello"), now.Add(-2*store.SlackPostsKept)); err != nil {
		t.Fatal(err)
	}
	var taken atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if ok, err := x.AddPressed(ctx, "p1", "alice", []byte("in the thread"), "c", now, now.Add(time.Minute)); err != nil {
				t.Error(err)
			} else if ok {
				taken.Add(1)
			}
		})
	}
	wg.Wait()
	if _, err := x.Get(ctx, "old", "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("one that waited too long is still there: %v", err)
	}
	p, err := x.Get(ctx, "p1", "alice")
	if err != nil || taken.Load() != 1 || p.State != store.SlackPostPressed || p.Card != "c" || p.PressedAt.IsZero() {
		t.Fatalf("%d presses taken, kept %+v, %v", taken.Load(), p, err)
	}
	if got, err := x.Claim(ctx, now.Add(2*time.Minute), now.Add(3*time.Minute), 10); err != nil || len(got) != 1 {
		t.Fatalf("claimed %+v, %v", got, err)
	}
	if err := x.Reopen(ctx, "p1", "alice", true, map[string]any{"outcome": "refused"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := x.AddPressed(ctx, "p1", "alice", []byte("in the channel"), "c", now, now); err != nil || !ok {
		t.Fatalf("pressed after a failure: %v, %v", ok, err)
	}
	if p, err := x.Get(ctx, "p1", "alice"); err != nil || string(p.Post) != "in the channel" {
		t.Fatalf("kept %+v, %v", p, err)
	}
	if ok, err := x.End(ctx, "p1", "alice", store.SlackPostPressed, nil); err != nil || !ok {
		t.Fatalf("end: %v, %v", ok, err)
	}
	if ok, err := x.AddPressed(ctx, "p1", "alice", []byte("again"), "c", now.Add(2*store.SlackPostsKept), now); err != nil || ok {
		t.Fatalf("pressed once it ended: %v, %v", ok, err)
	}
	events, err := s.Audit().Page(ctx, store.AuditFilter{ObjectKind: "slack_post"}, store.AuditCursor{}, 10)
	if err != nil || len(events) != 2 {
		t.Errorf("audited %+v, %v", events, err)
	}
}
