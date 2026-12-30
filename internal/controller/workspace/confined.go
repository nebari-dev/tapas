package workspace

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/podfiles"
	"github.com/nebari-dev/javo/internal/workload"
)

// An app that an agent works on where others read the answer (a Slack
// channel) is confined: it opens the folder of its file and no other file of
// its owner's home (model.App.Confined). Else the agent, whose own shell is
// held to such folders there, could have the app read the rest for it.

// OwnFolder is the folder of the home a confined app is held to, relative to
// the home: that of its file, or the one it opens. Empty when it has none of
// its own: it opens no file of the home, one at the top of it, or a hidden
// place.
func OwnFolder(app *model.App) string {
	if app.File == "" || app.Source != nil {
		return ""
	}
	at := path.Clean(app.File)
	if path.Ext(at) != "" {
		at = path.Dir(at)
	}
	if at == "." || !filepath.IsLocal(at) || slices.ContainsFunc(strings.Split(at, "/"), func(s string) bool { return strings.HasPrefix(s, ".") }) {
		return ""
	}
	return at
}

// CanConfine is whether the platform can hold an app of t to its own folder:
// lock is workloads.landlock, whose lock comes with the platform's files, and
// no step may run or copy what the app chose outside it. Notebooks, coding
// agents and terminals keep their state all over the home.
func CanConfine(app *model.App, t *model.Template, lock bool) bool {
	return lock && t != nil && t.Spec.UsesPodFiles() && !t.Spec.UserImage && (t.Spec.Category == "web" || t.Spec.Category == "dashboards") &&
		app.ParentID == "" && app.Environment == nil && OwnFolder(app) != ""
}

// confined is whether the app of in is planned held to its own folder. As a
// process of a machine it shares that machine's /tmp, and is not.
func confined(in Inputs) bool {
	return in.App.Confined == model.Confined && in.Host == nil && CanConfine(in.App, in.Template, in.Images.LockAgents)
}

// confines is confined for the apps r runs.
func (r *Reconciler) confines(app *model.App, t *model.Template) bool {
	return app.Confined == model.Confined && r.Host == nil && CanConfine(app, t, r.LockAgents)
}

// ownFolderLock is the pod file that starts a command held to ws's own
// folder, up to what else it is granted and --.
func (p places) ownFolderLock(ws *model.App) []string {
	return []string{path.Join(p.files, "agents", "own-folder.sh"), p.home, path.Join(p.home, OwnFolder(ws))}
}

// confineCopy has the step that copies the page of a site on t out of the
// home (siteFromHomeStep) read ws's own folder only. What serves the page
// has no home.
func (p places) confineCopy(u *workload.Unit, ws *model.App, t *model.Template) {
	u.Command = slices.Concat(p.ownFolderLock(ws), []string{"--rw", t.Spec.Build.ServeDir, "--"}, u.Command)
	u.Mounts = append(u.Mounts, podfiles.ReadOnly())
}

// ProjectOf is the folder of the home a coding agent app works in, relative
// to the home, locked in or not told of any (lockFolder).
func ProjectOf(agent *model.App) string {
	return strings.TrimPrefix(containerPlaces.lockFolder(agent), containerPlaces.home+"/")
}
