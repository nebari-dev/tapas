package chatbridge

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// errLinked is a path of the home that goes through a link, or a folder
// on the way that is not one.
var errLinked = errors.New("not a folder of the home")

// openFolder opens the folder of home that the file p (relative to home,
// with slashes) is in, and returns it and p's name in it. The chat app runs
// locked in with Landlock, which opens some folders of the home (its
// project, ~/chat-uploads) and not the home itself, so a root at the home
// could not be opened. Landlock does not stop a stat, so every folder on
// the way is checked to be a folder and not a link, and the folder opened
// is the one checked: nothing is read through a link. p must be clean and
// local; the caller checks that.
func openFolder(home, p string) (*os.Root, string, error) {
	dir, name := path.Split(p)
	at := home
	var last os.FileInfo
	for part := range strings.SplitSeq(strings.TrimSuffix(dir, "/"), "/") {
		if part == "" {
			continue
		}
		at = filepath.Join(at, part)
		fi, err := os.Lstat(at)
		if err != nil {
			return nil, "", err
		}
		if !fi.IsDir() {
			return nil, "", errLinked
		}
		last = fi
	}
	root, err := os.OpenRoot(at)
	if err != nil {
		return nil, "", err
	}
	if last != nil {
		// A folder on the way changed into a link after it was checked.
		if fi, err := root.Lstat("."); err != nil || !os.SameFile(fi, last) {
			root.Close()
			return nil, "", errLinked
		}
	}
	return root, name, nil
}
