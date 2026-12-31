package appfiles

import (
	"archive/tar"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nebari-dev/javo/internal/model"
)

// How much one start copies at most, and how much of the volume it leaves
// free for the channel's conversations. Bytes are those a file has to read,
// so one with holes counts in full, as it would take in a copy.
var (
	maxBytes = int64(512 << 20)
	maxFiles = 20_000
	keepFree = int64(512 << 20)
)

// freeOn is how much of the volume at dir is free, where that is known.
var freeOn = func(dir string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil || st.Blocks == 0 {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}

const (
	keptFolder = "kept"
	seenFile   = "seen.json"
	// newFile starts the name of a file that is being written.
	newFile = "new-"
	// envsPath is where pixi has a project's environments.
	envsPath = ".pixi/envs"
)

// Kept is the folder of the home that is the app's kept folder: the one file
// is in. Where file is itself a folder that is the one around it, which has
// nothing else, unless that is the home.
func Kept(file string) string {
	if dir := path.Dir(file); dir != "." {
		return dir
	}
	return file
}

// KeptAt is where on the volume that folder is.
func KeptAt(app, file string) string { return path.Join(Store, app, keptFolder, Kept(file)) }

// keep brings what the agent changed in the app's folder to the app's kept
// folder, and saves a copy of that.
func keep(volume *os.Root, s Spec) (model.AppFiles, error) {
	from, folder, err := folderOf(volume, s.File)
	if err != nil {
		return model.AppFiles{}, err
	}
	defer from.Close()
	for _, n := range s.Never {
		if inside(folder, n) {
			return model.AppFiles{}, notOwn(s.File, fmt.Sprintf("%q holds more than this app", folder))
		}
	}
	k := keeper{s: s, folder: folder, without: s.without(volume, folder)}
	store, err := makeDir(volume, Store)
	if err != nil {
		return model.AppFiles{}, fmt.Errorf("keep the app's files: %w", err)
	}
	defer store.Close()
	if k.own, err = makeDir(store, s.App); err != nil {
		return model.AppFiles{}, fmt.Errorf("keep the app's files: %w", err)
	}
	defer k.own.Close()
	if err := k.bring(from); err != nil {
		return model.AppFiles{}, err
	}
	f := model.AppFiles{Folder: folder}
	if f.Copy, err = k.save(); err != nil {
		// It runs without one. What it wrote may be too much to share, and
		// is no reason to keep it from its owner.
		f.NoCopy = err.Error()
	}
	tidy(store, append(s.Live, s.App))
	return f, nil
}

type keeper struct {
	s       Spec
	folder  string
	without []string
	// own is what is kept of the app: a folder in Store.
	own *os.Root
}

// at is where p, a path of the home in the app's folder, is in k.own.
func (k keeper) at(p string) string { return path.Join(keptFolder, p) }

// stamp tells whether a file is as it was.
type stamp struct {
	Mode  fs.FileMode
	Size  int64
	Mtime int64
	Link  string
}

func stampOf(dir *os.Root, name string) (stamp, error) {
	fi, err := dir.Lstat(name)
	if err != nil {
		return stamp{}, err
	}
	switch {
	case fi.IsDir():
		return stamp{Mode: fs.ModeDir}, nil
	case fi.Mode()&fs.ModeSymlink != 0:
		to, err := dir.Readlink(name)
		return stamp{Mode: fs.ModeSymlink, Link: to}, err
	}
	return stamp{Mode: fi.Mode(), Size: fi.Size(), Mtime: fi.ModTime().UnixNano()}, nil
}

// seen is a file of the agent's folder as it was last brought, and as it then
// was in the kept folder.
type seen struct{ From, Kept stamp }

// bring makes the kept folder what the agent's folder from is now, less what
// the app has changed there since: a file the app wrote is the app's, and
// stays as it is.
func (k keeper) bring(from *os.Root) error {
	was := map[string]seen{}
	if b, err := k.own.ReadFile(seenFile); err == nil {
		_ = json.Unmarshal(b, &was) // else all is new
	}
	if err := k.mayBring(from, was); err != nil {
		return err
	}
	dir := k.own
	for _, part := range strings.Split(k.at(k.folder), "/") {
		sub, err := makeDir(dir, part)
		if err != nil {
			return fmt.Errorf("keep the app's files: %w", err)
		}
		defer sub.Close()
		dir = sub
	}

	now := map[string]seen{}
	err := k.each(from, func(from *os.Root, p string, fi fs.FileInfo) (bool, error) {
		is, err := stampOf(from, fi.Name())
		if err != nil {
			return false, unreadable(p, err)
		}
		old, known := was[p]
		kept, err := stampOf(k.own, k.at(p))
		there := err == nil
		switch {
		case fi.IsDir():
			if !there {
				if err := k.own.Mkdir(k.at(p), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
					return false, fmt.Errorf("keep the app's files: %w", err)
				}
			}
			now[p] = seen{is, is}
			return !there || kept == is, nil
		case known && old.From == is:
			now[p] = old
			return false, nil
		case there && kept != is && (!known || kept != old.Kept):
			now[p] = seen{is, old.Kept}
			return false, nil
		}
		if err := k.write(from, p, fi, is); err != nil {
			return false, err
		}
		kept, err = stampOf(k.own, k.at(p))
		now[p] = seen{is, kept}
		return false, err
	})
	if err != nil {
		// What was brought is on the list, or it would pass for the app's.
		maps.Copy(was, now)
		return errors.Join(err, k.remember(was))
	}
	// Files before the folders they are in.
	for _, p := range slices.Backward(slices.Sorted(maps.Keys(was))) {
		if _, still := now[p]; !still && p != k.folder && inside(k.folder, p) && k.unchanged(p, was[p].Kept) {
			_ = k.own.Remove(k.at(p)) // a folder with something of the app's stays
		}
	}
	return k.remember(now)
}

// unchanged reports whether p of the kept folder is as it was brought, with
// no link on the way to it.
func (k keeper) unchanged(p string, was stamp) bool {
	for dir := path.Dir(p); dir != k.folder; dir = path.Dir(dir) {
		if is, err := stampOf(k.own, k.at(dir)); err != nil || is.Mode != fs.ModeDir {
			return false
		}
	}
	is, err := stampOf(k.own, k.at(p))
	return err == nil && is == was
}

func (k keeper) remember(all map[string]seen) error {
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return k.replace(seenFile, func(f *os.File) error { _, err := f.Write(b); return err })
}

// replace writes the file name of k.own whole or not at all.
func (k keeper) replace(name string, write func(*os.File) error) error {
	tmp := newFile + rand.Text()
	f, err := k.own.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("keep the app's files: %w", err)
	}
	if err = errors.Join(write(f), f.Close()); err == nil {
		err = k.own.Rename(tmp, name)
	}
	if err != nil {
		_ = k.own.Remove(tmp)
	}
	return err
}

// each walks the agent's folder without what is not the app's, or not to be
// copied: the folders of the channel's other apps, environments that pixi
// makes again from a lock file, and what is no file, folder or link.
func (k keeper) each(from *os.Root, visit func(dir *os.Root, p string, fi fs.FileInfo) (bool, error)) error {
	skip := slices.Clone(k.without)
	enter := func(dir *os.Root, at string) error {
		if k.s.Pixi && hasLock(dir) {
			skip = append(skip, path.Join(at, envsPath))
		}
		return nil
	}
	return walk(from, k.folder, enter, func(dir *os.Root, p string, fi fs.FileInfo) (bool, error) {
		if slices.Contains(skip, p) || fi.Mode()&(fs.ModeType&^(fs.ModeDir|fs.ModeSymlink)) != 0 {
			return false, nil
		}
		return visit(dir, p, fi)
	})
}

func hasLock(dir *os.Root) bool {
	fi, err := dir.Lstat("pixi.lock")
	return err == nil && fi.Mode().IsRegular()
}

// mayBring refuses a folder with more in it than one start may copy, and to
// copy what would fill the volume.
func (k keeper) mayBring(from *os.Root, was map[string]seen) error {
	var all count
	var need int64
	err := k.each(from, func(dir *os.Root, p string, fi fs.FileInfo) (bool, error) {
		if err := all.add(k.folder, p, fi); err != nil {
			return false, err
		}
		if is, err := stampOf(dir, fi.Name()); err == nil && fi.Mode().IsRegular() && was[p].From != is {
			need += fi.Size()
		}
		return fi.IsDir(), nil
	})
	if err != nil {
		return err
	}
	return k.room(need)
}

// room refuses need more bytes on a volume that would be nearly full then.
func (k keeper) room(need int64) error {
	if free, known := freeOn(k.s.Volume); known && need > 0 && free-need < keepFree {
		return errors.New("the channel's volume is nearly full: delete what is no longer needed there, or apps made in the channel")
	}
	return nil
}

// count is how much a copy would hold.
type count struct {
	bytes int64
	files int
}

func (c *count) add(folder, p string, fi fs.FileInfo) error {
	c.files++
	if fi.Mode().IsRegular() {
		c.bytes += fi.Size()
	}
	switch {
	case c.bytes > maxBytes:
		size := fmt.Sprintf("%d MiB", maxBytes>>20)
		if maxBytes < 1<<20 {
			size = fmt.Sprintf("%d KiB", maxBytes>>10)
		}
		return fmt.Errorf("%q holds more than %s, the most an app made in a Slack channel can have (%q is %d MiB)", folder, size, p, fi.Size()>>20)
	case c.files > maxFiles:
		return fmt.Errorf("%q holds more than %d files, the most an app made in a Slack channel can have (such as %q)", folder, maxFiles, p)
	}
	return nil
}

// write brings one file or link to the kept folder. The folders on the way
// are real ones: each saw to it.
func (k keeper) write(from *os.Root, p string, fi fs.FileInfo, is stamp) error {
	if is.Mode&fs.ModeSymlink != 0 {
		if err := k.own.Remove(k.at(p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("keep the app's files: %w", err)
		}
		if err := k.own.Symlink(is.Link, k.at(p)); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("keep the app's files: %w", err)
		}
		return nil
	}
	f, err := openFile(from, fi.Name(), fi)
	if err != nil {
		return unreadable(p, err)
	}
	defer f.Close()
	if err := k.replace(k.at(p), func(to *os.File) error {
		if _, err := io.Copy(to, io.LimitReader(f, fi.Size())); err != nil {
			return err
		}
		return to.Chmod(fi.Mode().Perm())
	}); err != nil {
		return fmt.Errorf("copy %q: %w", p, err)
	}
	return k.own.Chtimes(k.at(p), fi.ModTime(), fi.ModTime())
}

// save makes the app's home ready for the kept folder, keeps a copy of that
// and names it. The copy before goes first: nothing starts from it any more.
func (k keeper) save() (string, error) {
	home, err := os.OpenRoot(k.s.Home)
	if err != nil {
		return "", err
	}
	defer home.Close()
	if err := home.MkdirAll(Kept(k.s.File), 0o755); err != nil {
		return "", err
	}
	dir, err := k.own.OpenRoot(k.at(k.folder))
	if err != nil {
		return "", err
	}
	defer dir.Close()
	var all count
	tooMuch := error(nil)
	if err := walk(dir, k.folder, k.pinEnvs, func(_ *os.Root, p string, fi fs.FileInfo) (bool, error) {
		if tooMuch == nil {
			tooMuch = all.add(k.folder, p, fi)
		}
		return fi.IsDir(), nil
	}); err != nil {
		return "", err
	}
	k.dropCopies()
	if tooMuch != nil {
		return "", tooMuch
	}
	if err := k.room(all.bytes); err != nil {
		return "", err
	}

	tmp := newFile + rand.Text()
	f, err := k.own.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	w := tar.NewWriter(io.MultiWriter(f, sum))
	err = pack(w, dir, k.folder)
	name := ""
	if err = errors.Join(err, w.Close(), f.Close()); err == nil {
		name = hex.EncodeToString(sum.Sum(nil))
		err = k.own.Rename(tmp, name+".tar")
	}
	if err != nil {
		_ = k.own.Remove(tmp)
		return "", fmt.Errorf("its files could not be copied: %w", err)
	}
	return name, nil
}

// dropCopies takes away the copies of earlier starts, and what a start that
// was cut off left.
func (k keeper) dropCopies() {
	all, _ := entries(k.own)
	for _, fi := range all {
		if strings.HasSuffix(fi.Name(), ".tar") || (strings.HasPrefix(fi.Name(), newFile) && time.Since(fi.ModTime()) > time.Hour) {
			_ = k.own.Remove(fi.Name())
		}
	}
}

// pinEnvs puts a link in the place of the environments of each folder with a
// pixi lock file, to a folder of the pod that is empty at each start
// (envsDir): pixi makes them there again, and they take no room on the
// volume. pixi itself uses such a link for environments kept elsewhere.
func (k keeper) pinEnvs(dir *os.Root, at string) error {
	if !k.s.Pixi || !hasLock(dir) {
		return nil
	}
	to := k.s.envsDir(at)
	if err := os.MkdirAll(to, 0o755); err != nil {
		return err
	}
	pixi, err := makeDir(dir, path.Dir(envsPath))
	if err != nil {
		return err
	}
	defer pixi.Close()
	name := path.Base(envsPath)
	if is, err := pixi.Readlink(name); err == nil && is == to {
		return nil
	}
	if err := pixi.RemoveAll(name); err != nil {
		return err
	}
	if err := pixi.Symlink(to, name); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// envsDir is the folder of s.Scratch for the environments of the project in
// the folder at of the home.
func (s Spec) envsDir(at string) string {
	sum := sha256.Sum256([]byte(at))
	return path.Join(s.Scratch, "app-envs", hex.EncodeToString(sum[:8]))
}
