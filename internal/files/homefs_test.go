package files_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nebari-dev/javo/internal/files"
)

// memHome is a home held in memory: file paths to their content, folders
// implied by the paths.
type memHome struct {
	files     map[string]string
	truncated string // a folder whose listing is cut short
	opened    int
}

func (h *memHome) List(_ context.Context, user, dir string) (files.Listing, error) {
	if user != "alice" {
		return files.Listing{}, files.ErrNotFound
	}
	seen := map[string]bool{}
	var out files.Listing
	found := dir == ""
	for p, c := range h.files {
		rel, ok := strings.CutPrefix(p, dir+"/")
		if dir == "" {
			rel, ok = p, true
		}
		if !ok {
			continue
		}
		found = true
		name, rest, sub := strings.Cut(rel, "/")
		if seen[name] {
			continue
		}
		seen[name] = true
		e := files.Entry{Name: name, IsDir: sub, ModTime: time.Unix(1, 0)}
		if !sub && rest == "" {
			e.Size = int64(len(c))
		}
		out.Entries = append(out.Entries, e)
	}
	if !found {
		return files.Listing{}, files.ErrNotFound
	}
	out.Truncated = dir == h.truncated
	return out, nil
}

func (h *memHome) Open(_ context.Context, user, p string) (io.ReadCloser, files.FileInfo, error) {
	c, ok := h.files[p]
	if user != "alice" || !ok {
		return nil, files.FileInfo{}, files.ErrNotFound
	}
	h.opened++
	return io.NopCloser(strings.NewReader(c)), files.FileInfo{Name: path.Base(p), Size: int64(len(c))}, nil
}

func TestHomeFSServesAFolderOfTheHome(t *testing.T) {
	h := &memHome{files: map[string]string{
		"flows/report/SKILL.md":          "# Report",
		"flows/report/scripts/run.py":    "print(1)",
		"flows/report/data/a/b/in.csv":   "x\n1\n",
		"flows/other/secret.txt":         "not in the folder",
		"flows/report-old/workflow.yaml": "not in the folder either",
	}}
	fsys := files.HomeFS(context.Background(), h, "alice", "flows/report")
	if err := fstest.TestFS(fsys, "SKILL.md", "scripts/run.py", "data/a/b/in.csv"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(fsys, "../other/secret.txt"); err == nil {
		t.Fatal("a path that climbs out of the folder was served")
	}
}

func TestHomeFSRefusesAFolderItCannotListWhole(t *testing.T) {
	h := &memHome{files: map[string]string{"flows/report/a.txt": "a"}, truncated: "flows/report"}
	_, err := fs.ReadDir(files.HomeFS(context.Background(), h, "alice", "flows/report"), ".")
	if !errors.Is(err, files.ErrFolderTooLarge) {
		t.Fatalf("ReadDir of a truncated listing: %v, want ErrFolderTooLarge", err)
	}
}

func TestHomeFSMissingFolderIsNotExist(t *testing.T) {
	h := &memHome{files: map[string]string{"flows/report/a.txt": "a"}}
	_, err := fs.ReadDir(files.HomeFS(context.Background(), h, "alice", "flows/none"), ".")
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadDir of a missing folder: %v, want fs.ErrNotExist", err)
	}
}
