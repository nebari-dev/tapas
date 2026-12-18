package store_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// repoApp creates alice's app that runs from a repository.
func repoApp(t *testing.T, s *store.Store, name string) model.App {
	t.Helper()
	in := newApp("alice", name)
	in.Source = &model.Source{URL: "https://github.com/example-org/site"}
	app, err := s.Apps().Create(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// Collaborators are kept with the app, survive every other change of its
// spec (sharing included), and are audited by who was added and removed.
func TestCollaboratorsAreKeptAndAudited(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := repoApp(t, s, "site")
	got, err := s.Apps().SetCollaborators(ctx, alice, app.ID, app.Version, []string{"bob", "carol"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Collaborators, []string{"bob", "carol"}) || !got.CollaboratorsMerge {
		t.Fatalf("after set: %v merge=%v", got.Collaborators, got.CollaboratorsMerge)
	}
	// An unrelated change, here to sharing, keeps them.
	got, err = s.Apps().UpdateSpec(ctx, alice, app.ID, got.Version, func(a *model.App) error {
		a.Sharing = model.Sharing{Access: model.AccessRestricted, Users: []string{"dave"}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := s.Apps().Get(ctx, app.ID); !slices.Equal(again.Collaborators, []string{"bob", "carol"}) || !again.CollaboratorsMerge || !slices.Equal(again.Sharing.Users, []string{"dave"}) {
		t.Fatalf("after a sharing change: %+v %+v", again.Collaborators, again.Sharing)
	}
	if _, err := s.Apps().SetCollaborators(ctx, alice, app.ID, got.Version, []string{"carol", "erin"}, true); err != nil {
		t.Fatal(err)
	}
	events, err := s.Audit().List(ctx, 1)
	if err != nil || len(events) != 1 {
		t.Fatalf("audit %v %v", events, err)
	}
	var detail struct{ Added, Removed []string }
	if err := json.Unmarshal(events[0].Detail, &detail); err != nil {
		t.Fatal(err)
	}
	if e := events[0]; e.Action != "app.collaborators.set" || e.Actor != "alice" || !slices.Equal(detail.Added, []string{"erin"}) || !slices.Equal(detail.Removed, []string{"bob"}) {
		t.Fatalf("audit %+v detail %+v", e, detail)
	}
}

// The last collaborator taken away takes the merge permission with them.
func TestNoCollaboratorsNobodyMerges(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := repoApp(t, s, "site")
	got, err := s.Apps().SetCollaborators(ctx, alice, app.ID, app.Version, []string{"bob"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if got, err = s.Apps().SetCollaborators(ctx, alice, app.ID, got.Version, nil, true); err != nil {
		t.Fatal(err)
	}
	if len(got.Collaborators) != 0 || got.CollaboratorsMerge {
		t.Fatalf("got %+v merge=%v", got.Collaborators, got.CollaboratorsMerge)
	}
}

// Only an app from a repository has collaborators, never its own owner.
func TestCollaboratorsRefused(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	home := createApp(t, s, "alice", "lab")
	if _, err := s.Apps().SetCollaborators(ctx, alice, home.ID, home.Version, []string{"bob"}, false); err == nil {
		t.Fatal("a home folder app took collaborators")
	}
	repo := repoApp(t, s, "site")
	if _, err := s.Apps().SetCollaborators(ctx, alice, repo.ID, repo.Version, []string{"alice"}, false); err == nil {
		t.Fatal("the owner became a collaborator")
	}
	if _, err := s.Apps().SetCollaborators(ctx, alice, repo.ID, repo.Version+1, []string{"bob"}, false); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale version = %v, want ErrConflict", err)
	}
}

// The apps a person collaborates on are found by their name, other people's
// only, and appear among the candidates for "shared with me".
func TestListSharedFindsCollaborations(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := repoApp(t, s, "site")
	if _, err := s.Apps().SetCollaborators(ctx, alice, app.ID, app.Version, []string{"bob"}, false); err != nil {
		t.Fatal(err)
	}
	got, err := s.Apps().ListShared(ctx, "bob", nil, false)
	if err != nil || len(got) != 1 || got[0].ID != app.ID {
		t.Fatalf("bob's candidates %+v %v", got, err)
	}
	if got, _ := s.Apps().ListShared(ctx, "carol", nil, false); len(got) != 0 {
		t.Fatalf("carol's candidates %+v", got)
	}
}
