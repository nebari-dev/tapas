package store_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// An event id is new once, across callers at the same time; a day later it
// is forgotten.
func TestSlackEventsAreSeenOnce(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	ev := s.SlackEvents()
	now := time.Now()
	var firsts atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			_, first, err := ev.Take(ctx, "Ev0001", []byte("body"), now, time.Minute)
			if err != nil {
				t.Error(err)
			}
			if first {
				firsts.Add(1)
			}
		})
	}
	wg.Wait()
	if firsts.Load() != 1 {
		t.Fatalf("Ev0001 was new to %d callers, want 1", firsts.Load())
	}
	if _, first, err := ev.Take(ctx, "Ev0002", nil, now, time.Minute); err != nil || !first {
		t.Fatalf("another event = %v, %v; want new", first, err)
	}
	if _, first, err := ev.Take(ctx, "Ev0001", nil, now.Add(store.SlackEventsKept-time.Minute), time.Minute); err != nil || first {
		t.Fatalf("Ev0001 within a day = %v, %v; want seen", first, err)
	}
	if _, first, err := ev.Take(ctx, "Ev0001", nil, now.Add(store.SlackEventsKept+time.Minute), time.Minute); err != nil || !first {
		t.Fatalf("Ev0001 a day later = %v, %v; want forgotten", first, err)
	}
}

// An event whose hold ran out before it was done is taken again, by one
// caller only, with its body, how often it was tried and whether it was
// asked; one that is done, or still held, is not. Only its holder renews
// it or finishes it: one that lost it learns so.
func TestAnUnfinishedSlackEventIsTakenAgain(t *testing.T) {
	t.Parallel()
	ev := storetest.New(t).SlackEvents()
	now := time.Now()
	holders := map[string]string{}
	for _, id := range []string{"Ev0001", "Ev0002", "Ev0003"} {
		h, _, err := ev.Take(ctx, id, []byte("body of "+id), now, time.Minute)
		if err != nil || h == "" {
			t.Fatal(h, err)
		}
		holders[id] = h
	}
	if err := ev.Done(ctx, "Ev0002", holders["Ev0002"], now); err != nil {
		t.Fatal(err)
	}
	if ok, err := ev.Hold(ctx, "Ev0003", holders["Ev0003"], now.Add(time.Hour)); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := ev.Asked(ctx, "Ev0001", holders["Ev0001"], now); err != nil {
		t.Fatal(err)
	}
	if got, err := ev.Claim(ctx, now, time.Minute, 10); err != nil || len(got) != 0 {
		t.Fatalf("while held: %+v, %v", got, err)
	}
	later := now.Add(2 * time.Minute)
	var mu sync.Mutex
	var claimed []store.SlackEvent
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			got, err := ev.Claim(ctx, later, time.Minute, 10)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			claimed = append(claimed, got...)
			mu.Unlock()
		})
	}
	wg.Wait()
	if len(claimed) != 1 || claimed[0].ID != "Ev0001" || string(claimed[0].Payload) != "body of Ev0001" || claimed[0].Tries != 2 ||
		!claimed[0].Asked || claimed[0].Holder == "" || claimed[0].Holder == holders["Ev0001"] {
		t.Fatalf("claimed %+v, want Ev0001 once, on its second try, asked, by a new holder", claimed)
	}
	// The holder that lost it can neither renew it nor finish it.
	if ok, err := ev.Hold(ctx, "Ev0001", holders["Ev0001"], later.Add(time.Hour)); err != nil || ok {
		t.Fatalf("the old holder renewed it: %v, %v", ok, err)
	}
	if err := ev.Done(ctx, "Ev0001", holders["Ev0001"], later); err != nil {
		t.Fatal(err)
	}
	if got, err := ev.Claim(ctx, later, time.Minute, 10); err != nil || len(got) != 0 {
		t.Fatalf("claimed twice: %+v, %v", got, err)
	}
	if err := ev.Done(ctx, "Ev0001", claimed[0].Holder, later); err != nil {
		t.Fatal(err)
	}
	if got, err := ev.Claim(ctx, later.Add(time.Hour), time.Minute, 10); err != nil || len(got) != 1 || got[0].ID != "Ev0003" || got[0].Asked {
		t.Fatalf("after done: %+v, %v; want only Ev0003, not asked", got, err)
	}
	// A done event is still remembered: it is not taken again.
	if _, first, err := ev.Take(ctx, "Ev0001", nil, later, time.Minute); err != nil || first {
		t.Fatalf("done event taken again: %v, %v", first, err)
	}
}

// A holder that stops hands its event on: it is claimed at once, with what
// the holder kept of its work, and the try given up does not count. One
// that no longer holds it changes nothing.
func TestAReleasedSlackEventIsTakenAtOnceWithItsProgress(t *testing.T) {
	t.Parallel()
	ev := storetest.New(t).SlackEvents()
	now := time.Now()
	holder, _, err := ev.Take(ctx, "Ev0001", []byte("body"), now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for who, progress := range map[string]string{holder: "half way", "someone else": "wrong"} {
		if err := ev.Keep(ctx, "Ev0001", who, []byte(progress)); err != nil {
			t.Fatal(err)
		}
	}
	if err := ev.Release(ctx, "Ev0001", "someone else"); err != nil {
		t.Fatal(err)
	}
	if got, err := ev.Claim(ctx, now, time.Minute, 10); err != nil || len(got) != 0 {
		t.Fatalf("released by another: %+v, %v", got, err)
	}
	if err := ev.Release(ctx, "Ev0001", holder); err != nil {
		t.Fatal(err)
	}
	got, err := ev.Claim(ctx, now, time.Minute, 10)
	if err != nil || len(got) != 1 || string(got[0].Progress) != "half way" || got[0].Tries != 1 {
		t.Fatalf("claimed %+v, %v; want it at once, on its first try, half way", got, err)
	}
}
