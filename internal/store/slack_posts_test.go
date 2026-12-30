package store_test

import (
	"errors"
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
	if ok, err := x.Press(ctx, "p1", "bob", "c", now); err != nil || ok {
		t.Fatalf("bob presses it: %v, %v", ok, err)
	}
	var taken atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if ok, err := x.Press(ctx, "p1", "alice", "c", now.Add(time.Minute)); err != nil {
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
	if ok, err := x.End(ctx, "p1", store.SlackPostSending); err != nil || !ok {
		t.Fatalf("end: %v, %v", ok, err)
	}
	// Also long after.
	p, err := x.Add(ctx, "p1", "alice", []byte("hello"), now.Add(2*store.SlackPostsKept))
	if err != nil || p.State != store.SlackPostEnded || len(p.Post) != 0 {
		t.Fatalf("ended: %+v, %v", p, err)
	}
	if ok, err := x.Press(ctx, "p1", "alice", "c", now); err != nil || ok {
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
	if _, err := x.Press(ctx, "p1", "alice", "c", now.Add(time.Minute)); err != nil {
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
	if err := x.Reopen(ctx, "p1"); err != nil {
		t.Fatal(err)
	}
	claim(now.Add(time.Hour), 0)
	if ok, err := x.Press(ctx, "p1", "alice", "c", now); err != nil || !ok {
		t.Fatalf("pressed after a failure: %v, %v", ok, err)
	}
}
