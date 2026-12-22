package files

import (
	"io/fs"
	"syscall"
	"testing"
	"time"
)

// info is what a stat returns, with the device and inode of st.
type info struct {
	mode fs.FileMode
	st   *syscall.Stat_t
}

func (i info) Name() string       { return "a.py" }
func (i info) Size() int64        { return 0 }
func (i info) Mode() fs.FileMode  { return i.mode }
func (i info) ModTime() time.Time { return time.Time{} }
func (i info) IsDir() bool        { return i.mode.IsDir() }
func (i info) Sys() any           { return i.st }

// A file deleted between the look and the open frees its inode number, and
// the next thing made on the disk may get it: a pipe swapped in under the
// name then has the number the look saw. Same device and inode alone would
// let it be opened as the file that was looked at.
func TestAThingThatTookAFreedInodeIsNotTheFileSeen(t *testing.T) {
	num := &syscall.Stat_t{Dev: 1, Ino: 42}
	file := info{mode: 0o644, st: num}
	for name, got := range map[string]info{
		"a pipe":   {mode: fs.ModeNamedPipe | 0o644, st: num},
		"a link":   {mode: fs.ModeSymlink | 0o777, st: num},
		"a folder": {mode: fs.ModeDir | 0o755, st: num},
	} {
		if sameEntry(file, got) {
			t.Errorf("%s with the file's inode number is taken for the file", name)
		}
	}
	if !sameEntry(file, info{mode: 0o600, st: num}) {
		t.Error("the file itself, its mode changed, is not taken for itself")
	}
	if sameEntry(file, info{mode: 0o644, st: &syscall.Stat_t{Dev: 1, Ino: 43}}) {
		t.Error("another file is taken for the file")
	}
}
