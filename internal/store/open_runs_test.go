package store_test

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// A run is open until its app asks for something private; that is kept, by
// what was asked for first, and nothing opens it again.
func TestARunThatTurnedPrivateStaysPrivate(t *testing.T) {
	t.Parallel()
	runs, now := storetest.New(t).OpenRuns(), time.Now()
	open := func(conversation string, at time.Time) bool {
		t.Helper()
		r, err := runs.Get(ctx, conversation)
		if err != nil {
			t.Fatal(err)
		}
		return r.Open(at)
	}
	for conversation, app := range map[string]string{"c1": "ns/alice", "c2": "ns/alice", "c3": "ns/bob"} {
		if err := runs.Open(ctx, conversation, app, now); err != nil {
			t.Fatal(err)
		}
	}
	if kept, live, err := runs.Any(ctx, "ns/alice", now); err != nil || !kept || !live || !open("c1", now) {
		t.Fatalf("not open: %v %v %v", kept, live, err)
	}
	if err := runs.End(ctx, "c2", now); err != nil {
		t.Fatal(err)
	}
	for _, needs := range []string{"Google Calendar (list events)", "GitHub (search code)"} {
		if err := runs.Private(ctx, "ns/alice", needs, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := runs.Open(ctx, "c1", "ns/alice", now); err != nil {
		t.Fatal(err)
	}
	r, _ := runs.Get(ctx, "c1")
	if open("c1", now) || r.Needs != "Google Calendar (list events)" {
		t.Errorf("c1 is %+v", r)
	}
	if kept, live, _ := runs.Any(ctx, "ns/alice", now); kept || live {
		t.Error("the app still has an open run")
	}
	// c2 had ended: what was read since is not for the channel either.
	if err := runs.Open(ctx, "c2", "ns/alice", now); err != nil {
		t.Fatal(err)
	}
	if r, _ := runs.Get(ctx, "c2"); r.Open(now) || r.Needs != "what you asked for in private since" {
		t.Errorf("c2 is %+v", r)
	}
	if !open("c3", now) {
		t.Error("another person's run turned private")
	}
	// One no gateway ended is not open for ever.
	if open("c3", now.Add(store.OpenRunFor)) {
		t.Error("open after its time")
	}
	if _, err := runs.Get(ctx, "c9"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown run: %v", err)
	}
}

// One that was answered with nothing private in it goes on in the open when
// it is asked again, and not one that turned private after.
func TestAnAnsweredRunIsOpenAgain(t *testing.T) {
	t.Parallel()
	runs, now := storetest.New(t).OpenRuns(), time.Now()
	for _, private := range []bool{false, true} {
		if err := runs.Open(ctx, "c1", "ns/alice", now); err != nil {
			t.Fatal(err)
		}
		if err := runs.End(ctx, "c1", now); err != nil {
			t.Fatal(err)
		}
		if kept, live, err := runs.Any(ctx, "ns/alice", now); err != nil || !kept || live {
			t.Errorf("ended: kept %v, live %v, %v", kept, live, err)
		}
		if private {
			if err := runs.PrivateRun(ctx, "c1", "", now); err != nil {
				t.Fatal(err)
			}
		}
		now = now.Add(24 * time.Hour)
		if err := runs.Open(ctx, "c1", "ns/alice", now); err != nil {
			t.Fatal(err)
		}
		if r, err := runs.Get(ctx, "c1"); err != nil || r.Open(now) == private || r.Private() != private {
			t.Errorf("private %v: %+v %v", private, r, err)
		}
	}
}

func TestARunIsFoundWhereItGoesOn(t *testing.T) {
	t.Parallel()
	runs, now := storetest.New(t).OpenRuns(), time.Now()
	if err := runs.Open(ctx, "c1", "ns/alice", now); err != nil {
		t.Fatal(err)
	}
	if err := runs.PrivateRun(ctx, "c1", "this thread", now); err != nil {
		t.Fatal(err)
	}
	if err := runs.Moved(ctx, "c1", "D0001", "1.2"); err != nil {
		t.Fatal(err)
	}
	if got, err := runs.At(ctx, "D0001", "1.2"); err != nil || got != "c1" {
		t.Errorf("found %q, %v", got, err)
	}
	if got, err := runs.At(ctx, "D0001", "9.9"); err != nil || got != "" {
		t.Errorf("found %q, %v", got, err)
	}
}

// Every replica has the same key for an app, and no two apps have one.
func TestAnAppsBridgeKeyStays(t *testing.T) {
	t.Parallel()
	runs := storetest.New(t).OpenRuns()
	had := map[string]string{}
	for _, app := range []string{"ns/alice", "ns/bob", "ns/alice", "ns/bob"} {
		got, err := runs.BridgeKey(ctx, app)
		if err != nil || len(got) < 20 || had[app] != "" && had[app] != got {
			t.Fatalf("%s: %q after %q, %v", app, got, had[app], err)
		}
		had[app] = got
	}
	if had["ns/alice"] == had["ns/bob"] {
		t.Error("two apps share a key")
	}
}

// The way back that the admin guide gives leaves the database as the version
// before knows it, and the next upgrade brings it up to date again.
func TestTheGuidesWayBackWorks(t *testing.T) {
	t.Parallel()
	guide, err := os.ReadFile("../../site/src/content/docs/admin/upgrades.mdx")
	if err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(string(guide), "```sql\n")
	statements, _, ok := strings.Cut(after, "```")
	if !ok {
		t.Fatal("the guide has no SQL")
	}
	s := storetest.New(t)
	if err := s.OpenRuns().Open(ctx, "c1", "ns/alice", time.Now()); err != nil {
		t.Fatal(err)
	}
	for q := range strings.SplitSeq(strings.TrimSpace(statements), ";") {
		if q = strings.TrimSpace(q); q != "" {
			storetest.Exec(t, s, q)
		}
	}
	if err := s.Ready(ctx); err == nil || !strings.Contains(err.Error(), "schema at version 74,") {
		t.Errorf("after the way back: %v", err)
	}
	if err := errors.Join(s.Migrate(ctx), s.Ready(ctx)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenRuns().Get(ctx, "c1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a run is on record: %v", err)
	}
}
