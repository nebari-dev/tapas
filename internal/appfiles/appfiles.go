// Package appfiles gives an app that was made in a Slack channel its files:
// a copy of its own folder on the channel's volume, and nothing else of that
// volume, which holds the channel's saved conversations too. The step that
// runs it (`javo app-files`) is the only part of the app's pod that has the
// volume. Every copy is also kept on the volume, named by the SHA-256 of
// what it holds, so that an app others may open starts from the files its
// owner shared, whatever became of its folder since.
package appfiles

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/model"
)

// Store is the folder at the top of a channel's volume that holds the saved
// copies: Store/<app id>/<copy>.tar. The pod of the channel's agent has an
// empty folder in its place, so nothing there takes a copy away. One that was
// changed all the same is found by its name, and starts nothing.
const Store = ".tapas-copies"

const (
	// keepCopies is how many copies of an app stay: the newest, which it
	// runs from, and the one before, which its owner may be sharing while
	// a new pod starts.
	keepCopies = 2
	// goneAfter is how old the copies of an app that is not among Spec.Live
	// are when they go: one made since the list was read is younger.
	goneAfter = 24 * time.Hour
)

// Spec is what one start of an app needs. Paths are relative to the volume,
// which the app sees as its home.
type Spec struct {
	// Volume is where the channel's volume is, and Home the app's own home,
	// where the copy goes.
	Volume, Home string
	// App is the app's id and File what it opens: a file in the app's
	// folder, or that folder.
	App, File string
	// Never are folders that hold more than one app's files: none of them
	// is an app's own, and neither is a folder around one. The folder an
	// app has may be inside one, as it is beside the channel's agent's.
	Never []string
	// Others are what the channel's other apps open. Their folders are left
	// out where they are inside this one's.
	Others []string
	// Live are the ids of the channel's apps.
	Live []string
	// Copy is the copy to start from. Empty: the folder as it is now.
	Copy string
}

var copyName = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Say is f as the step says it, for Read.
func Say(f model.AppFiles) string { return "copy=" + f.Copy + " folder=" + f.Folder }

// Read reads what a step that ended well said.
func Read(said string) (model.AppFiles, bool) {
	c, folder, ok := strings.Cut(strings.TrimSpace(said), " folder=")
	c, named := strings.CutPrefix(c, "copy=")
	f := model.AppFiles{Copy: c, Folder: folder}
	return f, ok && named && folder != "" && copyName.MatchString(c)
}

// ErrNotOwn is the refusal of a file that is in no folder of the app's own.
var ErrNotOwn = errors.New("its file must be in a folder of its own")

func notOwn(file, why string) error {
	return fmt.Errorf("%w, such as votes/app.py, and %q is not: %s", ErrNotOwn, file, why)
}

// Check is why no folder on the volume that file, a path from its top, names
// can be an app's own, as far as the path tells; nil when one may be.
func Check(file string) error {
	switch {
	case !filepath.IsLocal(file) || path.Clean(file) != file || file == ".":
		return notOwn(file, "it names no file in a folder")
	case file[0] == '.':
		return notOwn(file, "hidden folders hold settings and saved conversations")
	case inside(chatbridge.UploadsDir, file):
		return notOwn(file, "that folder holds what people sent")
	}
	return nil
}

// Give puts the app's files in s.Home and says which they are.
func Give(s Spec) (model.AppFiles, error) {
	volume, err := os.OpenRoot(s.Volume)
	if err != nil {
		return model.AppFiles{}, err
	}
	defer volume.Close()
	name := s.Copy
	if name == "" {
		if name, err = save(volume, s); err != nil {
			return model.AppFiles{}, err
		}
	} else if !copyName.MatchString(name) {
		return model.AppFiles{}, fmt.Errorf("%q names no copy", name)
	}
	folder, err := unpack(volume, s, name)
	return model.AppFiles{Copy: name, Folder: folder}, err
}

// MakeStore makes the folder of the copies on the volume, so that the
// agent's pod can have another in its place.
func MakeStore(volume string) error {
	root, err := os.OpenRoot(volume)
	if err != nil {
		return err
	}
	defer root.Close()
	store, err := makeDir(root, Store)
	if err != nil {
		return err
	}
	return store.Close()
}

// makeDir opens the folder name in dir, made when there is none. Anything
// else of that name, a link above all, is taken away first.
func makeDir(dir *os.Root, name string) (*os.Root, error) {
	if fi, err := dir.Lstat(name); err == nil && !fi.IsDir() {
		if err := dir.Remove(name); err != nil {
			return nil, err
		}
	}
	if err := dir.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	return openDir(dir, name)
}

var errLink = errors.New("is a link, and an app gets only what is in its own folder")

// openDir opens the folder name in dir, and never what a link of that name
// leads to, also not one put there meanwhile.
func openDir(dir *os.Root, name string) (*os.Root, error) {
	was, err := dir.Lstat(name)
	switch {
	case err != nil:
		return nil, err
	case was.Mode()&fs.ModeSymlink != 0:
		return nil, errLink
	case !was.IsDir():
		return nil, errors.New("is not a folder")
	}
	sub, err := dir.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if is, err := sub.Stat("."); err != nil || !os.SameFile(was, is) {
		sub.Close()
		return nil, errLink
	}
	return sub, nil
}

// openFile is openDir for a regular file. It waits for no pipe.
func openFile(dir *os.Root, name string, was fs.FileInfo) (*os.File, error) {
	f, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if is, err := f.Stat(); err != nil || !os.SameFile(was, is) {
		f.Close()
		return nil, errLink
	}
	return f, nil
}

// folderOf opens the folder of the app that opens file and names it.
func folderOf(volume *os.Root, file string) (*os.Root, string, error) {
	if err := Check(file); err != nil {
		return nil, "", err
	}
	parts := strings.Split(file, "/")
	dir, folder := volume, ""
	for i, part := range parts {
		fi, err := dir.Lstat(part)
		if err == nil && i == len(parts)-1 && fi.Mode().IsRegular() {
			if folder == "" {
				return nil, "", notOwn(file, "it is beside everything else of the channel")
			}
			return dir, folder, nil
		}
		var sub *os.Root
		if err == nil {
			sub, err = openDir(dir, part)
		}
		if dir != volume {
			dir.Close()
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", fmt.Errorf("%q is not there: it was moved or deleted", path.Join(folder, part))
		} else if err != nil {
			return nil, "", fmt.Errorf("%q %w", path.Join(folder, part), err)
		}
		dir, folder = sub, path.Join(folder, part)
	}
	return dir, folder, nil
}

// inside reports whether p is in the folder dir, or is it.
func inside(dir, p string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// save keeps the app's folder as it is now and names the copy.
func save(volume *os.Root, s Spec) (string, error) {
	dir, folder, err := folderOf(volume, s.File)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	for _, n := range s.Never {
		if inside(folder, n) {
			return "", notOwn(s.File, fmt.Sprintf("%q holds more than this app", folder))
		}
	}
	store, err := makeDir(volume, Store)
	if err != nil {
		return "", fmt.Errorf("keep a copy: %w", err)
	}
	defer store.Close()
	own, err := makeDir(store, s.App)
	if err != nil {
		return "", fmt.Errorf("keep a copy: %w", err)
	}
	defer own.Close()

	const partial = "new"
	if err := own.RemoveAll(partial); err != nil {
		return "", err
	}
	f, err := own.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("keep a copy: %w", err)
	}
	defer f.Close()
	sum := sha256.New()
	w := folderWriter{tar: tar.NewWriter(io.MultiWriter(f, sum)), without: s.without(volume, folder)}
	if err := w.add(dir, folder); err != nil {
		return "", fmt.Errorf("copy the app's folder: %w", err)
	}
	if err := errors.Join(w.tar.Close(), f.Close()); err != nil {
		return "", fmt.Errorf("copy the app's folder: %w", err)
	}
	name := hex.EncodeToString(sum.Sum(nil))
	if err := own.Rename(partial, name+".tar"); err != nil {
		return "", fmt.Errorf("keep a copy: %w", err)
	}
	return name, tidy(store, own, s, name)
}

// without are the folders of the other apps that are inside folder.
func (s Spec) without(volume *os.Root, folder string) []string {
	var out []string
	for _, other := range s.Others {
		dir, of, err := folderOf(volume, other)
		if err != nil {
			// Not there now, or no folder: it is what the path says.
			of = path.Dir(other)
		} else {
			dir.Close()
		}
		if of != folder && inside(folder, of) {
			out = append(out, of)
		}
	}
	return out
}

// tidy takes away the copies nobody needs any more.
func tidy(store, own *os.Root, s Spec, newest string) error {
	copies, err := entries(own)
	if err != nil {
		return err
	}
	slices.SortFunc(copies, func(a, b fs.FileInfo) int { return b.ModTime().Compare(a.ModTime()) })
	kept := 1
	for _, c := range copies {
		if c.Name() == newest+".tar" {
			continue
		}
		if kept++; kept <= keepCopies {
			continue
		}
		if err := own.RemoveAll(c.Name()); err != nil {
			return err
		}
	}
	apps, err := entries(store)
	if err != nil {
		return err
	}
	for _, a := range apps {
		if a.Name() != s.App && !slices.Contains(s.Live, a.Name()) && time.Since(a.ModTime()) > goneAfter {
			if err := store.RemoveAll(a.Name()); err != nil {
				return err
			}
		}
	}
	return nil
}

// entries are what is in dir, by name, less what goes while it is read.
func entries(dir *os.Root) ([]fs.FileInfo, error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	out := make([]fs.FileInfo, 0, len(names))
	for _, name := range names {
		fi, err := dir.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		out = append(out, fi)
	}
	return out, nil
}

type folderWriter struct {
	tar     *tar.Writer
	without []string
}

// add writes the folder dir, which is at the path at of the home, and all in
// it. A link is written as the words it holds and never followed; a pipe, a
// socket or a device is left out.
func (w folderWriter) add(dir *os.Root, at string) error {
	if err := w.header(&tar.Header{Typeflag: tar.TypeDir, Name: at + "/", Mode: 0o755}); err != nil {
		return err
	}
	all, err := entries(dir)
	if err != nil {
		return err
	}
	for _, fi := range all {
		p := path.Join(at, fi.Name())
		switch {
		case slices.Contains(w.without, p):
			continue
		case fi.IsDir():
			sub, err := openDir(dir, fi.Name())
			if err == nil {
				err = w.add(sub, p)
				sub.Close()
			}
			if err != nil {
				return fmt.Errorf("%s: %w", fi.Name(), err)
			}
		case fi.Mode()&fs.ModeSymlink != 0:
			to, err := dir.Readlink(fi.Name())
			if err != nil {
				return err
			}
			if err := w.header(&tar.Header{Typeflag: tar.TypeSymlink, Name: p, Linkname: to}); err != nil {
				return err
			}
		case fi.Mode().IsRegular():
			if err := w.file(dir, p, fi); err != nil {
				return fmt.Errorf("%s: %w", fi.Name(), err)
			}
		}
	}
	return nil
}

func (w folderWriter) file(dir *os.Root, p string, fi fs.FileInfo) error {
	f, err := openFile(dir, fi.Name(), fi)
	if err != nil {
		return err
	}
	defer f.Close()
	h := &tar.Header{Typeflag: tar.TypeReg, Name: p, Mode: int64(fi.Mode().Perm()), Size: fi.Size(), ModTime: fi.ModTime().Truncate(time.Second)}
	if err := w.header(h); err != nil {
		return err
	}
	if n, err := io.Copy(w.tar, io.LimitReader(f, fi.Size())); err != nil {
		return err
	} else if n < fi.Size() {
		return errors.New("it changed while it was read")
	}
	return nil
}

func (w folderWriter) header(h *tar.Header) error {
	h.Format = tar.FormatPAX
	return w.tar.WriteHeader(h)
}

// unpack puts the copy name in the app's home and answers the folder it is
// of. What it wrote counts only when it returns no error: the whole copy is
// read and has the SHA-256 it is named by.
func unpack(volume *os.Root, s Spec, name string) (folder string, err error) {
	home, err := os.OpenRoot(s.Home)
	if err != nil {
		return "", err
	}
	defer home.Close()
	f, err := openCopy(volume, s.App, name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", errors.New("the saved copy of its files is gone")
	} else if err != nil {
		return "", err
	}
	defer f.Close()
	defer func() {
		if err != nil && folder != "" {
			_ = home.RemoveAll(folder)
		}
	}()
	sum := sha256.New()
	all := io.TeeReader(f, sum)
	r := tar.NewReader(all)
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		} else if err != nil {
			return folder, fmt.Errorf("the saved copy of its files was changed: %w", err)
		}
		at := path.Clean(h.Name)
		if folder == "" {
			folder = at
			// What an earlier run of this step left.
			if err := home.RemoveAll(at); err != nil {
				return "", err
			}
		}
		if err := put(home, h, at, r); err != nil {
			return folder, fmt.Errorf("copy the app's folder: %w", err)
		}
	}
	if _, err := io.Copy(io.Discard, all); err != nil {
		return folder, err
	}
	if hex.EncodeToString(sum.Sum(nil)) != name {
		return folder, errors.New("the saved copy of its files was changed")
	}
	return folder, nil
}

func openCopy(volume *os.Root, app, name string) (*os.File, error) {
	store, err := openDir(volume, Store)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	own, err := openDir(store, app)
	if err != nil {
		return nil, err
	}
	defer own.Close()
	fi, err := own.Lstat(name + ".tar")
	if err != nil {
		return nil, err
	}
	return openFile(own, name+".tar", fi)
}

func put(home *os.Root, h *tar.Header, at string, r io.Reader) error {
	switch h.Typeflag {
	case tar.TypeDir:
		return home.MkdirAll(at, 0o755)
	case tar.TypeSymlink:
		return home.Symlink(h.Linkname, at)
	}
	f, err := home.OpenFile(at, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err := errors.Join(err, f.Chmod(fs.FileMode(h.Mode).Perm()), f.Close()); err != nil {
		return err
	}
	return home.Chtimes(at, h.ModTime, h.ModTime)
}
