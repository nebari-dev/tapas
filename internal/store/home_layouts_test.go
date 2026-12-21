package store_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func TestHomeLayouts(t *testing.T) {
	t.Parallel()
	alice := model.Actor{Person: "alice"}
	// A step saves layout for owner, or with no layout resets their page.
	type step struct{ owner, layout string }
	put := func(owner, layout string) step { return step{owner, layout} }
	reset := func(owner string) step { return step{owner: owner} }
	tests := []struct {
		name       string
		steps      []step
		owner      string
		wantLayout string
		wantRev    int64
		wantNone   bool
	}{
		{name: "nobody saved a page", owner: "alice", wantNone: true},
		{name: "a saved page is read back", steps: []step{put("alice", "<p>one</p>")}, owner: "alice", wantLayout: "<p>one</p>", wantRev: 1},
		{name: "a second save replaces the first and counts up", steps: []step{put("alice", "<p>one</p>"), put("alice", "<p>two</p>")},
			owner: "alice", wantLayout: "<p>two</p>", wantRev: 2},
		{name: "each person has their own page", steps: []step{put("alice", "<p>a</p>"), put("bob", "<p>b</p>")}, owner: "bob", wantLayout: "<p>b</p>", wantRev: 1},
		{name: "a reset removes the page", steps: []step{put("alice", "<p>one</p>"), reset("alice")}, owner: "alice", wantNone: true},
		{name: "a reset leaves other people's pages", steps: []step{put("alice", "<p>a</p>"), put("bob", "<p>b</p>"), reset("alice")},
			owner: "bob", wantLayout: "<p>b</p>", wantRev: 1},
		{name: "a reset with no page is not an error", steps: []step{reset("alice")}, owner: "alice", wantNone: true},
		{name: "a save after a reset starts counting again", steps: []step{put("alice", "<p>one</p>"), put("alice", "<p>two</p>"), reset("alice"), put("alice", "<p>three</p>")},
			owner: "alice", wantLayout: "<p>three</p>", wantRev: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			pages := storetest.New(t).HomeLayouts()
			for _, s := range tc.steps {
				if s.layout == "" {
					if err := pages.Reset(ctx, alice, s.owner); err != nil {
						t.Fatalf("reset %s: %v", s.owner, err)
					}
					continue
				}
				if _, err := pages.Put(ctx, alice, s.owner, s.layout); err != nil {
					t.Fatalf("put %s: %v", s.owner, err)
				}
			}
			got, err := pages.Get(ctx, tc.owner)
			if tc.wantNone {
				if !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("Get = %+v, %v; want ErrNotFound", got, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if got.Layout != tc.wantLayout || got.Rev != tc.wantRev || got.Owner != tc.owner || got.UpdatedAt.IsZero() {
				t.Errorf("Get = %+v, want layout %q rev %d", got, tc.wantLayout, tc.wantRev)
			}
		})
	}
}

func TestHomeLayoutWritesAreAudited(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	alice := model.Actor{Person: "alice"}
	if _, err := db.HomeLayouts().Put(ctx, alice, "alice", "<p>secret words</p>"); err != nil {
		t.Fatal(err)
	}
	if err := db.HomeLayouts().Reset(ctx, alice, "alice"); err != nil {
		t.Fatal(err)
	}
	// A reset with nothing to remove changes nothing, so it leaves no row.
	if err := db.HomeLayouts().Reset(ctx, alice, "alice"); err != nil {
		t.Fatal(err)
	}
	var actions []string
	events, err := db.Audit().List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	// List is newest first.
	slices.Reverse(events)
	for _, e := range events {
		if e.ObjectKind != "home_layout" {
			continue
		}
		actions = append(actions, e.Action)
		if strings.Contains(string(e.Detail), "secret words") {
			t.Errorf("audit detail holds the page's text: %s", e.Detail)
		}
	}
	if len(actions) != 2 || actions[0] != "home_layout.set" || actions[1] != "home_layout.reset" {
		t.Errorf("audited actions = %v, want [home_layout.set home_layout.reset]", actions)
	}
}
