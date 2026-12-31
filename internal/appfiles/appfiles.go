// Package appfiles looks after the files of an app that was made in a Slack
// channel. They are on the channel's volume for its work, where the channel's
// agent makes them; its saved conversations are on another (model.Channel),
// which no app's pod has.
//
// While only its owner opens the app, it has its own folder of that volume,
// as it is there. Before others may, the app runs from a copy of the folder,
// for its owner to look at, and that very copy is what others get, whatever
// becomes of the folder since. The copy is made while the app is stopped and
// named by the SHA-256 of what it holds.
package appfiles

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

// Store is the folder at the top of a channel's work volume that holds the
// saved copies, a folder per app id. The channel's agent does not see the top
// of that volume, but an app may be led there (workspace, channelfiles.go). A
// copy that was changed is found by its name, and starts nothing.
const Store = ".tapas-copies"

// goneAfter is how old the copy of an app that is not among Spec.Live is when
// it goes: an app made since the list was read is younger.
const goneAfter = 24 * time.Hour

// Spec is what one start of an app needs. Paths are relative to the volume,
// which the app sees as its home.
type Spec struct {
	// Volume is where the channel's work volume is, and Home the app's own
	// home, which a copy is unpacked in.
	Volume, Home string
	// Scratch is a folder of the pod's own, empty at each start, that the
	// app has at the same path: its environments go there.
	Scratch string
	// App is the app's id and File what it opens (Folder).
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
	// Copy is the copy to start from. Empty: the folder as it is now, or
	// with Save a new copy of it.
	Copy string
	Save bool
	// Pixi is set when the app runs where pixi is, which makes an
	// environment again from its lock file: those are not copied.
	Pixi bool
}

var copyName = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Say is f as the step says it, for Read.
func Say(f model.AppFiles) string {
	b, _ := json.Marshal(f) // two strings
	return string(b)
}

// Read reads what a step that ended well said.
func Read(said string) (model.AppFiles, bool) {
	var f model.AppFiles
	if json.Unmarshal([]byte(said), &f) != nil || f.Folder == "" || (f.Copy != "" && !copyName.MatchString(f.Copy)) {
		return model.AppFiles{}, false
	}
	return f, true
}

// ErrNotOwn is the refusal of a file that is in no folder of the app's own.
var ErrNotOwn = errors.New("its file must be in a folder of its own")

func notOwn(file, why string) error {
	return fmt.Errorf("%w, such as projects/votes/app.py, and %q is not: %s", ErrNotOwn, file, why)
}

// Folder is the folder of the app that opens file: file itself, or for a name
// with an extension, such as app.py, the folder it is in ("." for one at the
// top). It is mounted before anything can look at the volume, so the name has
// to tell; Give refuses the app when it told wrong.
func Folder(file string) string {
	if path.Ext(file) != "" {
		return path.Dir(file)
	}
	return file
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
	case Folder(file) == ".":
		return notOwn(file, "it is beside everything else of the channel")
	}
	return nil
}

// Give sees to the app's files and says which they are. With neither
// s.Copy nor s.Save they are its folder, which is only looked at.
func Give(s Spec) (model.AppFiles, error) {
	volume, err := os.OpenRoot(s.Volume)
	if err != nil {
		return model.AppFiles{}, err
	}
	defer volume.Close()
	if s.Copy != "" {
		if !copyName.MatchString(s.Copy) {
			return model.AppFiles{}, fmt.Errorf("%q names no copy", s.Copy)
		}
		folder, err := unpack(volume, s, s.Copy)
		return model.AppFiles{Copy: s.Copy, Folder: folder}, err
	}
	dir, folder, err := s.folder(volume)
	if err != nil {
		return model.AppFiles{}, err
	}
	defer dir.Close()
	f := model.AppFiles{Folder: folder}
	if !s.Save {
		if err := openToNode(volume, folder); err != nil {
			return model.AppFiles{}, err
		}
	} else {
		if f.Copy, err = s.save(volume, dir, folder); err != nil {
			return model.AppFiles{}, err
		}
		_, err = unpack(volume, s, f.Copy)
	}
	s.tidy(volume, f.Copy)
	return f, err
}

// openToNode lets whoever is not its owner pass through folder and those
// around it, though not list or read them. The node mounts the folder, and on
// NFS with root squash its root is nobody: an agent's private folder (mode
// 0700) on the way would keep the app from starting with no reason given.
func openToNode(volume *os.Root, folder string) error {
	const pass = 0o011
	for p := folder; p != "."; p = path.Dir(p) {
		fi, err := volume.Lstat(p)
		if err == nil && fi.IsDir() && fi.Mode()&pass != pass {
			err = volume.Chmod(p, fi.Mode()|pass)
		}
		if err != nil {
			return fmt.Errorf("%q cannot be mounted, as only its owner may open it (chmod 755 helps): %w", p, err)
		}
	}
	return nil
}

// folder opens the app's own folder and names it.
func (s Spec) folder(volume *os.Root) (*os.Root, string, error) {
	dir, folder, err := folderOf(volume, s.File)
	if err != nil {
		return nil, "", err
	}
	for _, n := range s.Never {
		if inside(folder, n) {
			err = notOwn(s.File, fmt.Sprintf("%q holds more than this app", folder))
		}
	}
	switch want := Folder(s.File); {
	case err != nil:
	case folder != want && folder == s.File:
		err = fmt.Errorf("%q is a folder with a dot in its name: name the file in it that the app starts with, or rename it", s.File)
	case folder != want:
		err = fmt.Errorf("%q is a file without an extension, such as .py: give it one, or name its folder", s.File)
	}
	if err != nil {
		dir.Close()
		return nil, "", err
	}
	return dir, folder, nil
}

// makeDir opens the folder name in dir, made when there is none. Anything
// else of that name, a link above all, is taken away first.
func makeDir(dir *os.Root, name string) (*os.Root, error) {
	if fi, err := dir.Lstat(name); err == nil && !fi.IsDir() {
		if err := dir.Remove(name); err != nil {
			return nil, err
		}
	}
	if err := dir.Mkdir(name, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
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

// tidy takes away the copies nothing starts from any more: the app's own but
// the one called keep, and those of apps that are gone. What cannot be
// deleted stays: it stops no app.
func (s Spec) tidy(volume *os.Root, keep string) {
	store, err := openDir(volume, Store)
	if err != nil {
		return
	}
	defer store.Close()
	apps, _ := entries(store)
	for _, a := range apps {
		if a.Name() == s.App && keep == "" || a.Name() != s.App && !slices.Contains(s.Live, a.Name()) && time.Since(a.ModTime()) > goneAfter {
			_ = store.RemoveAll(a.Name())
		}
	}
	if keep == "" {
		return
	}
	own, err := openDir(store, s.App)
	if err != nil {
		return
	}
	defer own.Close()
	all, _ := entries(own)
	for _, fi := range all {
		if fi.Name() != keep+".tar" && (strings.HasSuffix(fi.Name(), ".tar") || time.Since(fi.ModTime()) > time.Hour) {
			_ = own.Remove(fi.Name())
		}
	}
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

// walk visits all that is in the folder dir, which is at the path at, in the
// order of the names. enter is called for each folder before it is read, and
// visit for all in it; a folder that visit answers true for is walked too.
// No link is followed.
func walk(dir *os.Root, at string, enter func(dir *os.Root, at string) error, visit func(dir *os.Root, p string, fi fs.FileInfo) (bool, error)) error {
	if enter != nil {
		if err := enter(dir, at); err != nil {
			return err
		}
	}
	all, err := entries(dir)
	if err != nil {
		return unreadable(at, err)
	}
	for _, fi := range all {
		p := path.Join(at, fi.Name())
		if into, err := visit(dir, p, fi); err != nil {
			return err
		} else if !into {
			continue
		}
		sub, err := openDir(dir, fi.Name())
		if err != nil {
			return unreadable(p, err)
		}
		err = walk(sub, p, enter, visit)
		sub.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// unreadable is err about p with the path it is about.
func unreadable(p string, err error) error {
	if errors.Is(err, errLink) {
		return fmt.Errorf("%q %w", p, err)
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return fmt.Errorf("%q cannot be read: %w", p, err)
}

// each walks the app's folder dir, at the path at, without what is no part of
// a copy: the folders in without, and what is no file, folder or link. In the
// place of the environments beside a pixi lock file, where the app has pixi,
// it calls envs with the path they are at.
func (s Spec) each(dir *os.Root, at string, without []string, enter func(*os.Root, string) error, envs func(string) error, visit func(*os.Root, string, fs.FileInfo) (bool, error)) error {
	made := map[string]bool{}
	return walk(dir, at, func(dir *os.Root, at string) error {
		if fi, err := dir.Lstat("pixi.lock"); s.Pixi && err == nil && fi.Mode().IsRegular() {
			made[path.Join(at, envsPath)] = true
		}
		return enter(dir, at)
	}, func(dir *os.Root, p string, fi fs.FileInfo) (bool, error) {
		switch {
		case made[p]:
			return false, envs(p)
		case slices.Contains(without, p) || fi.Mode()&(fs.ModeType&^(fs.ModeDir|fs.ModeSymlink)) != 0:
			return false, nil
		}
		return visit(dir, p, fi)
	})
}

// pack writes the folder dir, which is at the path at of the home. A link is
// written as the words it holds, and environments pixi makes again as a link
// to a folder of the pod (envsDir), as pixi itself has for those kept
// elsewhere.
func (s Spec) pack(w *tar.Writer, dir *os.Root, at string, without []string) error {
	header := func(h *tar.Header) error {
		h.Format = tar.FormatPAX
		return w.WriteHeader(h)
	}
	folder := func(_ *os.Root, p string) error {
		return header(&tar.Header{Typeflag: tar.TypeDir, Name: p + "/", Mode: 0o755})
	}
	envs := func(p string) error {
		return header(&tar.Header{Typeflag: tar.TypeSymlink, Name: p, Linkname: s.envsDir(strings.TrimSuffix(p, "/"+envsPath))})
	}
	return s.each(dir, at, without, folder, envs, func(dir *os.Root, p string, fi fs.FileInfo) (bool, error) {
		switch {
		case fi.IsDir():
			return true, nil
		case fi.Mode()&fs.ModeSymlink != 0:
			to, err := dir.Readlink(fi.Name())
			if err != nil {
				return false, unreadable(p, err)
			}
			return false, header(&tar.Header{Typeflag: tar.TypeSymlink, Name: p, Linkname: to})
		}
		f, err := openFile(dir, fi.Name(), fi)
		if err != nil {
			return false, unreadable(p, err)
		}
		defer f.Close()
		if err := header(&tar.Header{Typeflag: tar.TypeReg, Name: p, Mode: int64(fi.Mode().Perm()), Size: fi.Size(), ModTime: fi.ModTime()}); err != nil {
			return false, err
		}
		if n, err := io.Copy(w, io.LimitReader(f, fi.Size())); err != nil {
			return false, err
		} else if n < fi.Size() {
			return false, fmt.Errorf("%q changed while it was read", p)
		}
		return false, nil
	})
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
		if err := s.put(home, h, at, r); err != nil {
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
	for tries := 0; ; tries++ {
		fi, err := own.Lstat(name + ".tar")
		if err != nil {
			return nil, err
		}
		// Another start of the app may put the same copy there meanwhile.
		if f, err := openFile(own, name+".tar", fi); err == nil || tries == 10 {
			return f, err
		}
	}
}

func (s Spec) put(home *os.Root, h *tar.Header, at string, r io.Reader) error {
	switch h.Typeflag {
	case tar.TypeDir:
		return home.MkdirAll(at, 0o755)
	case tar.TypeSymlink:
		if of, ok := strings.CutSuffix(at, "/"+envsPath); ok && h.Linkname == s.envsDir(of) {
			if err := os.MkdirAll(h.Linkname, 0o755); err != nil {
				return err
			}
		}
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
