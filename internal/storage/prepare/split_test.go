package prepare

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func put(t *testing.T, root, name, text string) {
	t.Helper()
	at := filepath.Join(root, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.WriteFile(at, []byte(text), 0o644)); err != nil {
		t.Fatal(err)
	}
}

// files is every file and link under root, with what it holds, and every
// empty folder.
func files(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(at string, d fs.DirEntry, err error) error {
		if err != nil || at == root {
			return err
		}
		rel, _ := filepath.Rel(root, at)
		switch {
		case d.IsDir():
			if in, _ := os.ReadDir(at); len(in) == 0 {
				out[rel] = "/"
			}
		case d.Type()&fs.ModeSymlink != 0:
			to, err := os.Readlink(at)
			out[rel] = "-> " + to
			return err
		default:
			b, err := os.ReadFile(at)
			out[rel] = string(b)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func want(t *testing.T, where, root string, want map[string]string) {
	t.Helper()
	got := files(t, root)
	for name, text := range want {
		if got[name] != text {
			t.Errorf("%s: %s is %q, want %q", where, name, got[name], text)
		}
	}
	for name, text := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("%s has %s: %q", where, name, text)
		}
	}
}

// oldChannel is the volume of a channel that has one, as v0.5.98 left it.
func oldChannel(t *testing.T) (work, private string) {
	work, private = t.TempDir(), t.TempDir()
	put(t, work, ".pi/agent/sessions/a.jsonl", "private words")
	put(t, work, "chat-uploads/plan.pdf", "private file")
	put(t, work, "notes.txt", "private notes")
	put(t, work, "projects/work/votes/app.py", "app")
	put(t, work, "votes/app.py", "top app")
	put(t, work, "bin/tool", "x")
	if err := errors.Join(os.Symlink("projects/work", filepath.Join(work, "w")), os.Symlink("../../../../elsewhere", filepath.Join(work, ".pi/link")),
		os.Chmod(filepath.Join(work, "bin/tool"), 0o555), os.Chmod(filepath.Join(work, "bin"), 0o555)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = os.Chmod(filepath.Join(work, "bin"), 0o755), os.Chmod(filepath.Join(private, "bin"), 0o755)
	})
	return work, private
}

var (
	folders     = []string{"projects", "samples", "votes"}
	wantWork    = map[string]string{"projects/work/votes/app.py": "app", "samples": "/", "votes/app.py": "top app"}
	wantPrivate = map[string]string{
		".pi/agent/sessions/a.jsonl": "private words", "chat-uploads/plan.pdf": "private file", "notes.txt": "private notes", "bin/tool": "x",
		"w": "-> projects/work", ".pi/link": "-> ../../../../elsewhere", "projects": "/", "samples": "/", "votes": "/",
	}
)

// All but the folders of the apps leaves the volume the apps have, and comes
// out as it was. Doing it again changes nothing.
func TestSplitLeavesOnlyTheAppsFolders(t *testing.T) {
	work, private := oldChannel(t)
	at := time.Unix(1700000000, 0)
	if err := os.Chtimes(filepath.Join(work, ".pi/agent/sessions/a.jsonl"), at, at); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Split(work, private, folders); err != nil {
			t.Fatal(err)
		}
		want(t, "work", work, wantWork)
		want(t, "private", private, wantPrivate)
	}
	if fi, err := os.Stat(filepath.Join(private, "bin")); err != nil || fi.Mode().Perm() != 0o555 {
		t.Errorf("a folder nobody writes in: %v, %v", fi, err)
	}
	// pi goes on with the conversation written last.
	if fi, err := os.Stat(filepath.Join(private, ".pi/agent/sessions/a.jsonl")); err != nil || !fi.ModTime().Equal(at) {
		t.Errorf("%v, %v", fi, err)
	}
}

// Cut off after any step and started again it ends the same, and at no
// moment is a file on neither volume.
func TestSplitCutOffAnywhereLosesNothing(t *testing.T) {
	cut := errors.New("cut off")
	for n := 0; ; n++ {
		work, private := oldChannel(t)
		steps := 0
		err := split(work, private, folders, func() error {
			if steps++; steps > n {
				return cut
			}
			return nil
		})
		there := files(t, private)
		for name, text := range files(t, work) {
			if text != "/" {
				there[name] = text
			}
		}
		for _, all := range []map[string]string{wantWork, wantPrivate} {
			for name, text := range all {
				if text != "/" && there[name] != text {
					t.Fatalf("cut off after %d steps: %s is %q", n, name, there[name])
				}
			}
		}
		if err == nil {
			if n < 10 {
				t.Errorf("only %d steps", n)
			}
			return
		} else if !errors.Is(err, cut) {
			t.Fatal(err)
		}
		if err := Split(work, private, folders); err != nil {
			t.Fatalf("again after %d steps: %v", n, err)
		}
		want(t, "work", work, wantWork)
		want(t, "private", private, wantPrivate)
	}
}

// After a downgrade the agent wrote on the first volume again. What it wrote
// comes over; what was there of the same name stays beside it.
func TestSplitAgainKeepsBoth(t *testing.T) {
	work, private := oldChannel(t)
	if err := Split(work, private, folders); err != nil {
		t.Fatal(err)
	}
	put(t, work, ".pi/agent/sessions/b.jsonl", "more")
	put(t, work, "notes.txt", "newer")
	put(t, work, "chat-uploads", "now a file")
	if err := Split(work, private, folders); err != nil {
		t.Fatal(err)
	}
	want(t, "work", work, wantWork)
	got := files(t, private)
	for name, text := range map[string]string{
		".pi/agent/sessions/a.jsonl": "private words", ".pi/agent/sessions/b.jsonl": "more", "notes.txt": "newer", "notes.txt.before": "private notes",
		"chat-uploads": "now a file", "chat-uploads.before/plan.pdf": "private file",
	} {
		if got[name] != text {
			t.Errorf("%s is %q, want %q", name, got[name], text)
		}
	}
}

// A name of an apps' folder that is a link or a file leads nothing private
// back: the apps get a real folder.
func TestSplitMakesRealFolders(t *testing.T) {
	work, private := t.TempDir(), t.TempDir()
	put(t, work, ".pi/a", "private")
	put(t, work, "votes", "a file")
	if err := os.Symlink(".pi", filepath.Join(work, "projects")); err != nil {
		t.Fatal(err)
	}
	if err := Split(work, private, folders); err != nil {
		t.Fatal(err)
	}
	want(t, "work", work, map[string]string{"projects": "/", "samples": "/", "votes": "/"})
	want(t, "private", private, map[string]string{".pi/a": "private", "projects.before": "-> .pi", "votes.before": "a file", "projects": "/", "samples": "/", "votes": "/"})
}

// A file that cannot be moved stops it, by name, and nothing is deleted.
func TestSplitDeletesNothingItCouldNotCopy(t *testing.T) {
	work, private := t.TempDir(), t.TempDir()
	put(t, work, "a", "one")
	put(t, work, "b", "two")
	if err := os.Mkdir(filepath.Join(private, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	n := 0
	if err := split(work, private, folders, func() error {
		if n++; n == 2 {
			return errors.New("no space left")
		}
		return nil
	}); err == nil {
		t.Fatal("no error")
	}
	if got := files(t, work); got["a"] != "one" || got["b"] != "two" {
		t.Errorf("left %v", got)
	}
}
