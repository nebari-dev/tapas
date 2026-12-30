package files_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nebari-dev/javo/internal/files"
)

// runnable says whether the file at p is a plain file its owner may run.
func runnable(t *testing.T, p string) bool {
	t.Helper()
	fi, err := os.Lstat(p)
	must(t, err)
	return fi.Mode().IsRegular() && fi.Mode().Perm()&0o100 != 0
}

// WriteFile writes one file of a home on disk: over a file it keeps the
// file's mode, a new file may run only when asked, the folders on the way
// are made, and a link or a folder in its place is left as it is.
func TestWriteFileKeepsTheModeOfWhatItWritesOver(t *testing.T) {
	home, outside := newDiskHome(t, map[string][]byte{"s/run.sh": []byte("echo 1\n"), "s/a.md": []byte("a\n")})
	must(t, os.Chmod(filepath.Join(home, "s/run.sh"), 0o755))
	must(t, os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(home, "s/link")))
	l := files.NewLister(stubEnsurer{addr: home}, files.Direct{})
	ctx := context.Background()

	must(t, l.WriteFile(ctx, owner, "s/run.sh", []byte("echo 2\n"), false))
	if got, _ := os.ReadFile(filepath.Join(home, "s/run.sh")); string(got) != "echo 2\n" || !runnable(t, filepath.Join(home, "s/run.sh")) {
		t.Errorf("run.sh = %q, may run %v", got, runnable(t, filepath.Join(home, "s/run.sh")))
	}
	must(t, l.WriteFile(ctx, owner, "s/new/go.sh", []byte("echo 3\n"), true))
	if !runnable(t, filepath.Join(home, "s/new/go.sh")) {
		t.Errorf("a new file asked to run may not")
	}
	must(t, l.WriteFile(ctx, owner, "s/b.md", []byte("b\n"), false))
	if runnable(t, filepath.Join(home, "s/b.md")) {
		t.Errorf("a new file not asked to run may")
	}
	if err := l.WriteFile(ctx, owner, "s/link", []byte("x"), false); !errors.Is(err, files.ErrExists) {
		t.Errorf("write over a link: %v, want ErrExists", err)
	}
	if err := l.WriteFile(ctx, owner, "s/new", []byte("x"), false); !errors.Is(err, files.ErrExists) {
		t.Errorf("write over a folder: %v, want ErrExists", err)
	}
	if fi, err := os.Lstat(filepath.Join(home, "s/link")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("link replaced: %v %v", fi, err)
	}
	untouched(t, outside)
}

// DeleteFile deletes one plain file, and nothing a link leads to.
func TestDeleteFileDeletesOnePlainFile(t *testing.T) {
	home, outside := newDiskHome(t, map[string][]byte{"s/a.md": []byte("a\n"), "s/b.md": []byte("b\n")})
	must(t, os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(home, "s/link")))
	l := files.NewLister(stubEnsurer{addr: home}, files.Direct{})
	ctx := context.Background()

	must(t, l.DeleteFile(ctx, owner, "s/a.md"))
	if _, err := os.Lstat(filepath.Join(home, "s/a.md")); !os.IsNotExist(err) {
		t.Errorf("a.md still there: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, "s/b.md")); err != nil {
		t.Errorf("b.md gone: %v", err)
	}
	must(t, l.DeleteFile(ctx, owner, "s/a.md"))
	must(t, l.DeleteFile(ctx, owner, "nowhere/a.md"))
	if err := l.DeleteFile(ctx, owner, "s/link"); !errors.Is(err, files.ErrExists) {
		t.Errorf("delete a link: %v, want ErrExists", err)
	}
	if err := l.DeleteFile(ctx, owner, "s"); !errors.Is(err, files.ErrExists) {
		t.Errorf("delete a folder: %v, want ErrExists", err)
	}
	untouched(t, outside)
}

// Executables names the plain files of a folder their owner may run.
func TestExecutablesNamesTheFilesThatMayRun(t *testing.T) {
	home, outside := newDiskHome(t, map[string][]byte{"s/run.sh": nil, "s/a.md": nil, "s/sub/x.sh": nil})
	must(t, os.Chmod(filepath.Join(home, "s/run.sh"), 0o755))
	must(t, os.Chmod(filepath.Join(home, "s/sub"), 0o755))
	must(t, os.Symlink("run.sh", filepath.Join(home, "s/link")))
	l := files.NewLister(stubEnsurer{addr: home}, files.Direct{})
	got, err := l.Executables(context.Background(), owner, "s")
	must(t, err)
	if !slices.Equal(got, []string{"run.sh"}) {
		t.Errorf("Executables = %v, want [run.sh]", got)
	}
	untouched(t, outside)
}

// Behind a file pod or on disk, WriteFile, DeleteFile and Executables
// never go through a link, on the way or at the name: rclone would follow
// one named directly.
func TestOneFileCallsDoNotGoThroughALink(t *testing.T) {
	eachHome(t, map[string][]byte{"s/a.md": []byte("a")}, func(t *testing.T, h testHome) {
		h.link("link")
		h.link("s/link")
		l := listerOf(h)
		ctx := context.Background()
		for _, p := range []string{"link/x.md", "s/link"} {
			if err := l.WriteFile(ctx, owner, p, []byte("x"), true); err == nil {
				t.Errorf("WriteFile(%q) went ahead", p)
			}
		}
		if err := l.DeleteFile(ctx, owner, "s/link"); !errors.Is(err, files.ErrExists) {
			t.Errorf("DeleteFile of a link: %v, want ErrExists", err)
		}
		must(t, l.DeleteFile(ctx, owner, "link/x.md"))
		if _, err := l.Executables(ctx, owner, "link"); !errors.Is(err, files.ErrNotFound) {
			t.Errorf("Executables under a link: %v, want ErrNotFound", err)
		}
		if h.escaped() {
			t.Error("went through a link")
		}
		if got := h.tree(); len(got) != 1 || string(got["s/a.md"]) != "a" {
			t.Errorf("home now %v", got)
		}
	})
}
