package apitest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	pathpkg "path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/files"
)

type StubFilesLister struct {
	// Mu guards every field: the gateway refreshes listings in the background.
	Mu        sync.Mutex
	Entries   []files.Entry
	Truncated bool
	Err       error
	Calls     int
	User      string
	Path      string
	Group     string // dir of the last ListGroup call
	Released  []string
	Touched   []string
	// StartingFor answers ErrHomeStarting to that many List calls first.
	StartingFor int

	// Open serves content as the file named in the path, with size set to
	// the file's listed size (len(content) when zero).
	Content string
	Size    int64
	Opened  []string
	// Body, when set, replaces the content reader.
	Body io.ReadCloser
	// Tree, when set, is the home's files by path: List and Open answer
	// from it, a folder being any prefix of a path.
	Tree map[string]string
	// ModTime is the opened file's modification time.
	ModTime time.Time

	// Save records each call as "user:path:version:data" and answers
	// SaveErr, or the saved file with SavedAt as its modification time.
	Saved   []string
	SaveErr error
	SavedAt time.Time

	// Unpack reads the whole archive, records each call as
	// "user:path:bytes:entries:replace:what it read" and answers UnpackErr, or the
	// folder with one file of the bytes read.
	Unpacks   []string
	UnpackErr error

	// Put reads the whole body, records each call as
	// "user:dir/name:limit:what it read" and answers PutErr, or PutName
	// (name when empty). RemoveFolder records "user:path" in Removed and
	// answers the next of RemoveErrs, nil once they are used up.
	Puts       []string
	PutErr     error
	PutName    string
	Removed    []string
	RemoveErrs []error
}

func (f *StubFilesLister) Put(_ context.Context, userID, dir, name string, body io.Reader, limit int64) (string, error) {
	data, err := io.ReadAll(body)
	f.Mu.Lock()
	defer f.Mu.Unlock()
	f.Puts = append(f.Puts, fmt.Sprintf("%s:%s:%d:%s", userID, pathpkg.Join(dir, name), limit, data))
	if err != nil {
		return "", err
	}
	if f.PutErr != nil {
		return "", f.PutErr
	}
	if f.PutName != "" {
		return f.PutName, nil
	}
	return name, nil
}

func (f *StubFilesLister) RemoveFolder(_ context.Context, userID, path string) error {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	f.Removed = append(f.Removed, userID+":"+path)
	if len(f.RemoveErrs) == 0 {
		return nil
	}
	err := f.RemoveErrs[0]
	f.RemoveErrs = f.RemoveErrs[1:]
	return err
}

func (f *StubFilesLister) Unpack(_ context.Context, userID, path string, archive io.Reader, limits files.UploadLimits, replace bool) (files.Unpacked, error) {
	data, err := io.ReadAll(archive)
	f.Mu.Lock()
	defer f.Mu.Unlock()
	f.Unpacks = append(f.Unpacks, fmt.Sprintf("%s:%s:%d:%d:%t:%s", userID, path, limits.Bytes, limits.Entries, replace, data))
	if err != nil {
		return files.Unpacked{}, err
	}
	if f.UnpackErr != nil {
		return files.Unpacked{}, f.UnpackErr
	}
	return files.Unpacked{Path: path, Files: 1, Bytes: int64(len(data)), Replaced: replace}, nil
}

func (f *StubFilesLister) Save(_ context.Context, userID, path string, data []byte, version string) (files.FileInfo, error) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	f.Saved = append(f.Saved, userID+":"+path+":"+version+":"+string(data))
	if f.SaveErr != nil {
		return files.FileInfo{}, f.SaveErr
	}
	return files.FileInfo{Name: pathpkg.Base(path), Size: int64(len(data)), ModTime: f.SavedAt}, nil
}

func (f *StubFilesLister) Open(_ context.Context, userID, path string) (io.ReadCloser, files.FileInfo, error) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	f.Opened = append(f.Opened, userID+":"+path)
	if f.Err != nil {
		return nil, files.FileInfo{}, f.Err
	}
	if f.Tree != nil {
		body, ok := f.Tree[path]
		if !ok {
			return nil, files.FileInfo{}, files.ErrNotFound
		}
		return io.NopCloser(strings.NewReader(body)), files.FileInfo{Name: pathpkg.Base(path), Size: int64(len(body))}, nil
	}
	size := f.Size
	if size == 0 {
		size = int64(len(f.Content))
	}
	info := files.FileInfo{Name: pathpkg.Base(path), Size: size, ModTime: f.ModTime}
	if f.Body != nil {
		return f.Body, info, nil
	}
	return io.NopCloser(strings.NewReader(f.Content)), info, nil
}

func (f *StubFilesLister) Release(_ context.Context, userID string) error {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	f.Released = append(f.Released, userID)
	return nil
}

func (f *StubFilesLister) Touch(userID string) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	f.Touched = append(f.Touched, userID)
}

func (f *StubFilesLister) List(_ context.Context, userID, path string) (files.Listing, error) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	f.Calls++
	f.User, f.Path = userID, path
	if f.StartingFor > 0 {
		f.StartingFor--
		return files.Listing{}, files.ErrHomeStarting
	}
	if f.Tree != nil {
		return f.treeListing(path)
	}
	return files.Listing{Entries: f.Entries, Truncated: f.Truncated}, f.Err
}

// treeListing is the folder dir of Tree, its entries sorted by name.
func (f *StubFilesLister) treeListing(dir string) (files.Listing, error) {
	prefix := strings.TrimSuffix(dir, "/") + "/"
	if dir == "" {
		prefix = ""
	}
	seen := map[string]files.Entry{}
	for p, body := range f.Tree {
		rest, ok := strings.CutPrefix(p, prefix)
		if !ok {
			continue
		}
		name, _, isDir := strings.Cut(rest, "/")
		seen[name] = files.Entry{Name: name, IsDir: isDir, Size: map[bool]int64{false: int64(len(body))}[isDir]}
	}
	if len(seen) == 0 {
		return files.Listing{}, files.ErrNotFound
	}
	var out files.Listing
	for _, name := range slices.Sorted(maps.Keys(seen)) {
		out.Entries = append(out.Entries, seen[name])
	}
	return out, nil
}

func (f *StubFilesLister) ListGroup(_ context.Context, userID, dir, path string) (files.Listing, error) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	f.Calls++
	f.User, f.Group, f.Path = userID, dir, path
	return files.Listing{Entries: f.Entries, Truncated: f.Truncated}, f.Err
}

func GroupFilesFixture(t *testing.T, l *StubFilesLister, folders ...any) *Fixture {
	t.Helper()
	return New(t, Options{Files: l, Groups: StubGroups{"/org/data-science"}}, folders...)
}

// GetFiles sends one request through the whole gateway, signed in as
// alice unless anonymous is set.
func GetFiles(t *testing.T, l *StubFilesLister, anonymous bool, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	f := New(t, Options{Files: l})
	var c *http.Cookie
	if !anonymous {
		c = f.Session("alice")
	}
	return f.Do(method, target, "", c)
}

func DecodeFilesBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return m
}

type BrokenBody struct{ Sent bool }

func (b *BrokenBody) Read(p []byte) (int, error) {
	if b.Sent {
		return 0, errors.New("pod released")
	}
	b.Sent = true
	return copy(p, "partial"), nil
}

func (b *BrokenBody) Close() error { return nil }
