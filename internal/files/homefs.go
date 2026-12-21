package files

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
)

// ErrFolderTooLarge means a folder holds more entries than one listing
// returns (MaxEntries), so it cannot be read whole.
var ErrFolderTooLarge = errors.New("files: folder has too many entries to read whole")

// FolderReader lists and opens the files of a person's home: what HomeFS
// needs of Lister.
type FolderReader interface {
	List(ctx context.Context, userID, path string) (Listing, error)
	Open(ctx context.Context, userID, path string) (io.ReadCloser, FileInfo, error)
}

// HomeFS is the folder root of userID's home as a read-only fs.FS, every
// call made with ctx. It sees only that folder: fs.ValidPath refuses
// names that climb out of it. A folder whose listing is cut short is an
// ErrFolderTooLarge, never read in part. Each folder is listed once.
func HomeFS(ctx context.Context, r FolderReader, userID, root string) fs.FS {
	return &homeFS{ctx: ctx, r: r, user: userID, root: root, lists: map[string][]Entry{}}
}

type homeFS struct {
	ctx   context.Context
	r     FolderReader
	user  string
	root  string
	mu    sync.Mutex
	lists map[string][]Entry
}

func (h *homeFS) full(name string) string {
	if name == "." {
		return h.root
	}
	return path.Join(h.root, name)
}

// list is the folder name's entries, sorted by name.
func (h *homeFS) list(name string) ([]Entry, error) {
	h.mu.Lock()
	got, ok := h.lists[name]
	h.mu.Unlock()
	if ok {
		return got, nil
	}
	l, err := h.r.List(h.ctx, h.user, h.full(name))
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, fs.ErrNotExist
	case err != nil:
		return nil, err
	case l.Truncated:
		return nil, ErrFolderTooLarge
	}
	got = slices.Clone(l.Entries)
	slices.SortFunc(got, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	h.mu.Lock()
	h.lists[name] = got
	h.mu.Unlock()
	return got, nil
}

// stat finds name in its parent's listing.
func (h *homeFS) stat(name string) (Entry, error) {
	if name == "." {
		if _, err := h.list("."); err != nil {
			return Entry{}, err
		}
		return Entry{Name: ".", IsDir: true}, nil
	}
	entries, err := h.list(path.Dir(name))
	if err != nil {
		return Entry{}, err
	}
	base := path.Base(name)
	i := slices.IndexFunc(entries, func(e Entry) bool { return e.Name == base })
	if i < 0 {
		return Entry{}, fs.ErrNotExist
	}
	return entries[i], nil
}

func (h *homeFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	e, err := h.stat(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	if e.IsDir {
		entries, err := h.list(name)
		if err != nil {
			return nil, &fs.PathError{Op: "open", Path: name, Err: err}
		}
		return &homeDir{info: entryInfo{e}, entries: entries}, nil
	}
	rc, _, err := h.r.Open(h.ctx, h.user, h.full(name))
	if errors.Is(err, ErrNotFound) {
		err = fs.ErrNotExist
	}
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return &homeFile{ReadCloser: rc, info: entryInfo{e}}, nil
}

// ReadDir lists the folder name, sorted by name.
func (h *homeFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	e, err := h.stat(name)
	if err == nil && !e.IsDir {
		err = errors.New("not a folder")
	}
	if err != nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: err}
	}
	entries, err := h.list(name)
	if err != nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: err}
	}
	return dirEntries(entries), nil
}

func dirEntries(entries []Entry) []fs.DirEntry {
	out := make([]fs.DirEntry, len(entries))
	for i, e := range entries {
		out[i] = fs.FileInfoToDirEntry(entryInfo{e})
	}
	return out
}

// entryInfo is an Entry as fs.FileInfo: folders 0o755, files 0o644.
type entryInfo struct{ e Entry }

func (i entryInfo) Name() string       { return i.e.Name }
func (i entryInfo) Size() int64        { return i.e.Size }
func (i entryInfo) ModTime() time.Time { return i.e.ModTime }
func (i entryInfo) IsDir() bool        { return i.e.IsDir }
func (i entryInfo) Sys() any           { return nil }
func (i entryInfo) Mode() fs.FileMode {
	if i.e.IsDir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}

type homeFile struct {
	io.ReadCloser
	info entryInfo
}

func (f *homeFile) Stat() (fs.FileInfo, error) { return f.info, nil }

type homeDir struct {
	info    entryInfo
	entries []Entry
	read    int
}

func (d *homeDir) Stat() (fs.FileInfo, error) { return d.info, nil }
func (d *homeDir) Close() error               { return nil }
func (d *homeDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.info.Name(), Err: errors.New("is a folder")}
}

// ReadDir follows fs.ReadDirFile: n <= 0 reads the rest at once.
func (d *homeDir) ReadDir(n int) ([]fs.DirEntry, error) {
	rest := d.entries[d.read:]
	if n > 0 {
		if len(rest) == 0 {
			return nil, io.EOF
		}
		rest = rest[:min(n, len(rest))]
	}
	d.read += len(rest)
	return dirEntries(rest), nil
}
