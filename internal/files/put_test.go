package files_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nebari-dev/javo/internal/files"
)

func put(l *files.Lister, dir, name, body string, limit int64) (string, error) {
	return l.Put(context.Background(), owner, dir, name, strings.NewReader(body), limit)
}

// A file is written into its folder, made if missing, under its own name.
func TestPutWritesANewFile(t *testing.T) {
	eachHome(t, map[string][]byte{"notes/a.txt": []byte("keep")}, func(t *testing.T, h testHome) {
		got, err := put(listerOf(h), "chat-uploads/c1", "report.pdf", "%PDF-1.7", 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if got != "report.pdf" {
			t.Errorf("name = %q", got)
		}
		want := map[string][]byte{"notes/a.txt": []byte("keep"), "chat-uploads/c1/report.pdf": []byte("%PDF-1.7")}
		if tree := h.tree(); !maps.EqualFunc(tree, want, bytes.Equal) {
			t.Fatalf("home = %q", tree)
		}
	})
}

// A name that is taken gets a number before its extension; the file that
// had it is kept.
func TestPutNeverReplacesAFile(t *testing.T) {
	eachHome(t, map[string][]byte{
		"chat-uploads/c1/report.pdf":   []byte("first"),
		"chat-uploads/c1/report-1.pdf": []byte("second"),
		"chat-uploads/c1/Makefile":     []byte("all:"),
	}, func(t *testing.T, h testHome) {
		l := listerOf(h)
		got, err := put(l, "chat-uploads/c1", "report.pdf", "third", 1<<20)
		if err != nil || got != "report-2.pdf" {
			t.Fatalf("Put = %q, %v; want report-2.pdf", got, err)
		}
		if got, err := put(l, "chat-uploads/c1", "Makefile", "b", 1<<20); err != nil || got != "Makefile-1" {
			t.Fatalf("Put = %q, %v; want Makefile-1", got, err)
		}
		tree := h.tree()
		if string(tree["chat-uploads/c1/report.pdf"]) != "first" || string(tree["chat-uploads/c1/report-2.pdf"]) != "third" {
			t.Fatalf("home = %q", tree)
		}
	})
}

// A link in the way, on the folders or as the name, is never written
// through: the name is passed over like any taken one, and a folder that
// is a link refuses the upload.
func TestPutNeverWritesThroughALink(t *testing.T) {
	for link, tree := range map[string]map[string][]byte{
		"chat-uploads":    {"notes/a.txt": []byte("keep")},
		"chat-uploads/c1": {"chat-uploads/c0/a.txt": []byte("keep")},
	} {
		t.Run(link, func(t *testing.T) {
			eachHome(t, tree, func(t *testing.T, h testHome) {
				h.link(link)
				before := h.tree()
				if _, err := put(listerOf(h), "chat-uploads/c1", "x.txt", "x", 1<<20); err == nil {
					t.Fatal("wrote through a link")
				}
				assertNothingWritten(t, h, before)
			})
		})
	}
	t.Run("the name", func(t *testing.T) {
		eachHome(t, map[string][]byte{"chat-uploads/c1/keep.txt": []byte("keep")}, func(t *testing.T, h testHome) {
			h.link("chat-uploads/c1/x.txt")
			got, err := put(listerOf(h), "chat-uploads/c1", "x.txt", "x", 1<<20)
			if err != nil || got != "x-1.txt" {
				t.Fatalf("Put = %q, %v; want x-1.txt", got, err)
			}
			if h.escaped() {
				t.Fatal("went through a link")
			}
		})
	})
}

// A body over the limit, or one that breaks off, leaves no file behind.
func TestPutLeavesNothingOnFailure(t *testing.T) {
	eachHome(t, map[string][]byte{"chat-uploads/c1/keep.txt": []byte("keep")}, func(t *testing.T, h testHome) {
		before := h.tree()
		if _, err := put(listerOf(h), "chat-uploads/c1", "big.bin", "0123456789", 9); !errors.Is(err, files.ErrTooLarge) {
			t.Fatalf("err = %v, want ErrTooLarge", err)
		}
		assertNothingWritten(t, h, before)
		broken := &failingReader{data: []byte("part of it"), err: io.ErrUnexpectedEOF}
		if _, err := listerOf(h).Put(context.Background(), owner, "chat-uploads/c1", "cut.bin", broken, 1<<20); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("err = %v, want the body's error", err)
		}
		assertNothingWritten(t, h, before)
	})
}

// Exactly the limit is allowed, and so is an empty file.
func TestPutAtTheLimit(t *testing.T) {
	eachHome(t, nil, func(t *testing.T, h testHome) {
		l := listerOf(h)
		if _, err := put(l, "up", "full.bin", "0123456789", 10); err != nil {
			t.Fatal(err)
		}
		if _, err := put(l, "up", "empty.txt", "", 10); err != nil {
			t.Fatal(err)
		}
		if tree := h.tree(); string(tree["up/full.bin"]) != "0123456789" {
			t.Fatalf("home = %q", tree)
		}
	})
}

// Only one name of a folder: a path, a dot name or nothing is refused.
func TestPutRefusesANameThatIsNotOne(t *testing.T) {
	for _, name := range []string{"", ".", "..", "a/b", `a\b`, "a\x00b"} {
		eachHome(t, nil, func(t *testing.T, h testHome) {
			if _, err := put(listerOf(h), "up", name, "x", 10); !errors.Is(err, files.ErrBadName) {
				t.Fatalf("Put(%q) err = %v, want ErrBadName", name, err)
			}
			if tree := h.tree(); len(tree) != 0 {
				t.Fatalf("home = %q", tree)
			}
		})
	}
}

// Two uploads of one name at once both land, under different names.
func TestPutOfOneNameAtOnceKeepsBoth(t *testing.T) {
	eachHome(t, nil, func(t *testing.T, h testHome) {
		g := gated{testHome: h, entered: make(chan struct{}, 2), release: make(chan struct{})}
		l := files.NewLister(stubEnsurer{addr: h.addr()}, g)
		var wg sync.WaitGroup
		names := make([]string, 2)
		for i := range names {
			wg.Go(func() {
				n, err := put(l, "up", "a.txt", "x", 10)
				if err != nil {
					t.Error(err)
				}
				names[i] = n
			})
		}
		<-g.entered
		<-g.entered
		close(g.release)
		wg.Wait()
		if names[0] == names[1] {
			t.Fatalf("both named %q", names[0])
		}
		if tree := h.tree(); len(tree) != 2 {
			t.Fatalf("home = %q", tree)
		}
	})
}

// A file written by Put is not executable.
func TestPutFileIsNotExecutable(t *testing.T) {
	h := newDiskRemote(t, nil)
	if _, err := put(listerOf(h), "up", "run.sh", "#!/bin/sh\n", 100); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(h.home, "up", "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o111 != 0 {
		t.Fatalf("mode = %v", fi.Mode())
	}
}

// RemoveFolder deletes a folder and what it holds; a missing one is not an
// error, and a link is never followed.
func TestRemoveFolder(t *testing.T) {
	eachHome(t, map[string][]byte{"chat-uploads/c1/a.txt": []byte("a"), "chat-uploads/c2/b.txt": []byte("b")}, func(t *testing.T, h testHome) {
		l := listerOf(h)
		if err := l.RemoveFolder(context.Background(), owner, "chat-uploads/c1"); err != nil {
			t.Fatal(err)
		}
		if err := l.RemoveFolder(context.Background(), owner, "chat-uploads/none"); err != nil {
			t.Fatalf("missing folder: %v", err)
		}
		want := map[string][]byte{"chat-uploads/c2/b.txt": []byte("b")}
		if tree := h.tree(); !maps.EqualFunc(tree, want, bytes.Equal) {
			t.Fatalf("home = %q", tree)
		}
		h.link("chat-uploads/c3")
		if err := l.RemoveFolder(context.Background(), owner, "chat-uploads/c3"); err != nil {
			t.Fatalf("link: %v", err)
		}
		if h.escaped() {
			t.Fatal("went through a link")
		}
	})
}

// Remove deletes one real file and says what it was. A folder, a link, a
// missing file and a file behind a link are not found, and stay.
func TestRemoveDeletesOnlyARealFile(t *testing.T) {
	home := map[string][]byte{"notes/a.py": []byte("abc"), "notes/sub/keep.txt": []byte("keep")}
	eachHome(t, home, func(t *testing.T, h testHome) {
		h.link("notes/link.py")
		h.link("out")
		l := listerOf(h)
		for _, rel := range []string{"", "notes", "notes/sub", "notes/nope.py", "notes/nope/a.py", "notes/link.py", "out/a.py"} {
			if _, err := l.Remove(context.Background(), owner, rel); !errors.Is(err, files.ErrNotFound) {
				t.Errorf("Remove(%q): err = %v, want ErrNotFound", rel, err)
			}
		}
		if tree := h.tree(); !maps.EqualFunc(tree, home, bytes.Equal) {
			t.Fatalf("a refused delete changed the home: %q", tree)
		}
		info, err := l.Remove(context.Background(), owner, "notes/a.py")
		if err != nil || info.Name != "a.py" || info.Size != 3 {
			t.Fatalf("Remove = %+v, %v", info, err)
		}
		want := map[string][]byte{"notes/sub/keep.txt": []byte("keep")}
		if tree := h.tree(); !maps.EqualFunc(tree, want, bytes.Equal) {
			t.Fatalf("home = %q", tree)
		}
		if h.escaped() {
			t.Error("went through a link")
		}
	})
}

// DeleteFolder is RemoveFolder that says when there is no such folder: a
// missing one, a file, a link and what is behind a link are not found.
func TestDeleteFolderDeletesOnlyARealFolder(t *testing.T) {
	home := map[string][]byte{"work/old/a.txt": []byte("a"), "work/old/deep/b.txt": []byte("b"), "work/keep.txt": []byte("k")}
	eachHome(t, home, func(t *testing.T, h testHome) {
		h.link("work/link")
		l := listerOf(h)
		for _, rel := range []string{"", "work/none", "none/old", "work/keep.txt", "work/link", "work/link/old"} {
			if err := l.DeleteFolder(context.Background(), owner, rel); !errors.Is(err, files.ErrNotFound) {
				t.Errorf("DeleteFolder(%q): err = %v, want ErrNotFound", rel, err)
			}
		}
		if tree := h.tree(); !maps.EqualFunc(tree, home, bytes.Equal) {
			t.Fatalf("a refused delete changed the home: %q", tree)
		}
		if err := l.DeleteFolder(context.Background(), owner, "work/old"); err != nil {
			t.Fatal(err)
		}
		want := map[string][]byte{"work/keep.txt": []byte("k")}
		if tree := h.tree(); !maps.EqualFunc(tree, want, bytes.Equal) {
			t.Fatalf("home = %q", tree)
		}
		if h.escaped() {
			t.Error("went through a link")
		}
	})
}

// DeleteFile asks rclone to delete the one file of the home mount.
func TestRcloneDeleteFile(t *testing.T) {
	var op, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		op, body = r.URL.Path, string(b)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	if err := (files.Rclone{HTTP: srv.Client()}).DeleteFile(context.Background(), strings.TrimPrefix(srv.URL, "http://"), "up/a.txt"); err != nil {
		t.Fatal(err)
	}
	if op != "/operations/deletefile" || body != `{"fs":"/home/user","remote":"up/a.txt"}` {
		t.Fatalf("got %s %s", op, body)
	}
}
