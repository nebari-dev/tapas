package repo_test

import (
	"errors"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nebari-dev/javo/internal/repo"
)

var bob = repo.Signature{Person: "bob-5e6f7a8b", Name: "Bob", When: time.Date(2026, 12, 18, 13, 0, 0, 0, time.UTC)}

// started is a repository whose live version holds app.py and notes.md.
func started(t *testing.T) (*repo.Repo, string) {
	t.Helper()
	r := repo.New()
	live, err := r.Import(fstest.MapFS{"app.py": {Data: []byte("v1\n")}, "notes.md": {Data: []byte("n1\n")}}, alice, "First version")
	if err != nil {
		t.Fatal(err)
	}
	return r, live
}

func edit(t *testing.T, r *repo.Repo, branch, from string, files map[string]string, by repo.Signature, msg string) string {
	t.Helper()
	changes := map[string][]byte{}
	for p, c := range files {
		changes[p] = []byte(c)
	}
	h, err := r.WriteVersion(branch, from, changes, by, msg)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func read(t *testing.T, r *repo.Repo, branch, p string) string {
	t.Helper()
	b, err := r.ReadFile(branch, p)
	if err != nil {
		t.Fatalf("read %s %s: %v", branch, p, err)
	}
	return string(b)
}

// Publishing a draft nobody else changed around makes the live version the
// draft's, in a new version whose first parent is the live one.
func TestPublishADraft(t *testing.T) {
	r, live := started(t)
	draft := edit(t, r, "drafts/bob/x", repo.Live, map[string]string{"app.py": "v2\n"}, bob, "Use v2")
	commit, err := r.Publish("drafts/bob/x", alice, "Bob's draft: Use v2")
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, r, repo.Live, "app.py"); got != "v2\n" {
		t.Fatalf("live app.py %q", got)
	}
	c, _ := r.Commit(commit)
	if len(c.Parents) != 2 || c.Parents[0] != live || c.Parents[1] != draft || c.Author.Person != alice.Person {
		t.Fatalf("published commit %+v", c)
	}
	if _, err := r.Publish("drafts/bob/x", alice, "again"); !errors.Is(err, repo.ErrNothingToPublish) {
		t.Fatalf("publishing it again: %v", err)
	}
}

// Two drafts that changed different files both reach the live version.
func TestTwoDraftsChangingDifferentThings(t *testing.T) {
	r, _ := started(t)
	edit(t, r, "drafts/bob/x", repo.Live, map[string]string{"app.py": "bob\n"}, bob, "Bob")
	edit(t, r, "drafts/alice/y", repo.Live, map[string]string{"notes.md": "alice\n"}, alice, "Alice")
	if _, err := r.Publish("drafts/bob/x", alice, "Bob's"); err != nil {
		t.Fatal(err)
	}
	if conflicts, err := r.Conflicts("drafts/alice/y"); err != nil || len(conflicts) != 0 {
		t.Fatalf("alice's draft after bob's: %v %v", conflicts, err)
	}
	if _, err := r.Publish("drafts/alice/y", alice, "Alice's"); err != nil {
		t.Fatal(err)
	}
	if read(t, r, repo.Live, "app.py") != "bob\n" || read(t, r, repo.Live, "notes.md") != "alice\n" {
		t.Fatal("one draft's change was lost")
	}
}

// Two drafts that changed the same file differently: the second is refused,
// naming the file, and the live version keeps the first; nothing is
// overwritten.
func TestSameThingChangedTwice(t *testing.T) {
	r, _ := started(t)
	edit(t, r, "drafts/bob/x", repo.Live, map[string]string{"app.py": "bob\n"}, bob, "Bob")
	edit(t, r, "drafts/alice/y", repo.Live, map[string]string{"app.py": "alice\n"}, alice, "Alice")
	if _, err := r.Publish("drafts/bob/x", alice, "Bob's"); err != nil {
		t.Fatal(err)
	}
	conflicts, err := r.Conflicts("drafts/alice/y")
	if err != nil || len(conflicts) != 1 || conflicts[0] != "app.py" {
		t.Fatalf("conflicts %v %v", conflicts, err)
	}
	_, err = r.Publish("drafts/alice/y", alice, "Alice's")
	var c *repo.ConflictError
	if !errors.As(err, &c) || len(c.Paths) != 1 || c.Paths[0] != "app.py" {
		t.Fatalf("publish: %v", err)
	}
	if read(t, r, repo.Live, "app.py") != "bob\n" {
		t.Fatal("the live version changed")
	}
}

// Restoring an earlier version makes the live files what they were then, in
// a new version on top: history is never rewritten.
func TestRestoreAVersion(t *testing.T) {
	r, first := started(t)
	edit(t, r, "drafts/bob/x", repo.Live, map[string]string{"app.py": "v2\n"}, bob, "Use v2")
	published, err := r.Publish("drafts/bob/x", alice, "Bob's")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := r.Restore(first, alice, "Restore the first version")
	if err != nil {
		t.Fatal(err)
	}
	if read(t, r, repo.Live, "app.py") != "v1\n" {
		t.Fatal("not restored")
	}
	c, _ := r.Commit(restored)
	if len(c.Parents) != 1 || c.Parents[0] != published {
		t.Fatalf("restore commit %+v", c)
	}
	if _, err := r.Restore("0000000000000000000000000000000000000001", alice, "x"); err == nil {
		t.Fatal("restored a version that does not exist")
	}
}

// A file on one side where the other side has a folder of that name is a
// clash too: neither is dropped, the publish is refused.
func TestFileAgainstFolderIsAConflict(t *testing.T) {
	r, _ := started(t)
	if _, err := r.WriteVersion(repo.Live, repo.Live, map[string][]byte{"a/x": []byte("1\n")}, alice, "folder a"); err != nil {
		t.Fatal(err)
	}
	edit(t, r, "drafts/bob/x", repo.Live, map[string]string{"a/new": "2\n"}, bob, "add to a")
	if _, err := r.WriteVersion(repo.Live, repo.Live, map[string][]byte{"a/x": nil, "a": []byte("file\n")}, alice, "a is a file now"); err != nil {
		t.Fatal(err)
	}
	_, err := r.Publish("drafts/bob/x", alice, "Bob's")
	var c *repo.ConflictError
	if !errors.As(err, &c) || len(c.Paths) == 0 || c.Paths[0] != "a" {
		t.Fatalf("publish: %v", err)
	}
}
