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
		wg.Add(1)
		go func() {
			defer wg.Done()
			first, err := ev.First(ctx, "Ev0001", now)
			if err != nil {
				t.Error(err)
			}
			if first {
				firsts.Add(1)
			}
		}()
	}
	wg.Wait()
	if firsts.Load() != 1 {
		t.Fatalf("Ev0001 was new to %d callers, want 1", firsts.Load())
	}
	if first, err := ev.First(ctx, "Ev0002", now); err != nil || !first {
		t.Fatalf("another event = %v, %v; want new", first, err)
	}
	if first, err := ev.First(ctx, "Ev0001", now.Add(store.SlackEventsKept-time.Minute)); err != nil || first {
		t.Fatalf("Ev0001 within a day = %v, %v; want seen", first, err)
	}
	if first, err := ev.First(ctx, "Ev0001", now.Add(store.SlackEventsKept+time.Minute)); err != nil || !first {
		t.Fatalf("Ev0001 a day later = %v, %v; want forgotten", first, err)
	}
}
