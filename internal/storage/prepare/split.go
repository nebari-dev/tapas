package prepare

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nebari-dev/javo/internal/appfiles"
)

// Split leaves on the volume work, which the apps made in a Slack channel
// have, only folders, the names of the folders at its top that hold them.
// Everything else there, the agent's saved conversations above all, moves to
// the volume private, which only the agent has. It makes the folders on both:
// the agent has those of work in the place of its own.
//
// Nothing is deleted before all of it is on private and written to the disk,
// and then only what still is as its copy, so what is written on work
// meanwhile stays and ends the move with an error. A file that is on private
// already is not written again, so a move that was cut off goes on when it is
// started again. What private has of the same name and other content gets
// another name beside the new one (before).
//
// No pod is to have either volume meanwhile. Should a second Split run all
// the same, such as one on a node that was cut off, neither writes over what
// the other wrote: one of them may fail, and no file is lost.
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
	m := mover{from: from, to: to, step: step, tmp: moving + rand.Text(), links: map[inode]string{}}
	if err := to.Mkdir(m.tmp, 0o700); err != nil {
		return err
	}
	defer to.RemoveAll(m.tmp)
	m.tidy()
	names, err := namesIn(from, ".")
	if err != nil {
		return err
	}
	moved := map[string]string{}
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
		if ours || strings.HasPrefix(name, moving) {
			as += before
			for slices.Contains(names, as) {
				as += before
			}
		}
		if err := m.copy(name, as); err != nil {
			return fmt.Errorf("move %q to the channel's private volume: %w", name, err)
		}
		moved[name] = as
	}
	if err := sync(to, "."); err != nil {
		return err
	}
	for _, name := range names {
		if as, ok := moved[name]; ok {
			if err := m.drop(name, as); err != nil {
				return fmt.Errorf("take %q off the volume of the channel's apps: %w", name, err)
			}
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
	// moving and a random word is the name of the folder at the top of
	// private that a mover writes its files in, one at a time as movingFile,
	// before they get their names.
	moving     = ".tapas-moving-"
	movingFile = "file"
	// staleAfter is how old the folder of a mover is when that is gone: it is
	// more than a move may take (channelPrepareDeadline).
	staleAfter = 2 * time.Hour
	// before is what follows the name of a file that made room for another.
	before = ".before"
	// lostFound is the disk's own folder, which only root opens.
	lostFound = "lost+found"
)

type mover struct {
	from, to *os.Root
	step     func() error
	// tmp is the mover's own folder on to.
	tmp string
	// links is where on to the files are that have more names than one.
	links map[inode]string
}

// inode is a file, whatever its names.
type inode struct{ dev, ino uint64 }

// linked is which file fi is, when it has more names than one.
func linked(fi fs.FileInfo) (inode, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Nlink < 2 {
		return inode{}, false
	}
	return inode{uint64(st.Dev), uint64(st.Ino)}, true //nolint:unconvert // 32 bits on some systems
}

// tidy takes away what movers that were cut off left. Theirs is told from
// that of one still at work by its age, by the clock of the volume, and
// nothing but the file a mover writes is deleted.
func (m mover) tidy() {
	own, err := m.to.Lstat(m.tmp)
	if err != nil {
		return
	}
	names, _ := namesIn(m.to, ".")
	for _, name := range names {
		fi, err := m.to.Lstat(name)
		if err == nil && fi.IsDir() && len(name) == len(m.tmp) && strings.HasPrefix(name, moving) && own.ModTime().Sub(fi.ModTime()) > staleAfter {
			_ = m.to.Remove(path.Join(name, movingFile))
			_ = m.to.Remove(name)
		}
	}
}

// copy makes as on m.to what p is on m.from, with all in it. It never writes
// over anything: where something came to be there meanwhile, it looks again.
func (m mover) copy(p, as string) error {
	for range 10 {
		if err := m.copyOnce(p, as); !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return fmt.Errorf("%q is being changed by something else", as)
}

func (m mover) copyOnce(p, as string) error {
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
		if there != nil && m.sameLink(p, as) {
			return nil
		}
		words, err := m.from.Readlink(p)
		if err != nil {
			return err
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

func (m mover) sameLink(p, as string) bool {
	a, err := m.from.Readlink(p)
	b, err2 := m.to.Readlink(as)
	return err == nil && err2 == nil && a == b
}

// place asks for the next change and makes room for as.
func (m mover) place(as string, there fs.FileInfo) error {
	if err := m.step(); err != nil || there == nil {
		return err
	}
	return m.aside(as)
}

// aside gives what is at p on m.to a name nothing else has.
func (m mover) aside(p string) error {
	err := m.to.Rename(p, p+before+"-"+strings.ToLower(rand.Text()[:8]))
	if errors.Is(err, fs.ErrNotExist) {
		return nil // another mover did
	}
	return err
}

func (m mover) folder(p, as string, fi, there fs.FileInfo) error {
	const read, write = 0o500, 0o700
	mode := fi.Mode().Perm() | read
	if fi.Mode().Perm() != mode {
		if err := m.from.Chmod(p, mode); err != nil {
			return err
		}
	}
	switch {
	case there == nil || !there.IsDir():
		if err := m.place(as, there); err != nil {
			return err
		}
		if err := m.to.Mkdir(as, mode|write); err != nil {
			return err
		}
	case there.Mode()&write != write:
		if err := m.to.Chmod(as, mode|write); err != nil {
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
	mode := fi.Mode().Perm() | 0o400
	if fi.Mode().Perm() != mode {
		if err := m.from.Chmod(p, mode); err != nil {
			return err
		}
	}
	id, more := linked(fi)
	if there != nil {
		if same, err := m.same(p, as); err != nil {
			return err
		} else if same {
			if more && m.links[id] == "" {
				m.links[id] = as
			}
			return nil
		}
	}
	if err := m.place(as, there); err != nil {
		return err
	}
	if first := m.links[id]; more && first != "" {
		// Another name of a file that is there: it takes no more room.
		if err := m.to.Link(first, as); err == nil || errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	if err := m.write(p, mode, fi); err != nil {
		return err
	}
	if err := m.name(as); err != nil {
		return err
	}
	if more {
		m.links[id] = as
	}
	return nil
}

// write copies the file p to the mover's own folder, whole and on the disk.
func (m mover) write(p string, mode fs.FileMode, fi fs.FileInfo) error {
	tmp := path.Join(m.tmp, movingFile)
	r, err := m.from.Open(p)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := m.to.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	w, err := m.to.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("the mover's own folder: %v", err) // nobody else's: not to be tried again
	}
	n, err := copyHoles(w, r)
	if err := errors.Join(err, w.Chmod(mode), w.Sync(), w.Close()); err != nil {
		return fmt.Errorf("%q: %w", p, err)
	}
	if n != fi.Size() {
		return fmt.Errorf("%q changed while it was read", p)
	}
	return m.to.Chtimes(tmp, fi.ModTime(), fi.ModTime())
}

// name gives the file that write made the name as, unless that is taken.
func (m mover) name(as string) error {
	tmp := path.Join(m.tmp, movingFile)
	switch err := m.to.Link(tmp, as); {
	case errors.Is(err, fs.ErrExist):
		return err
	case err != nil:
		// A volume without links, where a rename is all there is.
		if _, err := m.to.Lstat(as); !errors.Is(err, fs.ErrNotExist) {
			return errors.Join(err, fs.ErrExist)
		}
		return m.to.Rename(tmp, as)
	}
	return m.to.Remove(tmp)
}

// drop deletes p on m.from, with all in it, as far as as on m.to is the same.
func (m mover) drop(p, as string) error {
	fi, err := m.from.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // another mover did
	} else if err != nil {
		return err
	}
	if fi.IsDir() {
		if fi.Mode()&0o700 != 0o700 {
			if err := m.from.Chmod(p, fi.Mode().Perm()|0o700); err != nil {
				return err
			}
		}
		names, err := namesIn(m.from, p)
		if err != nil {
			return err
		}
		for _, name := range names {
			if err := m.drop(path.Join(p, name), path.Join(as, name)); err != nil {
				return err
			}
		}
	}
	if err := m.step(); err != nil {
		return err
	}
	same := true
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		same = m.sameLink(p, as)
	case fi.Mode().IsRegular():
		if same, err = m.same(p, as); err != nil {
			return err
		}
	}
	if !same {
		return fmt.Errorf("%q was changed while it was moved", p)
	}
	// A folder that got a new file meanwhile is not empty, and stays.
	if err := m.from.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// same reports whether as on m.to is a file that holds what the file p does.
func (m mover) same(p, as string) (bool, error) {
	there, err := m.to.Lstat(as)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !there.Mode().IsRegular() {
		return false, nil
	} else if err != nil {
		return false, err
	}
	a, err := m.from.Open(p)
	if err != nil {
		return false, err
	}
	defer a.Close()
	if fi, err := a.Stat(); err != nil || fi.Size() != there.Size() {
		return false, err
	}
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
