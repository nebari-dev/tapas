package store_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// A file is kept for its person's conversation alone, at most ten there, for
// its time, until it is saved, or the conversation or the person goes.
func TestSlackFiles(t *testing.T) {
	t.Parallel()
	x := storetest.New(t).SlackFiles()
	now := time.Now()
	const kept = 24 * time.Hour
	keep := func(person, conversation, file string, at time.Time) {
		t.Helper()
		if err := x.Keep(ctx, store.SlackFile{Conversation: conversation, File: file, Person: person, Channel: "C1", Sharer: "U3"}, at, at.Add(kept)); err != nil {
			t.Fatal(err)
		}
	}
	in := func(person, conversation string, at time.Time) (ids []string) {
		t.Helper()
		files, err := x.In(ctx, person, conversation, at)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if f.Channel != "C1" || f.Sharer != "U3" || f.Person != person || f.Conversation != conversation {
				t.Errorf("got %+v", f)
			}
			ids = append(ids, f.File)
		}
		return ids
	}
	keep("alice", "a1", "F2", now)
	keep("alice", "a1", "F1", now.Add(time.Second))
	keep("alice", "a1", "F2", now.Add(time.Hour))
	keep("alice", "a2", "F1", now)
	keep("bob", "b1", "F1", now)
	if got := in("alice", "a1", now); !slices.Equal(got, []string{"F2", "F1"}) {
		t.Errorf("kept %q", got)
	}
	if got := in("bob", "a1", now); got != nil {
		t.Errorf("another person's: %q", got)
	}
	if err := x.Forget(ctx, "bob", "a1", "F2"); err != nil {
		t.Fatal(err)
	}
	if err := x.Forget(ctx, "alice", "a1", "F1"); err != nil {
		t.Fatal(err)
	}
	if got := in("alice", "a1", now); !slices.Equal(got, []string{"F2"}) {
		t.Errorf("after one was saved: %q", got)
	}
	for i := range 15 {
		keep("alice", "a3", fmt.Sprintf("F1%02d", i), now)
	}
	if got := in("alice", "a3", now); len(got) != store.SlackFilesMost {
		t.Errorf("kept %d in one conversation", len(got))
	}
	if got := in("alice", "a1", now.Add(kept+2*time.Second)); got != nil {
		t.Errorf("too old: %q", got)
	}
	if err := x.DeleteIn(ctx, "alice", "a3"); err != nil {
		t.Fatal(err)
	}
	if a3, a2 := in("alice", "a3", now), in("alice", "a2", now); a3 != nil || len(a2) != 1 {
		t.Errorf("conversation deleted: %q, another's %q", a3, a2)
	}
	if err := x.DeleteFor(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if a, b := in("alice", "a2", now), in("bob", "b1", now); a != nil || len(b) != 1 {
		t.Errorf("person removed: %q, another's %q", a, b)
	}
	// Keeping one forgets those too old for good.
	keep("alice", "a1", "F9", now.Add(kept+2*time.Second))
	if got := in("bob", "b1", now); got != nil {
		t.Errorf("not swept: %q", got)
	}
}
