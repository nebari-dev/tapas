package gateway_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// diskHome is every person's home as one folder of this machine.
type diskHome struct{ dir string }

func (h diskHome) Ensure(context.Context, string) (string, error) { return h.dir, nil }
func (h diskHome) EnsureGroup(_ context.Context, _, group string) (string, error) {
	if group != "" {
		return "", files.ErrNotFound
	}
	return h.dir, nil
}
func (diskHome) Release(context.Context, string) error { return nil }
func (diskHome) Touch(string)                          {}

const diskSkill = ".pi/agent/skills/pdf-tools"

// skillOnDisk is alice's own agent with her home on disk, holding the
// pdf-tools skill with a script that may run, a link to it, and a file the
// agent may delete.
func skillOnDisk(t *testing.T) (agentFixture, string) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, diskSkill)
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]string{"SKILL.md": pdfSkill, "scripts/read.sh": "pdftotext \"$1\" -\n", "old.md": "old notes\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(dir, "scripts/read.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("read.sh", filepath.Join(dir, "scripts/latest")); err != nil {
		t.Fatal(err)
	}
	return newAgentFixtureWith(t, true, apitest.Options{Homes: files.NewLister(diskHome{home}, files.Direct{})}), dir
}

func wantRunnable(t *testing.T, file string) {
	t.Helper()
	fi, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o100 == 0 {
		t.Errorf("%s is %v, want a plain file that may run", file, fi.Mode())
	}
}

// An approved change writes only the files it changes and deletes only the
// ones it removes: a script keeps its execute permission and a link stays.
func TestAChangeOnDiskLeavesTheOtherFilesAsTheyAre(t *testing.T) {
	f, dir := skillOnDisk(t)
	next := strings.Replace(pdfSkill, "# PDF tools", "# PDF tools, second edition", 1)
	p := proposeSkill(t, f, diskSkill, `{"op":"change","files":`+jsonString(t, map[string]string{"SKILL.md": next})+`,"remove":`+jsonString(t, []string{"old.md"})+`}`, http.StatusCreated)
	approvePlan(t, f, p.ID, http.StatusOK)

	if got, _ := os.ReadFile(filepath.Join(dir, "SKILL.md")); string(got) != next {
		t.Errorf("SKILL.md = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(dir, "old.md")); !os.IsNotExist(err) {
		t.Errorf("old.md is still there: %v", err)
	}
	wantRunnable(t, filepath.Join(dir, "scripts/read.sh"))
	if to, err := os.Readlink(filepath.Join(dir, "scripts/latest")); err != nil || to != "read.sh" {
		t.Errorf("link scripts/latest = %q, %v", to, err)
	}
	if s := skillState(t, f.Fixture, f.alice, diskSkill); s.State != "confirmed" {
		t.Errorf("after approval: %+v", s)
	}
}

// A removed skill put back has its scripts' execute permission again; a
// link in it is not brought back.
func TestARemovedSkillOnDiskComesBackRunnable(t *testing.T) {
	f, dir := skillOnDisk(t)
	wantCode(t, "remove", f.Do("POST", "/api/skills/remove", `{"path":"`+diskSkill+`"}`, f.alice), http.StatusOK)
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("folder still there: %v", err)
	}
	wantCode(t, "restore", f.Do("POST", "/api/skills/restore", `{"path":"`+diskSkill+`","version":1}`, f.alice), http.StatusOK)
	if got, _ := os.ReadFile(filepath.Join(dir, "SKILL.md")); string(got) != pdfSkill {
		t.Errorf("SKILL.md = %q", got)
	}
	wantRunnable(t, filepath.Join(dir, "scripts/read.sh"))
	if fi, err := os.Lstat(filepath.Join(dir, "SKILL.md")); err != nil || fi.Mode().Perm()&0o111 != 0 {
		t.Errorf("SKILL.md may run after restore: %v %v", fi.Mode(), err)
	}
	if s := skillState(t, f.Fixture, f.alice, diskSkill); s.State != "confirmed" {
		t.Errorf("after restore: %+v", s)
	}
}
