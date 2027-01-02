package store_test

import (
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// A thread is known for its sender only, for 30 days after its last use, and
// is then forgotten. Its sender is told once, on one event.
func TestSlackThreads(t *testing.T) {
	t.Parallel()
	x := storetest.New(t).SlackThreads()
	now := time.Now()
	one := store.SlackThread{Team: "T1", Channel: "C1", Thread: "1.1", Sender: "U1"}
	known := func(th store.SlackThread, at time.Time) bool {
		t.Helper()
		ok, err := x.Known(ctx, th, at)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	use := func(th store.SlackThread, at time.Time) {
		t.Helper()
		if err := x.Use(ctx, th, at); err != nil {
			t.Fatal(err)
		}
	}
	tell := func(th store.SlackThread, id string, of ...string) bool {
		t.Helper()
		ok, err := x.Tell(ctx, th, append(of, "not-known")[0], id)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if known(one, now) || tell(one, "Ev1") {
		t.Fatal("known before it was used")
	}
	use(one, now)
	if !known(one, now) || !known(one, now.Add(store.SlackThreadsKept)) || known(one, now.Add(store.SlackThreadsKept+time.Second)) {
		t.Error("not known for 30 days")
	}
	for _, other := range []store.SlackThread{
		{Team: "T2", Channel: "C1", Thread: "1.1", Sender: "U1"}, {Team: "T1", Channel: "C2", Thread: "1.1", Sender: "U1"},
		{Team: "T1", Channel: "C1", Thread: "1.2", Sender: "U1"}, {Team: "T1", Channel: "C1", Thread: "1.1", Sender: "U2"},
	} {
		if known(other, now) {
			t.Errorf("%+v is known", other)
		}
	}
	if !tell(one, "Ev1") || !tell(one, "Ev1") || tell(one, "Ev2") {
		t.Error("not told once")
	}
	two := store.SlackThread{Team: "T1", Channel: "C1", Thread: "1.2", Sender: "U1"}
	use(two, now)
	if !tell(two, "Ev1") {
		t.Error("not told in another thread")
	}
	// Another cause is told, one that an answer there ends not.
	if !tell(two, "Ev1", "own-key") || tell(two, "Ev2", "own-key") || x.Answered(ctx, two, "own-key") != nil || tell(two, "Ev2", "own-key") || !tell(two, "Ev2") {
		t.Error("causes are not told apart")
	}
	if err := x.Answered(ctx, two, "own-key"); err != nil {
		t.Fatal(err)
	}
	if tell(one, "Ev2") || !tell(two, "Ev2") || tell(two, "Ev3") {
		t.Error("not told once more after an answer there")
	}
	later := now.Add(20 * 24 * time.Hour)
	use(one, later)
	if !known(one, later.Add(store.SlackThreadsKept)) || tell(one, "Ev2") {
		t.Error("a use did not keep it")
	}
	// Another's use, long after, forgets it with whom it told.
	end := later.Add(store.SlackThreadsKept + time.Second)
	use(store.SlackThread{Team: "T1", Channel: "C1", Thread: "9.9", Sender: "U9"}, end)
	if known(one, later) {
		t.Error("still there")
	}
}

// One message is taken once, whichever of its events comes first; done, too.
func TestASlackMessageIsTakenOnce(t *testing.T) {
	t.Parallel()
	x := storetest.New(t).SlackEvents()
	take := func(id, message string) (string, bool) {
		t.Helper()
		holder, first, err := x.Take(ctx, id, []byte("{}"), store.SlackTurn{Message: message}, time.Now(), time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return holder, first
	}
	holder, first := take("Ev1", "C1/1.1")
	if _, again := take("Ev2", "C1/1.1"); !first || again {
		t.Fatalf("taken %v, then %v", first, again)
	}
	if held, err := x.Done(ctx, "Ev1", holder, time.Now()); err != nil || !held {
		t.Fatal(err)
	}
	if _, again := take("Ev3", "C1/1.1"); again {
		t.Error("taken again once done")
	}
	for id, message := range map[string]string{"Ev4": "C1/1.2", "Ev5": "", "Ev6": ""} {
		if _, first := take(id, message); !first {
			t.Errorf("%s was not taken", id)
		}
	}
}
