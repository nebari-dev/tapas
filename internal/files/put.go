package files

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	// ErrBadName means a name is not one name of a folder.
	ErrBadName = errors.New("files: not a file name")
	// ErrNoSpace means the home has no room left for the file.
	ErrNoSpace = errors.New("files: no space left in the home")
)

// maxNameTries is how many numbered names Put tries before it gives up
// with ErrExists.
const maxNameTries = 1000

// Put writes what body holds as a new file called name in the folder dir
// of the home (a path from CleanPath; made if missing) and returns the name
// the file got. It never replaces anything: when name is taken, by a file,
// a folder or a link, a number goes before its extension (report-1.pdf,
// report-2.pdf and so on). At most limit bytes are written; one more is
// ErrTooLarge. A full home is ErrNoSpace. A write that fails part way
// leaves no file behind, and the body's own error is returned when reading
// it failed.
//
// The folders on the way must be real folders, as for Save, and the name is
// checked with Stat, which sees links. Two uploads of one name through this
// Lister at once get different names.
func (l *Lister) Put(ctx context.Context, userID, dir, name string, body io.Reader, limit int64) (string, error) {
	if !oneName(name) {
		return "", ErrBadName
	}
	addr, err := l.pods.Ensure(ctx, userID)
	if err != nil {
		return "", err
	}
	got, release, err := l.reserve(ctx, addr, userID, dir, name)
	if err != nil {
		return "", err
	}
	defer release()
	rel := path.Join(dir, got)
	read := &readRecorder{r: &limitReader{r: body, left: limit}}
	if err := l.remote.UploadStream(ctx, addr, dir, got, read); err != nil {
		l.deleteLeft(ctx, addr, rel)
		if read.err != nil {
			return "", read.err
		}
		return "", noSpace(err)
	}
	return got, nil
}

// reserve finds the first free name like name in dir and holds it for the
// caller until release is called. The folders on the way are checked
// first.
func (l *Lister) reserve(ctx context.Context, addr, userID, dir, name string) (string, func(), error) {
	unlock, err := l.saving.lock(ctx, userID+"\x00"+dir)
	if err != nil {
		return "", nil, err
	}
	defer unlock()
	if err := l.checkFolders(ctx, addr, dataDir, dir, true); err != nil {
		return "", nil, err
	}
	base, ext := splitExt(name)
	for i := range maxNameTries {
		try := name
		if i > 0 {
			try = base + "-" + strconv.Itoa(i) + ext
		}
		key := userID + "\x00" + path.Join(dir, try)
		if l.isReserved(key) {
			continue
		}
		_, err := l.remote.Stat(ctx, addr, dataDir, path.Join(dir, try))
		if err == nil {
			continue
		}
		if !errors.Is(err, ErrNotFound) {
			return "", nil, err
		}
		l.mu.Lock()
		if l.reserved == nil {
			l.reserved = map[string]bool{}
		}
		l.reserved[key] = true
		l.mu.Unlock()
		return try, func() {
			l.mu.Lock()
			delete(l.reserved, key)
			l.mu.Unlock()
		}, nil
	}
	return "", nil, ErrExists
}

func (l *Lister) isReserved(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reserved[key]
}

// deleteLeft deletes what a failed write left at rel, even after ctx ended
// (the client went away). A failure is only logged, without the path or
// rclone's words, which may name a person's file.
func (l *Lister) deleteLeft(ctx context.Context, addr, rel string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := l.remote.DeleteFile(ctx, addr, rel); err != nil && !errors.Is(err, ErrNotFound) {
		slog.Warn("delete a failed upload", "timedOut", ctx.Err() != nil)
	}
}

// RemoveFolder deletes the folder rel of the home (a non-empty path from
// CleanPath) and everything in it. A folder that is missing, or is not a
// real folder (a link), is left as it is, and that is not an error.
func (l *Lister) RemoveFolder(ctx context.Context, userID, rel string) error {
	if rel == "" {
		return ErrNotFound
	}
	if err := l.DeleteFolder(ctx, userID, rel); !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

// DeleteFolder is RemoveFolder that answers ErrNotFound for a folder that is
// missing or is not a real folder. Once the delete has begun it goes on when
// ctx ends (the client went away), so it does not stop half way.
func (l *Lister) DeleteFolder(ctx context.Context, userID, rel string) error {
	if rel == "" {
		return ErrNotFound
	}
	addr, err := l.pods.Ensure(ctx, userID)
	if err != nil {
		return err
	}
	unlock, err := l.saving.lock(ctx, userID+"\x00"+rel)
	if err != nil {
		return err
	}
	defer unlock()
	parent, _ := path.Split(rel)
	if err := l.checkFolders(ctx, addr, dataDir, strings.TrimSuffix(parent, "/"), false); err != nil {
		return err
	}
	e, err := l.remote.Stat(ctx, addr, dataDir, rel)
	if err != nil {
		return err
	}
	if !e.IsDir {
		return ErrNotFound
	}
	return l.remote.Purge(context.WithoutCancel(ctx), addr, rel)
}

// Remove deletes the file at rel, a non-empty path from CleanPath, and
// returns what it was. It deletes only what Open would open: a missing
// file, a folder, a link and anything behind a link are ErrNotFound. It
// waits for a save of the file under way.
func (l *Lister) Remove(ctx context.Context, userID, rel string) (FileInfo, error) {
	dir, name := path.Split(rel)
	if name == "" {
		return FileInfo{}, ErrNotFound
	}
	dir = strings.TrimSuffix(dir, "/")
	addr, err := l.pods.Ensure(ctx, userID)
	if err != nil {
		return FileInfo{}, err
	}
	unlock, err := l.saving.lock(ctx, userID+"\x00"+rel)
	if err != nil {
		return FileInfo{}, err
	}
	defer unlock()
	if err := l.checkFolders(ctx, addr, dataDir, dir, false); err != nil {
		return FileInfo{}, err
	}
	e, err := l.remote.FindFile(ctx, addr, dir, name)
	if err != nil {
		return FileInfo{}, err
	}
	if err := l.remote.DeleteFile(ctx, addr, rel); err != nil {
		return FileInfo{}, err
	}
	return infoOf(e), nil
}

// oneName reports whether name is one name of a folder: not empty, not a
// dot name, without a slash, a backslash or a NUL.
func oneName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}

// splitExt splits name before its extension; a name that is all extension
// (.env) has none.
func splitExt(name string) (string, string) {
	ext := path.Ext(name)
	if ext == name {
		ext = ""
	}
	return strings.TrimSuffix(name, ext), ext
}

// noSpace is err as ErrNoSpace when it says the disk or the home's quota is
// full: the system's error here, rclone's words through a file pod.
func noSpace(err error) error {
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return errors.Join(ErrNoSpace, err)
	}
	if s := err.Error(); strings.Contains(s, "no space left on device") || strings.Contains(s, "disk quota exceeded") {
		return errors.Join(ErrNoSpace, err)
	}
	return err
}

// limitReader reads r up to left bytes; one more is ErrTooLarge.
type limitReader struct {
	r    io.Reader
	left int64
}

func (c *limitReader) Read(p []byte) (int, error) {
	if c.left < 0 {
		return 0, ErrTooLarge
	}
	if int64(len(p)) > c.left+1 {
		p = p[:c.left+1]
	}
	n, err := c.r.Read(p)
	if c.left -= int64(n); c.left < 0 {
		return n + int(c.left), ErrTooLarge
	}
	return n, err
}
