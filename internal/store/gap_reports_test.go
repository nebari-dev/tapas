package store_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func gapReport(id, reporter string, at time.Time) store.GapReport {
	return store.GapReport{
		ID: id, Reporter: reporter, Kind: "bug", Title: "Save fails " + id,
		Details: map[string]string{"happened": "an error", "expected": "saved"}, CreatedAt: at,
	}
}

func TestGapReportsCreateGetAndListTheReportersOwnNewestFirst(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	actor := model.Actor{Person: "alice"}
	for _, r := range []store.GapReport{gapReport("r1", "alice", at), gapReport("r2", "bob", at.Add(time.Minute)), gapReport("r3", "alice", at.Add(2*time.Minute))} {
		if err := s.GapReports().Create(ctx, actor, r, 10, at.Add(-time.Hour)); err != nil {
			t.Fatalf("Create(%s) = %v", r.ID, err)
		}
	}
	got, err := s.GapReports().Get(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	want := gapReport("r1", "alice", at)
	if got.ID != want.ID || got.Reporter != want.Reporter || got.Kind != want.Kind || got.Title != want.Title ||
		!reflect.DeepEqual(got.Details, want.Details) || !got.CreatedAt.Equal(at) {
		t.Errorf("Get = %+v, want %+v", got, want)
	}
	list, err := s.GapReports().ListByReporter(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range list {
		ids = append(ids, r.ID)
	}
	if !reflect.DeepEqual(ids, []string{"r3", "r1"}) {
		t.Errorf("alice's list = %v, want [r3 r1]", ids)
	}
	if _, err := s.GapReports().Get(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get(missing) = %v, want ErrNotFound", err)
	}
}

// A reporter may file max reports after since; older ones and other
// people's do not count.
func TestGapReportsCreateRefusesOverTheReportersLimit(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	since := at.Add(-time.Hour)
	actor := model.Actor{Person: "alice"}
	for _, r := range []store.GapReport{gapReport("old", "alice", since.Add(-time.Minute)), gapReport("a1", "alice", at), gapReport("b1", "bob", at), gapReport("a2", "alice", at)} {
		if err := s.GapReports().Create(ctx, actor, r, 2, since); err != nil {
			t.Fatalf("Create(%s) = %v", r.ID, err)
		}
	}
	if err := s.GapReports().Create(ctx, actor, gapReport("a3", "alice", at), 2, since); !errors.Is(err, store.ErrLimit) {
		t.Fatalf("third within the window = %v, want ErrLimit", err)
	}
	if _, err := s.GapReports().Get(ctx, "a3"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the refused report was stored: %v", err)
	}
}
