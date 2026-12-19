package store_test

import (
	"errors"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

var (
	blobA = store.RepoObject{Hash: "aaaa", Type: 3, Data: []byte("hello")}
	blobB = store.RepoObject{Hash: "bbbb", Type: 3, Data: []byte("world")}
)

// A repository saved with its objects, its branches and the version it
// records loads back the same; saving again adds only what is new.
func TestRepoSavesAndLoads(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := repoApp(t, s, "site")
	err := s.Repos().Save(ctx, alice, app.ID, []store.RepoObject{blobA}, []store.RefUpdate{{Name: "refs/heads/live", New: "c1"}},
		&model.AppVersion{Commit: "c1", Kind: model.VersionImport, By: "alice", Title: "First version"})
	if err != nil {
		t.Fatal(err)
	}
	objs, refs, err := s.Repos().Load(ctx, app.ID)
	if err != nil || len(objs) != 1 || string(objs[0].Data) != "hello" || refs["refs/heads/live"] != "c1" {
		t.Fatalf("load %+v %v %v", objs, refs, err)
	}
	// The same object again and a branch moved from what it was.
	if err := s.Repos().Save(ctx, alice, app.ID, []store.RepoObject{blobA, blobB}, []store.RefUpdate{{Name: "refs/heads/live", Old: "c1", New: "c2"}}, nil); err != nil {
		t.Fatal(err)
	}
	if objs, refs, _ := s.Repos().Load(ctx, app.ID); len(objs) != 2 || refs["refs/heads/live"] != "c2" {
		t.Fatalf("after the second save %d objects, refs %v", len(objs), refs)
	}
	versions, err := s.Repos().Versions(ctx, app.ID, 10)
	if err != nil || len(versions) != 1 || versions[0].Commit != "c1" || versions[0].By != "alice" || versions[0].Kind != model.VersionImport || versions[0].At.IsZero() {
		t.Fatalf("versions %+v %v", versions, err)
	}
	events, _ := s.Audit().List(ctx, 1)
	if events[0].Action != "app.repo.update" || events[0].Actor != "alice" || events[0].ObjectID != app.ID {
		t.Fatalf("audit %+v", events[0])
	}
}

// A branch is moved only from where the saver saw it: someone who moved it
// in between wins, and nothing of the losing save is kept.
func TestRepoBranchMovesOnlyFromWhatWasSeen(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := repoApp(t, s, "site")
	live := func(old, new string) []store.RefUpdate {
		return []store.RefUpdate{{Name: "refs/heads/live", Old: old, New: new}}
	}
	if err := s.Repos().Save(ctx, alice, app.ID, nil, live("", "c1"), nil); err != nil {
		t.Fatal(err)
	}
	for name, upd := range map[string][]store.RefUpdate{
		"new branch that exists": live("", "c9"),
		"moved from elsewhere":   live("c0", "c9"),
		"removed from elsewhere": live("c0", ""),
	} {
		if err := s.Repos().Save(ctx, alice, app.ID, []store.RepoObject{blobB}, upd, nil); !errors.Is(err, store.ErrConflict) {
			t.Errorf("%s: %v, want ErrConflict", name, err)
		}
	}
	if objs, refs, _ := s.Repos().Load(ctx, app.ID); len(objs) != 0 || refs["refs/heads/live"] != "c1" {
		t.Fatalf("a losing save left %d objects, refs %v", len(objs), refs)
	}
	if err := s.Repos().Save(ctx, alice, app.ID, nil, live("c1", ""), nil); err != nil {
		t.Fatal(err)
	}
	if _, refs, _ := s.Repos().Load(ctx, app.ID); len(refs) != 0 {
		t.Fatalf("removed branch still there: %v", refs)
	}
}

// A repository never grows past its limit.
func TestRepoSizeLimit(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := repoApp(t, s, "site")
	big := store.RepoObject{Hash: "cccc", Type: 3, Data: make([]byte, 64)}
	if err := s.Repos().SaveWithin(ctx, alice, app.ID, []store.RepoObject{big}, nil, nil, 63); !errors.Is(err, store.ErrRepoTooLarge) {
		t.Fatalf("over the limit: %v", err)
	}
}

// The token a pod clones with is kept only as a hash: the controller makes
// one when there is none (or a new one on request), and the gateway checks
// a token against it.
func TestRepoCloneTokens(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := repoApp(t, s, "site")
	tok, gen, err := s.Repos().NewCloneToken(ctx, app.ID)
	if err != nil || tok == "" || gen != 1 {
		t.Fatalf("token %q gen %d %v", tok, gen, err)
	}
	if ok, _ := s.Repos().CloneTokenValid(ctx, app.ID, tok); !ok {
		t.Fatal("the token is not valid")
	}
	if ok, _ := s.Repos().CloneTokenValid(ctx, app.ID, tok+"x"); ok {
		t.Fatal("another token is valid")
	}
	if got, _ := s.Repos().CloneTokenGeneration(ctx, app.ID); got != 1 {
		t.Fatalf("generation %d", got)
	}
	tok2, gen2, _ := s.Repos().NewCloneToken(ctx, app.ID)
	if gen2 != 2 {
		t.Fatalf("second generation %d", gen2)
	}
	if ok, _ := s.Repos().CloneTokenValid(ctx, app.ID, tok); ok {
		t.Fatal("the replaced token still works")
	}
	if ok, _ := s.Repos().CloneTokenValid(ctx, app.ID, tok2); !ok {
		t.Fatal("the new token does not work")
	}
	other := createApp(t, s, "alice", "lab")
	if ok, _ := s.Repos().CloneTokenValid(ctx, other.ID, tok2); ok {
		t.Fatal("one app's token opens another's repository")
	}
}
