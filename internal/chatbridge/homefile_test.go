package chatbridge

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// lockedHome makes home what the chat app's lock makes of it: a folder the
// bridge passes through but cannot open or list, as Landlock opens only
// some folders in it (~/chat-uploads, the project). It is opened again at
// the end of the test, for TempDir to remove it.
func lockedHome(t *testing.T, home string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs folder permissions that hold for the user")
	}
	if err := os.Chmod(home, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home, 0o755) })
}

// An image is read from its own folder: the bridge does not open the home,
// which the lock keeps closed.
func TestImagesAreReadInALockedHome(t *testing.T) {
	h := imageHome(t)
	lockedHome(t, h)
	f := imagePi(t, h, "fast/vision")
	_, srv := newBridge(t, f, nil)
	if got := send(t, srv.URL, `{"text":"what is this?","model":"fast/vision","images":["chat-uploads/c/a.png"]}`); got != http.StatusOK {
		t.Fatalf("status %d", got)
	}
	if got := f.prompted(); len(got) != 1 || len(got[0]) != 1 {
		t.Fatalf("pi got %v", got)
	}
}

// A document's text is read and saved beside it in a locked home too.
func TestDocumentTextIsSavedInALockedHome(t *testing.T) {
	home := t.TempDir()
	put(t, home, "chat-uploads/c1/report.docx", zipped(t, map[string]string{"word/document.xml": docxBody}))
	srv := extractBridge(t, home, "", time.Minute)
	lockedHome(t, home)
	status, got, e := extract(t, srv, "chat-uploads/c1/report.docx")
	if status != http.StatusOK || got.Text != "chat-uploads/c1/report.docx.md" {
		t.Fatalf("extract: %d %+v %+v", status, got, e)
	}
	if _, err := os.Stat(filepath.Join(home, "chat-uploads", "c1", "report.docx.md")); err != nil {
		t.Fatal(err)
	}
}

// Read from its own folder, a file is still not read through a link in
// any folder on the way, the top one included.
func TestFilesAreNotReadThroughALinkedFolder(t *testing.T) {
	h := imageHome(t)
	elsewhere := imageHome(t)
	if err := os.Symlink(filepath.Join(elsewhere, "chat-uploads", "c"), filepath.Join(h, "chat-uploads", "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(elsewhere, "chat-uploads"), filepath.Join(h, "uploads")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"chat-uploads/linked/a.png", "uploads/c/a.png"} {
		if _, err := readImages(h, []string{p}); err == nil {
			t.Errorf("%s: read through a link", p)
		}
	}
	if got, err := readImages(h, []string{"chat-uploads/c/a.png"}); err != nil || len(got) != 1 {
		t.Fatalf("readImages = %v, %v", got, err)
	}
}
