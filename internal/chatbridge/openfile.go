package chatbridge

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// MaxOpenFile is the largest file RouteOpenFile gives.
const MaxOpenFile = 50 << 20

// OpenFileBody asks for the file Path, which is in one of Folders, all
// relative to the home: those the shell of the answer may open, as the
// gateway says.
type OpenFileBody struct {
	Path    string   `json:"path"`
	Folders []string `json:"folders"`
}

var errNotInFolders = errors.New("not a file in the folders")

// openFile answers with a copy of the file, taken before any of it is given:
// what the shell of the answer, or what it left running, makes of the name
// meanwhile leads nowhere else.
func (b *Bridge) openFile(w http.ResponseWriter, r *http.Request) {
	var body OpenFileBody
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "The body must be JSON with the file and the folders.")
		return
	}
	f, size, err := copyOf(b.cfg.Home, body)
	if err != nil {
		writeError(w, http.StatusNotFound, CodeNotFound, "There is no such file in the folders of this answer.")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	_, _ = io.Copy(w, f)
}

// copyOf is a copy of the file body asks for in home, which has no name, and
// its size; one larger than MaxOpenFile is cut one byte after it. The
// outermost folder is opened, for the shell can put nothing in the place of
// that one, and the file from it, by which no link leads out.
func copyOf(home string, body OpenFileBody) (*os.File, int64, error) {
	p, folder := path.Clean(body.Path), ""
	for _, d := range body.Folders {
		if d = path.Clean(d); strings.HasPrefix(p, d+"/") && filepath.IsLocal(d) && (folder == "" || len(d) < len(folder)) {
			folder = d
		}
	}
	if home == "" || folder == "" {
		return nil, 0, errNotInFolders
	}
	root, _, err := openFolder(home, folder+"/")
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	// Not waited for: a pipe has no end.
	f, err := root.OpenFile(strings.TrimPrefix(p, folder+"/"), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, 0, errNotInFolders
	}
	out, err := os.CreateTemp("", "javo-shared-")
	if err != nil {
		return nil, 0, err
	}
	_ = os.Remove(out.Name())
	size, err := io.Copy(out, io.LimitReader(f, MaxOpenFile+1))
	if err == nil {
		_, err = out.Seek(0, io.SeekStart)
	}
	if err != nil {
		out.Close()
		return nil, 0, err
	}
	return out, size, nil
}
