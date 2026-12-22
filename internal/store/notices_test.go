package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// A run tells a person something: it is kept for them, newest first, and
// audited on the job; it waits on nobody and nothing answers it.
func TestANoticeIsKeptForItsPersonAndAudited(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := questionJob(t, db, false)
	tell := func(text string) model.Notice {
		t.Helper()
		n, err := db.Notices().Tell(ctx, model.Actor{Person: "alice", Token: "t-run"}, model.Notice{
			JobID: job.ID, Owner: job.Owner, Person: "bob", AskedAs: "bob", Text: text, Link: "/files/Workflows/talk",
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	first, second := tell("The talk has ended."), tell("Both accepted the next steps.")
	if first.ID == "" || first.CreatedAt.IsZero() {
		t.Fatalf("told %+v", first)
	}
	got, err := db.Notices().Recent(ctx, "bob", time.Now().Add(-time.Hour))
	if err != nil || len(got) != 2 || got[0].ID != second.ID || got[1].Link != "/files/Workflows/talk" {
		t.Fatalf("bob's notices %+v, %v", got, err)
	}
	if mine, _ := db.Notices().Recent(ctx, "carol", time.Now().Add(-time.Hour)); len(mine) != 0 {
		t.Errorf("carol's notices %+v", mine)
	}
	if open, _ := db.Questions().Open(ctx, "bob"); len(open) != 0 {
		t.Errorf("a notice waits on bob: %+v", open)
	}
	if _, err := db.Notices().Tell(ctx, model.Actor{Person: "alice"}, model.Notice{JobID: job.ID, Owner: job.Owner, Person: "bob", AskedAs: "bob", Text: "two\nlines"}); err == nil {
		t.Error("a notice of two lines was kept")
	}
	if err := db.Jobs().MarkDeleted(ctx, model.Actor{Person: "alice"}, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Notices().Tell(ctx, model.Actor{Person: "alice"}, model.Notice{JobID: job.ID, Owner: job.Owner, Person: "bob", AskedAs: "bob", Text: "Still here?"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("telling for a deleted job: %v, want ErrNotFound", err)
	}
	events, _ := db.Audit().List(ctx, 50)
	told := 0
	for _, e := range events {
		if e.Action == "job.notice.tell" && e.ObjectID == job.ID {
			told++
		}
	}
	if told != 2 {
		t.Errorf("%d job.notice.tell rows, want 2", told)
	}
}
