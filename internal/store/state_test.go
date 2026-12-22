package store_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func rev(n int64) *int64 { return &n }

func TestStateKeepsJSONPerJobWithRevisions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := questionJob(t, db, false)
	st := db.State()
	e, err := st.Set(ctx, job.ID, "talk:phase", []byte(`{"phase":"views"}`), nil)
	if err != nil || e.Rev != 1 || string(e.Value) != `{"phase":"views"}` {
		t.Fatalf("set = %+v, %v", e, err)
	}
	// A write that names the revision it read is refused once another came first.
	if _, err := st.Set(ctx, job.ID, "talk:phase", []byte(`"replies"`), rev(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Set(ctx, job.ID, "talk:phase", []byte(`"done"`), rev(1)); !errors.Is(err, store.ErrConflict) {
		t.Errorf("a stale write: %v, want ErrConflict", err)
	}
	// Revision 0 means the key must not exist yet.
	if _, err := st.Set(ctx, job.ID, "talk:phase", []byte(`1`), rev(0)); !errors.Is(err, store.ErrConflict) {
		t.Errorf("creating a key that exists: %v, want ErrConflict", err)
	}
	if _, err := st.Set(ctx, job.ID, "other", []byte(`[1,2]`), rev(0)); err != nil {
		t.Errorf("creating a new key: %v", err)
	}
	got, err := st.Get(ctx, job.ID, "talk:phase")
	if err != nil || got.Rev != 2 || string(got.Value) != `"replies"` {
		t.Errorf("get = %+v, %v", got, err)
	}
	all, err := st.List(ctx, job.ID)
	if err != nil || len(all) != 2 || all[0].Key != "other" || all[1].Key != "talk:phase" {
		t.Errorf("list = %+v, %v", all, err)
	}
	if err := st.Delete(ctx, job.ID, "other"); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(ctx, job.ID, "other"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting twice: %v", err)
	}
	// Another job's state is its own.
	if _, err := st.Get(ctx, "another-job", "talk:phase"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another job reads %v", err)
	}
	// The job's deletion takes its state.
	if err := db.Jobs().MarkDeleted(ctx, model.Actor{Person: "alice"}, job.ID); err != nil {
		t.Fatal(err)
	}
	if all, _ := st.List(ctx, job.ID); len(all) != 0 {
		t.Errorf("state after the delete: %+v", all)
	}
}

func TestStateIsBounded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := questionJob(t, db, false)
	st := db.State()
	big := []byte(`"` + strings.Repeat("a", store.MaxStateValue) + `"`)
	if _, err := st.Set(ctx, job.ID, "big", big, nil); !errors.Is(err, store.ErrLimit) {
		t.Errorf("a value over the bound: %v, want ErrLimit", err)
	}
	for i := range store.MaxStateKeys {
		if _, err := st.Set(ctx, job.ID, fmt.Sprintf("k%d", i), []byte(`1`), nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.Set(ctx, job.ID, "one-more", []byte(`1`), nil); !errors.Is(err, store.ErrLimit) {
		t.Errorf("a key past the cap: %v, want ErrLimit", err)
	}
	if _, err := st.Set(ctx, job.ID, "k0", []byte(`2`), nil); err != nil {
		t.Errorf("changing a key at the cap: %v", err)
	}
}
