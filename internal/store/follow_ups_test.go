package store_test

import (
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func followUp(person, id, title, due string) store.FollowUp {
	return store.FollowUp{
		ID: id, Person: person, Title: title, Owner: "bob", Due: due,
		Meeting: "Weekly sync", MeetingID: "ev-1", AddedBy: `{"app":"pi"}`, CreatedAt: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC),
	}
}

// A person lists only their own items: open ones first, soonest due first,
// then the ones done.
func TestFollowUpsListOwnOpenFirst(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for _, f := range []store.FollowUp{
		followUp("alice", "f-1", "Write the doc", "2026-12-20"),
		followUp("alice", "f-2", "Open the PR", "2026-12-18"),
		followUp("alice", "f-3", "Send the notes", "2026-12-16"),
		followUp("bob", "f-4", "Book the room", "2026-12-17"),
	} {
		if err := s.FollowUps().Create(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	if err := s.FollowUps().Done(ctx, "alice", "f-3", at); err != nil {
		t.Fatal(err)
	}
	got, err := s.FollowUps().List(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, f := range got {
		ids = append(ids, f.ID)
	}
	if want := []string{"f-2", "f-1", "f-3"}; !slices.Equal(ids, want) {
		t.Fatalf("List = %v, want %v", ids, want)
	}
	done := got[2]
	if done.State != store.FollowUpDone || !done.DoneAt.Equal(at) {
		t.Errorf("done item = %+v, want state done at %v", done, at)
	}
	if f := got[0]; f.Title != "Open the PR" || f.Owner != "bob" || f.Meeting != "Weekly sync" || f.MeetingID != "ev-1" || f.AddedBy != `{"app":"pi"}` || f.State != store.FollowUpOpen {
		t.Errorf("open item = %+v", f)
	}
}

// Another person's item is not found, the same as a missing one, and stays
// open.
func TestFollowUpsDoneOnlyOwn(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	if err := s.FollowUps().Create(ctx, followUp("alice", "f-1", "Write the doc", "2026-12-20")); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, tc := range []struct{ person, id string }{{"bob", "f-1"}, {"alice", "f-9"}} {
		if err := s.FollowUps().Done(ctx, tc.person, tc.id, now); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Done(%s, %s) = %v, want ErrNotFound", tc.person, tc.id, err)
		}
	}
	got, err := s.FollowUps().List(ctx, "alice")
	if err != nil || len(got) != 1 || got[0].State != store.FollowUpOpen {
		t.Fatalf("List = %+v, %v; want one open item", got, err)
	}
}

// A person holds at most MaxOpenFollowUps open items; done ones do not count.
func TestFollowUpsOpenCap(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for i := range store.MaxOpenFollowUps {
		if err := s.FollowUps().Create(ctx, followUp("alice", "f-"+strconv.Itoa(i), "Item", "2026-12-20")); err != nil {
			t.Fatal(err)
		}
	}
	var limit *store.LimitError
	if err := s.FollowUps().Create(ctx, followUp("alice", "f-over", "Item", "2026-12-20")); !errors.As(err, &limit) {
		t.Fatalf("Create past the cap = %v, want a LimitError", err)
	}
	if err := s.FollowUps().Create(ctx, followUp("bob", "f-bob", "Item", "2026-12-20")); err != nil {
		t.Fatalf("bob is capped by alice's items: %v", err)
	}
	if err := s.FollowUps().Done(ctx, "alice", "f-0", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.FollowUps().Create(ctx, followUp("alice", "f-over", "Item", "2026-12-20")); err != nil {
		t.Fatalf("Create after one is done = %v", err)
	}
}

// The items go with the person: the user-remove path deletes them.
func TestFollowUpsDeleteFor(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for _, f := range []store.FollowUp{followUp("alice", "f-1", "A", "2026-12-20"), followUp("bob", "f-2", "B", "2026-12-20")} {
		if err := s.FollowUps().Create(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FollowUps().DeleteFor(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.FollowUps().List(ctx, "alice"); len(got) != 0 {
		t.Errorf("alice's items after DeleteFor = %+v", got)
	}
	if got, _ := s.FollowUps().List(ctx, "bob"); len(got) != 1 {
		t.Errorf("bob's items went with alice's: %+v", got)
	}
}

// A person deletes their own item; another person's is not found and stays.
func TestFollowUpsDeleteOnlyOwn(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for _, f := range []store.FollowUp{followUp("alice", "f-1", "A", "2026-12-20"), followUp("alice", "f-2", "B", "2026-12-20")} {
		if err := s.FollowUps().Create(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FollowUps().Delete(ctx, "bob", "f-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob's Delete = %v, want ErrNotFound", err)
	}
	if err := s.FollowUps().Delete(ctx, "alice", "f-1"); err != nil {
		t.Fatal(err)
	}
	got, err := s.FollowUps().List(ctx, "alice")
	if err != nil || len(got) != 1 || got[0].ID != "f-2" {
		t.Fatalf("List = %+v, %v; want f-2 only", got, err)
	}
}

// Overdue items are open ones due before the day given and not looked at
// for a nudge since the time given; one claim of an item wins.
func TestFollowUpsOverdueAndClaim(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for _, f := range []store.FollowUp{
		followUp("alice", "f-late", "Late", "2026-12-18"),
		followUp("alice", "f-today", "Today", "2026-12-20"),
		followUp("bob", "f-done", "Done", "2026-12-01"),
	} {
		if err := s.FollowUps().Create(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FollowUps().Done(ctx, "bob", "f-done", time.Now()); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	since := now.Add(-72 * time.Hour)
	got, err := s.FollowUps().ListOverdue(ctx, "2026-12-20", since, 10)
	if err != nil || len(got) != 1 || got[0].ID != "f-late" {
		t.Fatalf("ListOverdue = %+v, %v; want f-late", got, err)
	}
	for i, want := range []bool{true, false} {
		if ok, err := s.FollowUps().ClaimNudge(ctx, "f-late", now, since); err != nil || ok != want {
			t.Fatalf("claim %d = %v, %v; want %v", i, ok, err, want)
		}
	}
	if got, _ := s.FollowUps().ListOverdue(ctx, "2026-12-20", since, 10); len(got) != 0 {
		t.Fatalf("a claimed item is still listed: %+v", got)
	}
	if err := s.FollowUps().SetNudgePlan(ctx, "f-late", "p-1"); err != nil {
		t.Fatal(err)
	}
	if f, err := s.FollowUps().Get(ctx, "alice", "f-late"); err != nil || f.NudgePlan != "p-1" {
		t.Fatalf("Get = %+v, %v; want nudge plan p-1", f, err)
	}
}

// Items done before the time given are pruned; open ones and ones done
// since stay.
func TestFollowUpsPruneDone(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for _, f := range []store.FollowUp{followUp("alice", "f-old", "A", "2026-12-01"), followUp("alice", "f-new", "B", "2026-12-01"), followUp("alice", "f-open", "C", "2026-12-01")} {
		if err := s.FollowUps().Create(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	cut := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	if err := s.FollowUps().Done(ctx, "alice", "f-old", cut.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.FollowUps().Done(ctx, "alice", "f-new", cut.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, err := s.FollowUps().PruneDone(ctx, cut); err != nil || n != 1 {
		t.Fatalf("PruneDone = %d, %v; want 1", n, err)
	}
	var ids []string
	got, _ := s.FollowUps().List(ctx, "alice")
	for _, f := range got {
		ids = append(ids, f.ID)
	}
	if want := []string{"f-open", "f-new"}; !slices.Equal(ids, want) {
		t.Fatalf("List = %v, want %v", ids, want)
	}
}
