package files

import (
	"context"
	"errors"
	"path"
	"strings"
)

// WriteFile writes data as the file rel of the home (a non-empty path from
// CleanPath), making the folders on the way that are missing. Written over,
// a plain file keeps its mode; with exec, the file is one its owner may run
// afterwards, new or not. A folder, a link or anything else at rel is
// ErrExists and is left as it is, and the folders on the way that exist
// must be real folders (ErrNotFound otherwise), as for Save.
func (l *Lister) WriteFile(ctx context.Context, userID, rel string, data []byte, exec bool) error {
	addr, dir, name, unlock, err := l.lockFile(ctx, userID, rel)
	if err != nil {
		return err
	}
	defer unlock()
	if err := l.checkFolders(ctx, addr, dataDir, dir, true); err != nil {
		return err
	}
	if err := l.plainOrMissing(ctx, addr, dir, name); err != nil {
		return err
	}
	if exec {
		return l.remote.UploadExec(ctx, addr, dir, name, data)
	}
	return l.remote.Upload(ctx, addr, dir, name, data)
}

// DeleteFile deletes the plain file rel of the home (a non-empty path from
// CleanPath). A missing one is not an error; a folder or a link at rel is
// ErrExists and is left as it is.
func (l *Lister) DeleteFile(ctx context.Context, userID, rel string) error {
	addr, dir, name, unlock, err := l.lockFile(ctx, userID, rel)
	if err != nil {
		return err
	}
	defer unlock()
	switch err := l.checkFolders(ctx, addr, dataDir, dir, false); {
	case errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return err
	}
	if err := l.plainOrMissing(ctx, addr, dir, name); err != nil {
		return err
	}
	if err := l.remote.DeleteFile(ctx, addr, path.Join(dir, name)); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

// Executables names the plain files of the folder dir of the home (a path
// from CleanPath) that their owner may run, sorted.
func (l *Lister) Executables(ctx context.Context, userID, dir string) ([]string, error) {
	addr, err := l.pods.Ensure(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := l.checkFolders(ctx, addr, dataDir, dir, false); err != nil {
		return nil, err
	}
	return l.remote.Executables(ctx, addr, dir)
}

// lockFile starts a write of the file rel of userID's home: the address
// of the home, rel's folder and name, and the unlock of the file's lock,
// held until the caller is done.
func (l *Lister) lockFile(ctx context.Context, userID, rel string) (addr, dir, name string, unlock func(), err error) {
	dir, name = path.Split(rel)
	if name == "" {
		return "", "", "", nil, ErrNotFound
	}
	if addr, err = l.pods.Ensure(ctx, userID); err != nil {
		return "", "", "", nil, err
	}
	if unlock, err = l.saving.lock(ctx, userID+"\x00"+rel); err != nil {
		return "", "", "", nil, err
	}
	return addr, strings.TrimSuffix(dir, "/"), name, unlock, nil
}

// plainOrMissing is nil when name in folder dir is a plain file or nothing,
// and ErrExists for anything else: Stat sees links, a listing does not.
func (l *Lister) plainOrMissing(ctx context.Context, addr, dir, name string) error {
	switch _, err := l.remote.Stat(ctx, addr, dataDir, path.Join(dir, name)); {
	case errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return err
	}
	switch _, err := l.remote.FindFile(ctx, addr, dir, name); {
	case errors.Is(err, ErrNotFound):
		return ErrExists
	default:
		return err
	}
}
