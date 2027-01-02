package chatbridge

import (
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// ChannelHeader names, in every answer, the model.Channel the pod was built
// for (Config.Channel). The gateway asks nothing of a pod that does not say
// the one it wants: its answers are shown to everyone in the channel.
const ChannelHeader = "X-Tapas-Channel"

// ChannelEnv tells the bridge the Channel. A controller of a version that
// knows of no channels builds the pod with the person's home, and does not
// set it.
const ChannelEnv = "TAPAS_CHANNEL"

// RouteFile gives a file of the home by its path in it. Only the bridge of
// a pod that works for a channel has it.
const RouteFile = "GET /v1/files/{path...}"

func (b *Bridge) file(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("path")
	hidden := func(s string) bool { return s == "" || s[0] == '.' }
	none := func() { writeError(w, http.StatusNotFound, CodeNotFound, "There is no such file.") }
	if path.Clean(p) != p || !filepath.IsLocal(p) || slices.ContainsFunc(strings.Split(p, "/"), hidden) {
		none()
		return
	}
	dir, name, err := openFolder(b.cfg.Home, p)
	if err != nil {
		none()
		return
	}
	defer dir.Close()
	// Not waited for: a pipe has no end.
	f, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		none()
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		none()
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	_, _ = io.CopyN(w, f, fi.Size())
}
