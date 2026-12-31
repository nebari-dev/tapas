package prepare

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	stdsync "sync"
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

var asideWord = regexp.MustCompile(`\.before-[a-z2-7]{8}`)

// plain is got without the random word in the names that made room.
func plain(got map[string]string) map[string]string {
	out := map[string]string{}
	for name, text := range got {
		out[asideWord.ReplaceAllString(name, ".before")] = text
	}
	return out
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
	got := plain(files(t, private))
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

// Two movers at once: one on a node that is cut off, and the one that is
// started in its place.
func TestTwoSplitsAtOnceLoseNothing(t *testing.T) {
	t.Parallel()
	text := func(i int) string { return strings.Repeat(fmt.Sprintf("%07d\n", i), 1<<13+i) }
	for round := range 14 {
		work, private := t.TempDir(), t.TempDir()
		for i := range 24 {
			put(t, work, fmt.Sprintf(".pi/%02d", i), text(i))
			if i%2 == 0 { // of an earlier move
				put(t, private, fmt.Sprintf(".pi/%02d", i), "older")
			}
		}
		steps := 0
		second := make(chan error, 1)
		start := stdsync.OnceFunc(func() { go func() { second <- Split(work, private, folders) }() })
		err := split(work, private, folders, func() error {
			if steps++; steps == 2+3*round {
				start()
			}
			return nil
		})
		start()
		err2 := <-second
		older := 0
		onWork, onPrivate := files(t, work), files(t, private)
		for _, held := range onPrivate {
			if held == "older" {
				older++
			}
		}
		if older != 12 {
			t.Errorf("round %d: %d older files are left (%v, %v)", round, older, err, err2)
		}
		for i := range 24 {
			if name := fmt.Sprintf(".pi/%02d", i); onWork[name] != text(i) && onPrivate[name] != text(i) {
				t.Fatalf("round %d: %s is on neither volume (%v, %v)", round, name, err, err2)
			}
		}
		if err := Split(work, private, folders); err != nil {
			t.Fatalf("round %d, once more: %v", round, err)
		}
		if got := files(t, work); len(got) != len(folders) {
			t.Errorf("round %d: left %d entries", round, len(got))
		}
	}
}

// What the agent calls like a mover's own folder is a name like any other,
// and is there after the next move too.
func TestSplitIsNotFooledByItsOwnNames(t *testing.T) {
	word := moving + rand.Text()
	for name, make := range map[string]func(work string) error{
		"a link to a conversation": func(work string) error { return os.Symlink(".pi/a.jsonl", filepath.Join(work, word)) },
		"a link by the old name":   func(work string) error { return os.Symlink(".pi/a.jsonl", filepath.Join(work, ".tapas-moving")) },
		"a link to a folder":       func(work string) error { return os.Symlink(".pi", filepath.Join(work, word)) },
		"a folder": func(work string) error {
			at := filepath.Join(work, word)
			old := time.Now().Add(-24 * time.Hour)
			return errors.Join(os.Mkdir(at, 0o755), os.WriteFile(filepath.Join(at, movingFile), []byte("x"), 0o644), os.Chtimes(at, old, old))
		},
	} {
		t.Run(name, func(t *testing.T) {
			work, private := t.TempDir(), t.TempDir()
			put(t, work, ".pi/a.jsonl", "the conversation")
			if err := make(work); err != nil {
				t.Fatal(err)
			}
			var first map[string]string
			for range 3 {
				if err := Split(work, private, folders); err != nil {
					t.Fatal(err)
				}
				got := files(t, private)
				if first == nil {
					first = got
				}
				if got[".pi/a.jsonl"] != "the conversation" || len(got) != 5 || !maps.Equal(got, first) {
					t.Errorf("private has %q", got)
				}
			}
		})
	}
}

// What a mover that was cut off left goes, and what one that is still at
// work writes stays.
func TestSplitTidiesOnlyAfterMoversThatAreGone(t *testing.T) {
	work, private := t.TempDir(), t.TempDir()
	gone, busy := moving+rand.Text(), moving+rand.Text()
	put(t, private, gone+"/"+movingFile, "half")
	put(t, private, busy+"/"+movingFile, "half")
	old := time.Now().Add(-staleAfter - time.Hour)
	if err := os.Chtimes(filepath.Join(private, gone), old, old); err != nil {
		t.Fatal(err)
	}
	if err := Split(work, private, nil); err != nil {
		t.Fatal(err)
	}
	want(t, "private", private, map[string]string{busy + "/" + movingFile: "half"})
}

// The version before is put back while the files move, and its agent writes.
// What it wrote stays, and the next move takes it.
func TestSplitDeletesNothingWrittenMeanwhile(t *testing.T) {
	for at := 3; at <= 6; at++ {
		work, private := t.TempDir(), t.TempDir()
		put(t, work, ".pi/a.jsonl", "old words")
		put(t, work, ".pi/s/c.jsonl", "others")
		n := 0
		err := split(work, private, folders, func() error {
			if n++; n == at {
				put(t, work, ".pi/b.jsonl", "new words")
				put(t, work, ".pi/a.jsonl", "old words, and more")
			}
			return nil
		})
		got := files(t, private)
		for name, text := range files(t, work) {
			got["work/"+name] = text
		}
		all := slices.Collect(maps.Values(got))
		if !slices.Contains(all, "new words") || !slices.Contains(all, "old words, and more") {
			t.Errorf("at step %d: %v, and there is %q", at, err, got)
		}
		if err := Split(work, private, folders); err != nil {
			t.Fatal(err)
		}
		want(t, "work", work, map[string]string{"projects": "/", "samples": "/", "votes": "/"})
		if got := files(t, private); got[".pi/a.jsonl"] != "old words, and more" || got[".pi/b.jsonl"] != "new words" || got[".pi/s/c.jsonl"] != "others" {
			t.Errorf("at step %d, after the next move: %q", at, got)
		}
	}
}

// Files with more names than one, as package managers make them, take no
// more room than before, also when the move was cut off.
func TestSplitKeepsHardLinks(t *testing.T) {
	cut := errors.New("cut off")
	for stop := range 8 {
		work, private := t.TempDir(), t.TempDir()
		put(t, work, ".cache/a", "one")
		if err := errors.Join(os.Link(filepath.Join(work, ".cache/a"), filepath.Join(work, ".cache/b")), os.Link(filepath.Join(work, ".cache/a"), filepath.Join(work, "c"))); err != nil {
			t.Fatal(err)
		}
		n := 0
		if err := split(work, private, folders, func() error {
			if n++; n > stop {
				return cut
			}
			return nil
		}); err != nil && !errors.Is(err, cut) {
			t.Fatal(err)
		}
		if err := Split(work, private, folders); err != nil {
			t.Fatal(err)
		}
		var all []os.FileInfo
		for _, name := range []string{".cache/a", ".cache/b", "c"} {
			fi, err := os.Stat(filepath.Join(private, name))
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, fi)
		}
		if !os.SameFile(all[0], all[1]) || !os.SameFile(all[0], all[2]) {
			t.Errorf("cut off at step %d: more files than before", stop)
		}
	}
}

// The agent left a link where a project folder belongs, and something with the
// name the link would get: each keeps a name of its own.
func TestSplitNameForALinkIsTaken(t *testing.T) {
	work, private := t.TempDir(), t.TempDir()
	put(t, work, ".pi/a.jsonl", "words")
	put(t, work, "projects.before/big", "big")
	if err := os.Symlink(".pi", filepath.Join(work, "projects")); err != nil {
		t.Fatal(err)
	}
	if err := Split(work, private, folders); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(private, "projects.before", "big")); err != nil || string(b) != "big" {
		t.Errorf("projects.before/big: %q, %v", b, err)
	}
	if to, err := os.Readlink(filepath.Join(private, "projects.before.before")); err != nil || to != ".pi" {
		t.Errorf("the link: %q, %v", to, err)
	}
}
