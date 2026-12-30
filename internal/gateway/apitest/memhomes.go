package apitest

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	pathpkg "path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nebari-dev/javo/internal/files"
)

// MemHomes is every person's home in memory, keyed "<person>/<path>" to the
// file's content; folders are implied by the paths. It is a
// storage.Homes for tests that read or write whole folders.
type MemHomes struct {
	Mu    sync.Mutex
	Files map[string]string
	// Listed is every folder List was asked for, "<person>/<dir>", in order.
	Listed []string
	// BeforeList, when set, runs before each List (outside Mu): a test
	// makes a listing slow with it, or fails it.
	BeforeList func(ctx context.Context, dir string) error
	// BeforeUnpack, when set, runs before each Unpack, which fails with its
	// error; AfterUnpack runs after each Unpack that wrote its files (both
	// outside Mu): a test changes something while a folder is written.
	BeforeUnpack func() error
	AfterUnpack  func()
	// BeforeWrite, when set, runs before each WriteFile, which fails with
	// its error (outside Mu).
	BeforeWrite func(person, p string) error
	// Runnable is the files written to be run, keyed as Files.
	Runnable map[string]bool
}

// NewMemHomes is homes holding files, keyed "<person>/<path>".
func NewMemHomes(files map[string]string) *MemHomes {
	m := &MemHomes{Files: map[string]string{}, Runnable: map[string]bool{}}
	for k, v := range files {
		m.Files[k] = v
	}
	return m
}

// Get is the content of person's file p and whether it is there.
func (m *MemHomes) Get(person, p string) (string, bool) {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	c, ok := m.Files[person+"/"+p]
	return c, ok
}

// Under is person's files under the folder dir, keyed by their path
// relative to it.
func (m *MemHomes) Under(person, dir string) map[string]string {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	out := map[string]string{}
	for k, v := range m.Files {
		if rel, ok := strings.CutPrefix(k, person+"/"+dir+"/"); ok {
			out[rel] = v
		}
	}
	return out
}

func (m *MemHomes) List(ctx context.Context, userID, dir string) (files.Listing, error) {
	if m.BeforeList != nil {
		if err := m.BeforeList(ctx, dir); err != nil {
			return files.Listing{}, err
		}
	}
	m.Mu.Lock()
	defer m.Mu.Unlock()
	m.Listed = append(m.Listed, userID+"/"+dir)
	prefix := userID + "/"
	if dir != "" {
		prefix += dir + "/"
	}
	seen := map[string]bool{}
	var out files.Listing
	for k, c := range m.Files {
		rel, ok := strings.CutPrefix(k, prefix)
		if !ok {
			continue
		}
		name, _, sub := strings.Cut(rel, "/")
		if seen[name] {
			continue
		}
		seen[name] = true
		e := files.Entry{Name: name, IsDir: sub, ModTime: time.Unix(1, 0)}
		if !sub {
			e.Size = int64(len(c))
		}
		out.Entries = append(out.Entries, e)
	}
	if len(seen) == 0 && dir != "" {
		return files.Listing{}, files.ErrNotFound
	}
	return out, nil
}

func (m *MemHomes) ListGroup(context.Context, string, string, string) (files.Listing, error) {
	return files.Listing{}, files.ErrNotFound
}

func (m *MemHomes) Open(_ context.Context, userID, p string) (io.ReadCloser, files.FileInfo, error) {
	c, ok := m.Get(userID, p)
	if !ok {
		return nil, files.FileInfo{}, files.ErrNotFound
	}
	return io.NopCloser(strings.NewReader(c)), files.FileInfo{Name: pathpkg.Base(p), Size: int64(len(c)), ModTime: time.Unix(1, 0)}, nil
}

func (m *MemHomes) Save(_ context.Context, userID, p string, data []byte, _ string) (files.FileInfo, error) {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	m.Files[userID+"/"+p] = string(data)
	return files.FileInfo{Name: pathpkg.Base(p), Size: int64(len(data))}, nil
}

// Unpack writes the archive's regular files under the folder p, refusing
// one that exists unless replace; nothing is written when any entry is
// refused or the limits are passed.
func (m *MemHomes) Unpack(_ context.Context, userID, p string, archive io.Reader, limits files.UploadLimits, replace bool) (files.Unpacked, error) {
	if m.BeforeUnpack != nil {
		if err := m.BeforeUnpack(); err != nil {
			return files.Unpacked{}, err
		}
	}
	zr, err := gzip.NewReader(archive)
	if err != nil {
		return files.Unpacked{}, files.ErrBadArchive
	}
	tr := tar.NewReader(zr)
	got := map[string]string{}
	var out files.Unpacked
	for n := 1; ; n++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return files.Unpacked{}, files.ErrBadArchive
		}
		if n > limits.Entries {
			return files.Unpacked{}, files.ErrTooManyEntries
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		name, err := files.CleanPath(h.Name)
		if h.Typeflag != tar.TypeReg || err != nil || name == "" || strings.HasPrefix(h.Name, "/") {
			return files.Unpacked{}, &files.BadEntryError{Name: h.Name}
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return files.Unpacked{}, files.ErrBadArchive
		}
		if out.Bytes += int64(len(b)); out.Bytes > limits.Bytes {
			return files.Unpacked{}, files.ErrTooLarge
		}
		got[name] = string(b)
		out.Files++
	}
	if err := m.write(userID, p, got, replace, &out); err != nil {
		return files.Unpacked{}, err
	}
	if m.AfterUnpack != nil {
		m.AfterUnpack()
	}
	out.Path = p
	return out, nil
}

// write puts got under person's folder p, replacing what is there only
// with replace.
func (m *MemHomes) write(person, p string, got map[string]string, replace bool, out *files.Unpacked) error {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	if _, ok := m.Files[person+"/"+p]; ok {
		// Only a folder is replaced, never a file.
		return files.ErrExists
	}
	prefix := person + "/" + p + "/"
	for k := range m.Files {
		if strings.HasPrefix(k, prefix) {
			if !replace {
				return files.ErrExists
			}
			delete(m.Files, k)
			out.Replaced = true
		}
	}
	for k, v := range got {
		m.Files[prefix+k] = v
	}
	return nil
}

func (m *MemHomes) Put(_ context.Context, userID, dir, name string, body io.Reader, limit int64) (string, error) {
	b, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(b)) > limit {
		return "", files.ErrTooLarge
	}
	m.Mu.Lock()
	defer m.Mu.Unlock()
	m.Files[userID+"/"+pathpkg.Join(dir, name)] = string(b)
	return name, nil
}

func (m *MemHomes) RemoveFolder(_ context.Context, userID, p string) error {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	for k := range m.Files {
		if strings.HasPrefix(k, userID+"/"+p+"/") {
			delete(m.Files, k)
			delete(m.Runnable, k)
		}
	}
	return nil
}

// WriteFile writes person's file p; a folder there is ErrExists. With
// exec the file is one that may run.
func (m *MemHomes) WriteFile(_ context.Context, userID, p string, data []byte, exec bool) error {
	if m.BeforeWrite != nil {
		if err := m.BeforeWrite(userID, p); err != nil {
			return err
		}
	}
	m.Mu.Lock()
	defer m.Mu.Unlock()
	for k := range m.Files {
		if strings.HasPrefix(k, userID+"/"+p+"/") {
			return files.ErrExists
		}
	}
	m.Files[userID+"/"+p] = string(data)
	if exec {
		m.Runnable[userID+"/"+p] = true
	}
	return nil
}

// DeleteFile deletes person's file p; a missing one is not an error.
func (m *MemHomes) DeleteFile(_ context.Context, userID, p string) error {
	m.RemoveFile(userID, p)
	return nil
}

// Executables names the files of person's folder dir that may run.
func (m *MemHomes) Executables(_ context.Context, userID, dir string) ([]string, error) {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	var names []string
	for k := range m.Runnable {
		if _, ok := m.Files[k]; ok && pathpkg.Dir(k) == userID+"/"+dir {
			names = append(names, pathpkg.Base(k))
		}
	}
	slices.Sort(names)
	return names, nil
}

// RemoveFile deletes person's file p.
func (m *MemHomes) RemoveFile(person, p string) {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	delete(m.Files, person+"/"+p)
	delete(m.Runnable, person+"/"+p)
}

func (m *MemHomes) Release(context.Context, string) error { return nil }
func (m *MemHomes) Touch(string)                          {}
