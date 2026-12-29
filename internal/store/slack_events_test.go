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
			first, err := ev.Take(ctx, "Ev0001", []byte("body"), now, time.Minute)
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
	if first, err := ev.Take(ctx, "Ev0002", nil, now, time.Minute); err != nil || !first {
		t.Fatalf("another event = %v, %v; want new", first, err)
	}
	if first, err := ev.Take(ctx, "Ev0001", nil, now.Add(store.SlackEventsKept-time.Minute), time.Minute); err != nil || first {
		t.Fatalf("Ev0001 within a day = %v, %v; want seen", first, err)
	}
	if first, err := ev.Take(ctx, "Ev0001", nil, now.Add(store.SlackEventsKept+time.Minute), time.Minute); err != nil || !first {
		t.Fatalf("Ev0001 a day later = %v, %v; want forgotten", first, err)
	}
}

// An event whose hold ran out before it was done is taken again, by one
// caller only, with its body and how often it was tried; one that is done,
// or still held, is not.
func TestAnUnfinishedSlackEventIsTakenAgain(t *testing.T) {
	t.Parallel()
	ev := storetest.New(t).SlackEvents()
	now := time.Now()
	for _, id := range []string{"Ev0001", "Ev0002", "Ev0003"} {
		if _, err := ev.Take(ctx, id, []byte("body of "+id), now, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if err := ev.Done(ctx, "Ev0002", now); err != nil {
		t.Fatal(err)
	}
	if err := ev.Hold(ctx, "Ev0003", now.Add(time.Hour)); err != nil {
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
	if len(claimed) != 1 || claimed[0].ID != "Ev0001" || string(claimed[0].Payload) != "body of Ev0001" || claimed[0].Tries != 2 {
		t.Fatalf("claimed %+v, want Ev0001 once, on its second try", claimed)
	}
	// Claimed, it is held again.
	if got, err := ev.Claim(ctx, later, time.Minute, 10); err != nil || len(got) != 0 {
		t.Fatalf("claimed twice: %+v, %v", got, err)
	}
	if err := ev.Done(ctx, "Ev0001", later); err != nil {
		t.Fatal(err)
	}
	if got, err := ev.Claim(ctx, later.Add(time.Hour), time.Minute, 10); err != nil || len(got) != 1 || got[0].ID != "Ev0003" {
		t.Fatalf("after done: %+v, %v; want only Ev0003", got, err)
	}
	// A done event is still remembered: it is not taken again.
	if first, err := ev.Take(ctx, "Ev0001", nil, later, time.Minute); err != nil || first {
		t.Fatalf("done event taken again: %v, %v", first, err)
	}
}
