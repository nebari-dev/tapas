package chatbridge

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func openFileHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, f := range []string{"channels/c1/a.txt", "channels/c1/app/b.txt", ".ssh/key", "taxes/a.txt"} {
		put(t, home, f, []byte("in "+f))
	}
	for link, to := range map[string]string{
		"channels/c1/out": "../../.ssh/key", "channels/c1/abs": filepath.Join(home, ".ssh/key"), "channels/c1/dir": "../../.ssh", "channels/linked": "../.ssh",
	} {
		if err := os.Symlink(to, filepath.Join(home, link)); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func read(home, p string, folders ...string) string {
	f, _, err := copyOf(home, OpenFileBody{Path: p, Folders: folders})
	if err != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(f)
	return string(b)
}

// A file an open answer sends is one of its folders', by no link and no
// other name.
func TestAFileOfAnOpenAnswerIsOneOfItsFolders(t *testing.T) {
	t.Parallel()
	home := openFileHome(t)
	if err := syscall.Mkfifo(filepath.Join(home, "channels/c1/pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{
		"channels/c1/a.txt": "in channels/c1/a.txt", "channels/c1/app/b.txt": "in channels/c1/app/b.txt",
		"channels/c1/out": "", "channels/c1/abs": "", "channels/c1/dir/key": "", "channels/c1/../../taxes/a.txt": "", "taxes/a.txt": "",
		"channels/c1/pipe": "", "channels/c1/app": "", "channels/c1/none": "", "channels/linked/key": "", ".ssh/key": "",
	} {
		if got := read(home, p, "channels/c1", "channels/c1/app", "channels/linked", "../x"); got != want {
			t.Errorf("%s: %q, want %q", p, got, want)
		}
	}
	if got := read("", "a.txt", "."); got != "" {
		t.Errorf("no home: %q", got)
	}
}

// What the shell left running puts a link in the place of the file, or of
// a folder on the way, at any moment: nothing from elsewhere is ever sent.
func TestAFileSwappedForALinkIsNotFollowed(t *testing.T) {
	t.Parallel()
	home := openFileHome(t)
	put(t, home, ".ssh/b.txt", []byte("the key"))
	dir := filepath.Join(home, "channels/c1")
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.Rename(filepath.Join(dir, "app"), filepath.Join(dir, "was"))
			_ = os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(dir, "app"))
			_ = os.Remove(filepath.Join(dir, "app"))
			_ = os.Rename(filepath.Join(dir, "was"), filepath.Join(dir, "app"))
		}
	})
	sent := 0
	for range 5000 {
		got := read(home, "channels/c1/app/b.txt", "channels/c1/app", "channels/c1")
		if strings.Contains(got, "key") {
			t.Fatalf("sent %q", got)
		}
		if got != "" {
			sent++
		}
	}
	close(stop)
	wg.Wait()
	if sent == 0 {
		t.Error("never sent")
	}
}
