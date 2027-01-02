package store_test

import (
	"strconv"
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
			_, first, err := ev.Take(ctx, "Ev0001", []byte("body"), store.SlackTurn{}, now, time.Minute)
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
	if _, first, err := ev.Take(ctx, "Ev0002", nil, store.SlackTurn{}, now, time.Minute); err != nil || !first {
		t.Fatalf("another event = %v, %v; want new", first, err)
	}
	if _, first, err := ev.Take(ctx, "Ev0001", nil, store.SlackTurn{}, now.Add(store.SlackEventsKept-time.Minute), time.Minute); err != nil || first {
		t.Fatalf("Ev0001 within a day = %v, %v; want seen", first, err)
	}
	if _, first, err := ev.Take(ctx, "Ev0001", nil, store.SlackTurn{}, now.Add(store.SlackEventsKept+time.Minute), time.Minute); err != nil || !first {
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
		h, _, err := ev.Take(ctx, id, []byte("body of "+id), store.SlackTurn{}, now, time.Minute)
		if err != nil || h == "" {
			t.Fatal(h, err)
		}
		holders[id] = h
	}
	if held, err := ev.Done(ctx, "Ev0002", holders["Ev0002"], now); err != nil || !held {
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
	if held, err := ev.Done(ctx, "Ev0001", holders["Ev0001"], later); err != nil || held {
		t.Fatal(err)
	}
	if got, err := ev.Claim(ctx, later, time.Minute, 10); err != nil || len(got) != 0 {
		t.Fatalf("claimed twice: %+v, %v", got, err)
	}
	if held, err := ev.Done(ctx, "Ev0001", claimed[0].Holder, later); err != nil || !held {
		t.Fatal(err)
	}
	if got, err := ev.Claim(ctx, later.Add(time.Hour), time.Minute, 10); err != nil || len(got) != 1 || got[0].ID != "Ev0003" || got[0].Asked {
		t.Fatalf("after done: %+v, %v; want only Ev0003, not asked", got, err)
	}
	// A done event is still remembered: it is not taken again.
	if _, first, err := ev.Take(ctx, "Ev0001", nil, store.SlackTurn{}, later, time.Minute); err != nil || first {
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
	holder, _, err := ev.Take(ctx, "Ev0001", []byte("body"), store.SlackTurn{}, now, time.Minute)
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

// Of one conversation's messages one has its turn at a time, in the order
// they were taken, whoever holds them; one taken up again keeps its turn.
// A sender has only so many at once.
func TestSlackEventsTakeTurns(t *testing.T) {
	t.Parallel()
	ev := storetest.New(t).SlackEvents()
	now := time.Now()
	holders, senders := map[string]string{}, map[string]string{}
	take := func(id, conversation, sender string, at time.Time) {
		t.Helper()
		h, _, err := ev.Take(ctx, id, []byte("body"), store.SlackTurn{Conversation: conversation, Sender: sender}, at, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		holders[id], senders[id] = h, sender
	}
	begins := func(id string, want bool) {
		t.Helper()
		if got, err := ev.Begin(ctx, id, holders[id], senders[id], 2); err != nil || got != want {
			t.Fatalf("Begin(%s) = %v, %v; want %v", id, got, err, want)
		}
	}
	take("Ev0009", "c1", "alice", now)
	take("Ev0001", "c1", "alice", now.Add(time.Millisecond))
	begins("Ev0001", false)
	begins("Ev0009", true)
	begins("Ev0009", true)
	take("Ev0000", "c1", "alice", now.Add(-time.Millisecond)) // by a gateway whose clock is behind
	begins("Ev0000", false)
	if err := ev.Release(ctx, "Ev0009", holders["Ev0009"]); err != nil {
		t.Fatal(err)
	}
	got, err := ev.Claim(ctx, now, time.Minute, 10)
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	holders["Ev0009"] = got[0].Holder
	begins("Ev0000", false)
	begins("Ev0009", true)
	if held, err := ev.Done(ctx, "Ev0009", holders["Ev0009"], now); err != nil || !held {
		t.Fatal(err)
	}
	begins("Ev0000", true)
	take("Ev0002", "c2", "alice", now)
	begins("Ev0002", true)
	take("Ev0003", "c3", "alice", now)
	begins("Ev0003", false)
	take("Ev0004", "c4", "bob", now)
	begins("Ev0004", true)
	// Not whoever does not hold it.
	take("Ev0005", "c5", "bob", now)
	if ok, err := ev.Begin(ctx, "Ev0005", "someone else", "bob", 2); ok || err != nil {
		t.Fatalf("Begin by another = %v, %v", ok, err)
	}
}

// Two gateways that begin two messages of one conversation at once do not
// both begin.
func TestOneSlackTurnAtATimeUnderARace(t *testing.T) {
	t.Parallel()
	ev := storetest.New(t).SlackEvents()
	now := time.Now()
	for round := range 10 {
		conversation := "c" + strconv.Itoa(round)
		var began atomic.Int32
		var wg sync.WaitGroup
		for i := range 4 {
			wg.Go(func() {
				id := conversation + "-" + strconv.Itoa(i)
				h, _, err := ev.Take(ctx, id, nil, store.SlackTurn{Conversation: conversation, Sender: id}, now, time.Minute)
				if err != nil {
					t.Error(err)
				}
				ok, err := ev.Begin(ctx, id, h, id, 2)
				if err != nil {
					t.Error(err)
				}
				if ok {
					began.Add(1)
				}
			})
		}
		wg.Wait()
		if began.Load() > 1 {
			t.Fatalf("%d began at once", began.Load())
		}
	}
}

// A change has one card: the first event to ask posts it, and may again
// when it is taken up before it recorded the card.
func TestAPlanIsCardedOnce(t *testing.T) {
	t.Parallel()
	ev := storetest.New(t).SlackEvents()
	now := time.Now()
	for i, c := range []struct {
		event string
		want  bool
	}{{"Ev0001", true}, {"Ev0002", false}, {"Ev0001", true}} {
		if got, err := ev.Card(ctx, "p1", c.event, now); err != nil || got != c.want {
			t.Errorf("%d: Card = %v, %v; want %v", i, got, err, c.want)
		}
	}
}

// A message moved to another conversation keeps its turn there, so what
// comes into that one waits for it; one that waits shows on every gateway.
func TestSlackEventsMoveAndWait(t *testing.T) {
	t.Parallel()
	ev := storetest.New(t).SlackEvents()
	now := time.Now()
	take := func(id, conversation string, at time.Time) string {
		t.Helper()
		h, _, err := ev.Take(ctx, id, nil, store.SlackTurn{Conversation: conversation, Sender: "alice"}, at, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	waits := func(want bool) {
		t.Helper()
		if got, err := ev.Waits(ctx, "thread"); err != nil || got != want {
			t.Fatalf("Waits = %v, %v; want %v", got, err, want)
		}
	}
	mention := take("Ev0001", "channel", now)
	if ok, err := ev.Begin(ctx, "Ev0001", mention, "alice", 3); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := ev.Move(ctx, "Ev0001", mention, "thread"); err != nil {
		t.Fatal(err)
	}
	waits(false)
	reply := take("Ev0002", "thread", now.Add(time.Second))
	waits(true)
	if ok, err := ev.Begin(ctx, "Ev0002", reply, "alice", 3); ok || err != nil {
		t.Fatalf("the reply began beside the mention: %v", err)
	}
	if held, err := ev.Done(ctx, "Ev0001", mention, now); err != nil || !held {
		t.Fatal(err)
	}
	if ok, err := ev.Begin(ctx, "Ev0002", reply, "alice", 3); !ok || err != nil {
		t.Fatal(ok, err)
	}
	waits(false)
}

// Nor do more of one sender's messages than the limit, begun at once in
// different conversations.
func TestSlackTurnsOfOneSenderUnderARace(t *testing.T) {
	t.Parallel()
	ev := storetest.New(t).SlackEvents()
	now := time.Now()
	for round := range 10 {
		sender := "s" + strconv.Itoa(round)
		var began atomic.Int32
		var wg sync.WaitGroup
		for i := range 6 {
			id := sender + "-" + strconv.Itoa(i)
			h, _, err := ev.Take(ctx, id, nil, store.SlackTurn{Conversation: id, Sender: sender}, now, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			wg.Go(func() {
				ok, err := ev.Begin(ctx, id, h, sender, 3)
				if err != nil {
					t.Error(err)
				}
				if ok {
					began.Add(1)
				}
			})
		}
		wg.Wait()
		if began.Load() != 3 {
			t.Fatalf("%d began, want 3", began.Load())
		}
	}
}
