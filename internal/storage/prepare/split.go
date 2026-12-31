package prepare

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"syscall"

	"github.com/nebari-dev/javo/internal/appfiles"
)

// Split leaves on the volume work, which the apps made in a Slack channel
// have, only folders, the names of the folders at its top that hold them.
// Everything else there, the agent's saved conversations above all, moves to
// the volume private, which only the agent has. It makes the folders on both:
// the agent has those of work in the place of its own.
//
// Nothing is deleted before all of it is on private and written to the disk,
// and a file that is there already is not written again, so a move that was
// cut off goes on when it is started again. What private has of the same name
// and other content stays beside the new one, with .before after its name. No
// pod may have either volume meanwhile.
func Split(work, private string, folders []string) error {
	return split(work, private, folders, func() error { return nil })
}

// split is Split that asks step before each change; its error ends it.
func split(work, private string, folders []string, step func() error) error {
	from, err := os.OpenRoot(work)
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := os.OpenRoot(private)
	if err != nil {
		return err
	}
	defer to.Close()
	m := mover{from: from, to: to, step: step}
	if err := to.RemoveAll(moving); err != nil {
		return err
	}
	names, err := namesIn(from, ".")
	if err != nil {
		return err
	}
	var moved []string
	for _, name := range names {
		fi, err := from.Lstat(name)
		if err != nil {
			return err
		}
		ours := slices.Contains(folders, name)
		if name == lostFound || fi.IsDir() && (ours || name == appfiles.Store) {
			continue
		}
		as := name
		if ours {
			as += before
		}
		if err := m.copy(name, as); err != nil {
			return fmt.Errorf("move %q to the channel's private volume: %w", name, err)
		}
		moved = append(moved, name)
	}
	if err := sync(to, "."); err != nil {
		return err
	}
	for _, name := range moved {
		if err := step(); err != nil {
			return err
		}
		if err := from.RemoveAll(name); err != nil {
			return fmt.Errorf("take %q, which is on the channel's private volume now, off the other: %w", name, err)
		}
	}
	for _, name := range folders {
		if fi, err := to.Lstat(name); err == nil && !fi.IsDir() {
			if err := m.aside(name); err != nil {
				return err
			}
		}
		for _, root := range []*os.Root{from, to} {
			if err := root.Mkdir(name, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
		}
	}
	return errors.Join(sync(from, "."), sync(to, "."))
}

const (
	// moving is the file that is being written, at the top of private.
	moving = ".tapas-moving"
	before = ".before"
	// lostFound is the disk's own folder, which only root opens.
	lostFound = "lost+found"
)

type mover struct {
	from, to *os.Root
	step     func() error
}

// copy makes as on m.to what p is on m.from, with all in it.
func (m mover) copy(p, as string) error {
	fi, err := m.from.Lstat(p)
	if err != nil {
		return err
	}
	there, err := m.to.Lstat(as)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	switch {
	case fi.IsDir():
		return m.folder(p, as, fi, there)
	case fi.Mode()&fs.ModeSymlink != 0:
		words, err := m.from.Readlink(p)
		if err != nil {
			return err
		}
		if there != nil {
			if is, err := m.to.Readlink(as); err == nil && is == words {
				return nil
			}
		}
		if err := m.place(as, there); err != nil {
			return err
		}
		return m.to.Symlink(words, as)
	case fi.Mode().IsRegular():
		return m.file(p, as, fi, there)
	}
	return nil // a pipe or a socket: nothing in it lasts
}

// place asks for the next change and makes room for as.
func (m mover) place(as string, there fs.FileInfo) error {
	if err := m.step(); err != nil || there == nil {
		return err
	}
	return m.aside(as)
}

// aside gives what is at p on m.to another name.
func (m mover) aside(p string) error {
	for n, to := 1, p+before; ; n, to = n+1, fmt.Sprintf("%s%s%d", p, before, n+1) {
		if _, err := m.to.Lstat(to); errors.Is(err, fs.ErrNotExist) {
			return m.to.Rename(p, to)
		} else if err != nil {
			return err
		}
	}
}

func (m mover) folder(p, as string, fi, there fs.FileInfo) error {
	const open = 0o700
	mode := fi.Mode().Perm()
	if mode&open != open {
		// Else nothing in it is read, nor deleted later.
		if err := m.from.Chmod(p, mode|open); err != nil {
			return err
		}
	}
	switch {
	case there == nil || !there.IsDir():
		if err := m.place(as, there); err != nil {
			return err
		}
		if err := m.to.Mkdir(as, mode|open); err != nil {
			return err
		}
	case there.Mode()&open != open:
		if err := m.to.Chmod(as, mode|open); err != nil {
			return err
		}
	}
	names, err := namesIn(m.from, p)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := m.copy(path.Join(p, name), path.Join(as, name)); err != nil {
			return err
		}
	}
	return errors.Join(m.to.Chtimes(as, fi.ModTime(), fi.ModTime()), sync(m.to, as), m.to.Chmod(as, mode))
}

func (m mover) file(p, as string, fi, there fs.FileInfo) error {
	mode := fi.Mode().Perm()
	if mode&0o400 == 0 {
		if err := m.from.Chmod(p, mode|0o400); err != nil {
			return err
		}
	}
	if there != nil && there.Mode().IsRegular() && there.Size() == fi.Size() {
		if same, err := m.same(p, as); err != nil || same {
			return err
		}
	}
	if err := m.place(as, there); err != nil {
		return err
	}
	r, err := m.from.Open(p)
	if err != nil {
		return err
	}
	defer r.Close()
	w, err := m.to.OpenFile(moving, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	n, err := copyHoles(w, r)
	if err := errors.Join(err, w.Chmod(mode), w.Sync(), w.Close()); err != nil {
		return fmt.Errorf("%q: %w", p, err)
	}
	if n != fi.Size() {
		return fmt.Errorf("%q changed while it was read", p)
	}
	return errors.Join(m.to.Chtimes(moving, fi.ModTime(), fi.ModTime()), m.to.Rename(moving, as))
}

// same reports whether the files p and as hold the same.
func (m mover) same(p, as string) (bool, error) {
	a, err := m.from.Open(p)
	if err != nil {
		return false, err
	}
	defer a.Close()
	b, err := m.to.Open(as)
	if err != nil {
		return false, nil // not to be read: it stays, beside the new one
	}
	defer b.Close()
	one, two := make([]byte, block), make([]byte, block)
	for {
		n, err := io.ReadFull(a, one)
		k, _ := io.ReadFull(b, two)
		if !bytes.Equal(one[:n], two[:k]) {
			return false, nil
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return true, nil
		} else if err != nil {
			return false, err
		}
	}
}

const block = 64 << 10

// copyHoles copies r to w and leaves out the blocks of zeros, which a file
// with holes reads as: written out they could take more than the volume has.
func copyHoles(w *os.File, r io.Reader) (int64, error) {
	buf, zeros, size := make([]byte, block), make([]byte, block), int64(0)
	for {
		n, err := io.ReadFull(r, buf)
		if n > 0 && !bytes.Equal(buf[:n], zeros[:n]) {
			if _, err := w.WriteAt(buf[:n], size); err != nil {
				return size, err
			}
		}
		size += int64(n)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return size, w.Truncate(size)
		} else if err != nil {
			return size, err
		}
	}
}

// namesIn are the names in the folder p of root, in order.
func namesIn(root *os.Root, p string) ([]string, error) {
	f, err := root.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	slices.Sort(names)
	return names, err
}

// sync has the names in the folder p of root written to the disk.
func sync(root *os.Root, p string) error {
	f, err := root.Open(p)
	if err != nil {
		return err
	}
	err = f.Sync()
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) {
		err = nil // a file system that has no such thing for a folder
	}
	return errors.Join(err, f.Close())
}
