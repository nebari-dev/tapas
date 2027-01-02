package appfiles

import (
	"archive/tar"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"syscall"
)

// How much a copy may hold, and how much of the volume it leaves free. Bytes
// are those a file has to read, so one with holes counts in full, as it would
// take in a copy.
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

// envsPath is where pixi has a project's environments.
const envsPath = ".pixi/envs"

// save keeps a copy of the app's folder dir and names it. Nothing is written
// when it would be too much.
func (s Spec) save(volume, dir *os.Root, folder string) (string, error) {
	without := s.without(volume, folder)
	var all count
	err := s.each(dir, folder, without, func(*os.Root, string) error { return nil }, func(string) error { return nil },
		func(_ *os.Root, p string, fi fs.FileInfo) (bool, error) { return fi.IsDir(), all.add(folder, p, fi) })
	if err != nil {
		return "", err
	}
	if free, known := freeOn(s.Volume); known && free-all.bytes < keepFree {
		return "", errors.New("the channel's volume is nearly full, so no copy can be made for others: delete what is no longer needed there")
	}
	store, err := makeDir(volume, Store)
	if err != nil {
		return "", err
	}
	defer store.Close()
	own, err := makeDir(store, s.App)
	if err != nil {
		return "", err
	}
	defer own.Close()
	tmp := "new-" + rand.Text()
	f, err := own.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	w := tar.NewWriter(io.MultiWriter(f, sum))
	name := ""
	if err = errors.Join(s.pack(w, dir, folder, without), w.Close(), f.Close()); err == nil {
		name = hex.EncodeToString(sum.Sum(nil))
		err = own.Rename(tmp, name+".tar")
	}
	if err != nil {
		_ = own.Remove(tmp)
		return "", fmt.Errorf("copy the app's folder: %w", err)
	}
	return name, nil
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
		return fmt.Errorf("%q holds more than %s, the most an app made in a Slack channel can have when it is shared (%q is %d MiB)", folder, size, p, fi.Size()>>20)
	case c.files > maxFiles:
		return fmt.Errorf("%q holds more than %d files, the most an app made in a Slack channel can have when it is shared (such as %q)", folder, maxFiles, p)
	}
	return nil
}

// envsDir is the folder of s.Scratch for the environments of the project in
// the folder at of the home.
func (s Spec) envsDir(at string) string {
	sum := sha256.Sum256([]byte(at))
	return path.Join(s.Scratch, "app-envs", hex.EncodeToString(sum[:8]))
}
