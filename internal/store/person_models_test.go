package store_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func TestPersonModelsPutGet(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 10, 8, 30, 0, 0, time.UTC)
	tests := []struct {
		name   string
		puts   []store.PersonModelList
		person string
		want   store.PersonModelList
	}{
		{
			name:   "put then get",
			puts:   []store.PersonModelList{{Person: "alice", Models: []string{"gpt-4o"}, FetchedAt: at}},
			person: "alice",
			want:   store.PersonModelList{Person: "alice", Models: []string{"gpt-4o"}, FetchedAt: at},
		},
		{
			name: "put replaces the earlier row",
			puts: []store.PersonModelList{
				{Person: "alice", Models: []string{"gpt-4o", "o1"}, FetchedAt: at},
				{Person: "alice", Models: []string{"o3"}, FetchedAt: at.Add(time.Hour)},
			},
			person: "alice",
			want:   store.PersonModelList{Person: "alice", Models: []string{"o3"}, FetchedAt: at.Add(time.Hour)},
		},
		{
			name: "order and exact ids are kept",
			puts: []store.PersonModelList{{
				Person: "alice", Models: []string{"openrouter/anthropic/claude-sonnet:beta", "a/b:c", "Gpt-4o", "gpt-4o"}, FetchedAt: at,
			}},
			person: "alice",
			want: store.PersonModelList{
				Person: "alice", Models: []string{"openrouter/anthropic/claude-sonnet:beta", "a/b:c", "Gpt-4o", "gpt-4o"}, FetchedAt: at,
			},
		},
		{
			name:   "an empty list is a stored list",
			puts:   []store.PersonModelList{{Person: "alice", Models: []string{}, FetchedAt: at}},
			person: "alice",
			want:   store.PersonModelList{Person: "alice", Models: []string{}, FetchedAt: at},
		},
		{
			name: "people have their own rows",
			puts: []store.PersonModelList{
				{Person: "alice", Models: []string{"a"}, FetchedAt: at},
				{Person: "bob", Models: []string{"b"}, FetchedAt: at},
			},
			person: "bob",
			want:   store.PersonModelList{Person: "bob", Models: []string{"b"}, FetchedAt: at},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			for _, p := range tt.puts {
				if err := s.PersonModels().Put(ctx, p); err != nil {
					t.Fatal(err)
				}
			}
			got, err := s.PersonModels().Get(ctx, tt.person)
			if err != nil {
				t.Fatal(err)
			}
			if got.Person != tt.want.Person || !reflect.DeepEqual(got.Models, tt.want.Models) || !got.FetchedAt.Equal(tt.want.FetchedAt) {
				t.Errorf("Get = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestPersonModelsMissingIsNotFound(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	if _, err := s.PersonModels().Get(ctx, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get = %v, want ErrNotFound", err)
	}
}

// The row goes with the person: the user-remove path deletes it, and a
// person with no row is fine.
func TestPersonModelsDelete(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 10, 8, 30, 0, 0, time.UTC)
	for _, p := range []string{"alice", "bob"} {
		if err := s.PersonModels().Put(ctx, store.PersonModelList{Person: p, Models: []string{"m"}, FetchedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	for _, person := range []string{"alice", "alice", "carol"} {
		if err := s.PersonModels().Delete(ctx, person); err != nil {
			t.Fatalf("Delete(%s) = %v", person, err)
		}
	}
	if _, err := s.PersonModels().Get(ctx, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("alice after Delete = %v, want ErrNotFound", err)
	}
	if _, err := s.PersonModels().Get(ctx, "bob"); err != nil {
		t.Errorf("bob's row went with alice's: %v", err)
	}
}
