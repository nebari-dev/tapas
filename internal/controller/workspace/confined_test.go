package workspace

import (
	"slices"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/workload"
)

const ownFolderLock = "/opt/javo/agents/own-folder.sh"

// An app an agent worked on where others read the answer opens its own
// folder and nothing else of the home: not the agent's folder, its state or
// what its owner added to it, and no SSH key.
func TestAConfinedAppOpensOnlyItsOwnFolder(t *testing.T) {
	t.Parallel()
	ws, tpl, pi := madeApp(t)
	pi.Folders = []model.FolderGrant{{Path: "data", Mode: model.FolderRead}}
	ws.File = "projects/api/random/app.py"
	plain := madeArgv(t, Inputs{App: ws, Template: tpl, Maker: pi, Images: testImages})
	ws.Confined = model.Confined
	want := slices.Concat([]string{ownFolderLock, "/home/user", "/home/user/projects/api/random", "--"}, plain)
	for _, madeBy := range []string{"pi", ""} {
		ws.MadeBy = madeBy
		in := Inputs{App: ws, Template: tpl, Images: lockedImages()} // the agent may be gone
		if got := madeArgv(t, in); !slices.Equal(got, want) {
			t.Fatalf("made by %q: argv =\n%q\nwant\n%q", madeBy, got, want)
		}
		if m := mountAtPath(&madePod(t, in).Spec.Containers[0], "/home/user/.ssh"); m == nil {
			t.Errorf("made by %q: the app sees ~/.ssh", madeBy)
		}
	}
	// Its owner's change in the browser gives it back what it had.
	ws.Confined = model.ConfinedNoMore
	if got := madeArgv(t, Inputs{App: ws, Template: tpl, Images: lockedImages()}); slices.Contains(got, ownFolderLock) {
		t.Errorf("no longer confined: argv %q", got)
	}
}

// A page of a confined static site is copied out of its own folder only: a
// link there does not lead elsewhere. What serves it never sees the home.
func TestAConfinedSiteIsCopiedFromItsOwnFolder(t *testing.T) {
	t.Parallel()
	tpl := shippedTemplate(t, "static-site")
	ws := &model.App{ID: "app-1", Namespace: "javo-apps", Name: "page", Owner: "alice", Template: tpl.Name, File: "pages/hello/index.html", MadeBy: "pi", Confined: model.Confined}
	pod := madePod(t, Inputs{App: ws, Template: tpl, Images: lockedImages()})
	cp := initNamed(t, pod, "site-copy")
	want := []string{ownFolderLock, "/home/user", "/home/user/pages/hello", "--rw", "/usr/share/nginx/html", "--", "cp", "/home/user/pages/hello/index.html", "/usr/share/nginx/html/index.html"}
	if !slices.Equal(cp.Command, want) || mountAtPath(&cp, "/opt/javo") == nil {
		t.Errorf("site-copy = %q, mounts %+v", cp.Command, cp.VolumeMounts)
	}
	if v := volumeNamed(pod, mountAtPath(&pod.Spec.Containers[0], "/home/user").Name); v == nil || v.EmptyDir == nil {
		t.Errorf("the server sees the home: %+v", v)
	}
}

// Only an app whose every part the platform can hold to a folder of its
// own counts as one that can be confined.
func TestWhichAppsCanBeConfined(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		what, template string
		change         func(*model.App)
		off, want      bool
	}{
		{what: "a dashboard", template: "streamlit", want: true},
		{what: "a command", template: "custom", change: func(a *model.App) { a.File = "agents/x" }, want: true},
		{what: "a page", template: "static-site", change: func(a *model.App) { a.File = "agents/x/index.html" }, want: true},
		{what: "the lock is off", template: "streamlit", off: true},
		{what: "no folder", template: "custom", change: func(a *model.App) { a.File = "" }},
		{what: "a file at the top of the home", template: "streamlit", change: func(a *model.App) { a.File = "app.py" }},
		{what: "a hidden folder", template: "streamlit", change: func(a *model.App) { a.File = "agents/.secret/app.py" }},
		{what: "a path out of the home", template: "streamlit", change: func(a *model.App) { a.File = "../x/app.py" }},
		{what: "an image", template: "container"},
		{what: "a repository", template: "streamlit", change: func(a *model.App) { a.Source = &model.Source{URL: "https://git.example.com/a/b"} }},
		{what: "an environment of its own", template: "streamlit", change: func(a *model.App) { a.Environment = &model.Environment{Name: "mine"} }},
		{what: "a notebook", template: "jupyterlab", change: func(a *model.App) { a.File = "agents/x" }},
		{what: "an agent", template: "herdr", change: func(a *model.App) { a.File = "agents/x" }},
	} {
		app := &model.App{Name: "x", Owner: "alice", Template: c.template, File: "agents/x/app.py"}
		if c.change != nil {
			c.change(app)
		}
		if got := CanConfine(app, shippedTemplate(t, c.template), !c.off); got != c.want {
			t.Errorf("%s: %v, want %v", c.what, got, c.want)
		}
	}
}

// Confining an app replaces its running pod, once.
func TestConfiningAnAppReplacesItsPod(t *testing.T) {
	t.Parallel()
	ws, tpl, pi := madeApp(t)
	r, layout := &Reconciler{LockAgents: true}, testLayout(FixedUID)
	was := workload.Fingerprint{Layout: r.layoutFingerprint(ws, tpl, layout, pi)}
	ws.Confined = model.Confined
	now := workload.Fingerprint{Layout: r.layoutFingerprint(ws, tpl, layout, pi)}
	if !now.Outdated(was) || now != (workload.Fingerprint{Layout: r.layoutFingerprint(ws, tpl, layout, nil)}) {
		t.Error("the pod was not replaced once")
	}
}
