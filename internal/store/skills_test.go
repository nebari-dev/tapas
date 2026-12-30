package store_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func TestSkillSwitches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	skills := storetest.New(t).Skills()
	alice := model.Actor{Person: "alice"}
	off := func(owner string) []string {
		t.Helper()
		got, err := skills.Off(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := off("alice"); len(got) != 0 {
		t.Fatalf("a person who turned nothing off has %q off", got)
	}
	for _, s := range []struct {
		path string
		off  bool
	}{{".pi/agent/skills/pdf", true}, {".agents/skills/notes", true}, {".agents/skills/notes", true}, {".pi/agent/skills/pdf", false}, {".pi/agent/skills/never-off", false}} {
		if err := skills.SetOff(ctx, alice, "alice", s.path, s.off); err != nil {
			t.Fatalf("SetOff(%s, %v): %v", s.path, s.off, err)
		}
	}
	if got := off("alice"); !slices.Equal(got, []string{".agents/skills/notes"}) {
		t.Errorf("off = %q, want only notes", got)
	}
	if got := off("bob"); len(got) != 0 {
		t.Errorf("bob has alice's skills off: %q", got)
	}
}

func TestSkillVersions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	skills := storetest.New(t).Skills()
	alice := model.Actor{Person: "alice"}
	const pdf = ".pi/agent/skills/pdf"
	add := func(kind, digest string, files map[string][]byte, runnable ...string) store.SkillVersion {
		t.Helper()
		v, err := skills.AddVersion(ctx, alice, store.SkillVersion{Owner: "alice", Path: pdf, Kind: kind, Digest: digest, Files: files, Runnable: runnable})
		if err != nil {
			t.Fatalf("AddVersion %s: %v", kind, err)
		}
		return v
	}
	one := add(store.SkillKeep, "d1", map[string][]byte{"SKILL.md": []byte("one")})
	two := add(store.SkillChange, "d2", map[string][]byte{"SKILL.md": []byte("two"), "scripts/run.sh": {0, 1}}, "scripts/run.sh")
	if one.Version != 1 || two.Version != 2 || two.CreatedAt.IsZero() {
		t.Fatalf("versions %d and %d, want 1 and 2", one.Version, two.Version)
	}
	got, err := skills.Version(ctx, "alice", pdf, 2)
	if err != nil || string(got.Files["SKILL.md"]) != "two" || !slices.Equal(got.Files["scripts/run.sh"], []byte{0, 1}) || !slices.Equal(got.Runnable, []string{"scripts/run.sh"}) {
		t.Fatalf("Version 2 = %+v, %v", got, err)
	}
	if _, err := skills.Version(ctx, "bob", pdf, 2); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("bob read alice's version: %v", err)
	}
	history, err := skills.History(ctx, "alice", pdf)
	if err != nil || len(history) != 2 || history[0].Version != 2 || history[0].Files != nil {
		t.Fatalf("History = %+v, %v; want newest first, without files", history, err)
	}
	latest, err := skills.Latest(ctx, "alice")
	if err != nil || latest[pdf].Version != 2 || latest[pdf].Digest != "d2" {
		t.Fatalf("Latest = %+v, %v", latest, err)
	}
}

func TestSkillVersionsKeepTheNewest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	skills := storetest.New(t).Skills()
	alice := model.Actor{Person: "alice"}
	for i := range store.MaxSkillVersions + 3 {
		if _, err := skills.AddVersion(ctx, alice, store.SkillVersion{Owner: "alice", Path: "s", Kind: store.SkillKeep, Digest: string(rune('a' + i))}); err != nil {
			t.Fatal(err)
		}
	}
	history, err := skills.History(ctx, "alice", "s")
	if err != nil || len(history) != store.MaxSkillVersions || history[0].Version != store.MaxSkillVersions+3 {
		t.Fatalf("History has %d, newest %+v (%v); want the newest %d", len(history), history[0], err, store.MaxSkillVersions)
	}
}
