// Package confine decides which of a person's apps an answer that others
// read (store.OpenRuns) may work on, and which files of theirs it may touch.
//
// The answering agent's own shell opens a few folders there. An app is a
// second way to the rest of the home: it runs what is in its folder, with
// more of the home than that, and shows what it read in its log, its files
// and its answers. So the agent may work on an app only when the platform
// itself holds that app to its own folder (model.App.Confined), or when the
// app never sees the home (workspace.WithoutOwnerFiles), and when it holds no
// secret of theirs. Any other is private to the answer.
package confine

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/controller/workspace"
	"github.com/nebari-dev/javo/internal/gateway/envvars"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// RunsDir is the folder of a chat app's project that holds one folder for
// each conversation others read: what the agent makes there, and nothing
// from its other chats.
const RunsDir = "channels"

const (
	// settle is how long an app is waited for to be confined: its old pod
	// ends (a grace period of 30 s) and the new one is made.
	settle = 75 * time.Second
	poll   = 500 * time.Millisecond
)

// Apps answers for the apps in DB.
type Apps struct {
	DB *store.Store
	// Lock is workloads.landlock, without which nothing is confined.
	Lock bool
	// Settle replaces settle, in tests.
	Settle time.Duration
}

type askedKey struct{}

// Asked is ctx in which an app is created confined (Asks).
func Asked(ctx context.Context) context.Context { return context.WithValue(ctx, askedKey{}, true) }

// Asks reports whether an app created in ctx is to be confined.
func Asks(ctx context.Context) bool { return ctx.Value(askedKey{}) != nil }

// look is what owner has, read once.
type look struct {
	Apps
	apps []model.App
	tpls map[string]*model.Template
	jobs []string
}

func (a Apps) look(ctx context.Context, owner string) (*look, error) {
	apps, err := a.DB.Apps().List(ctx, owner, true)
	if err != nil {
		return nil, err
	}
	l := &look{Apps: a, tpls: map[string]*model.Template{}}
	for _, app := range apps {
		if app.Owner == owner && app.DeletedAt.IsZero() {
			l.apps = append(l.apps, app)
		}
	}
	tpls, err := a.DB.Templates().List(ctx)
	if err != nil {
		return nil, err
	}
	for i := range tpls {
		l.tpls[tpls[i].Name] = &tpls[i]
	}
	jobs, err := a.DB.Jobs().List(ctx, owner)
	if err != nil {
		return nil, err
	}
	for i := range jobs {
		b, err := json.Marshal(jobs[i].Spec)
		if err != nil {
			return nil, err
		}
		l.jobs = append(l.jobs, string(b))
	}
	return l, nil
}

// within is whether p is dir or under it.
func within(dir, p string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// settled is whether app is confined and nothing of it runs that was not.
func (l *look) settled(app *model.App) bool {
	return app.Confined == model.Confined && workspace.CanConfine(app, l.tpls[app.Template], l.Lock) &&
		(app.Status.Confined || app.Status.ObservedVersion == 0)
}

// agent is whether app is a coding agent.
func (l *look) agent(app *model.App) bool {
	t := l.tpls[app.Template]
	return t != nil && t.Spec.Category == model.CategoryAgents
}

// made is whether folder is one an answer others read made (RunsDir).
func (l *look) made(folder string) bool {
	return slices.ContainsFunc(l.apps, func(app model.App) bool {
		return l.agent(&app) && strings.HasPrefix(folder, path.Join(workspace.ProjectOf(&app), RunsDir)+"/")
	})
}

// alone is whether nothing of the person's that is not confined runs what is
// in folder: another app with a folder in it or around it, or a job that
// names it. An agent's project may be around it, never in it, and any app's
// around one that such an answer made, which that app knows nothing of.
func (l *look) alone(folder, except string) bool {
	made := l.made(folder)
	for i := range l.apps {
		app := &l.apps[i]
		if l.agent(app) {
			if within(folder, workspace.ProjectOf(app)) {
				return false
			}
			continue
		}
		other := workspace.OwnFolder(app)
		if app.ID != except && other != "" && (within(folder, other) || !made && within(other, folder)) && !l.settled(app) {
			return false
		}
	}
	return !slices.ContainsFunc(l.jobs, func(spec string) bool { return strings.Contains(spec, folder) })
}

// is whether an answer others read may work on app as it is now.
func (l *look) is(ctx context.Context, app *model.App) bool {
	own := l.settled(app) && l.alone(workspace.OwnFolder(app), app.ID)
	return (own || workspace.WithoutOwnerFiles(app)) && envvars.HoldsNone(ctx, l.DB, app)
}

// can is whether it may once app is confined.
func (l *look) can(ctx context.Context, app *model.App) bool {
	return app.Confined != model.ConfinedNoMore && workspace.CanConfine(app, l.tpls[app.Template], l.Lock) &&
		l.alone(workspace.OwnFolder(app), app.ID) && envvars.HoldsNone(ctx, l.DB, app)
}

func (l *look) named(match func(*model.App) bool) *model.App {
	if i := slices.IndexFunc(l.apps, func(a model.App) bool { return match(&a) }); i >= 0 {
		return &l.apps[i]
	}
	return nil
}

// Is reports whether an answer others read may be given what owner's app
// name wrote. ok is false when they have no such app.
func (a Apps) Is(ctx context.Context, owner, name string) (is, ok bool, err error) {
	return a.of(ctx, owner, name, func(l *look, app *model.App) (bool, error) {
		if app.Confined != model.Confined {
			return l.is(ctx, app), nil
		}
		return a.await(ctx, owner, app.ID)
	})
}

// Ensure has owner's app name be one that an answer others read may work on,
// confining it as actor when that is what it takes, and reports whether it
// is. ok is false when they have no such app.
func (a Apps) Ensure(ctx context.Context, actor model.Actor, owner, name string) (is, ok bool, err error) {
	return a.of(ctx, owner, name, func(l *look, app *model.App) (bool, error) { return a.ensure(ctx, actor, l, app) })
}

func (a Apps) of(ctx context.Context, owner, name string, is func(*look, *model.App) (bool, error)) (bool, bool, error) {
	l, err := a.look(ctx, owner)
	if err != nil {
		return false, false, err
	}
	app := l.named(func(app *model.App) bool { return app.Name == name })
	if app == nil {
		return false, false, nil
	}
	got, err := is(l, app)
	return got, true, err
}

func (a Apps) ensure(ctx context.Context, actor model.Actor, l *look, app *model.App) (bool, error) {
	if l.is(ctx, app) {
		return true, nil
	}
	if !l.can(ctx, app) {
		return false, nil
	}
	for {
		_, err := a.DB.Apps().Confine(ctx, actor, *app)
		if err == nil {
			return a.await(ctx, app.Owner, app.ID)
		}
		if !errors.Is(err, store.ErrConflict) {
			return false, err
		}
		now, err := a.DB.Apps().Get(ctx, app.ID)
		if err != nil {
			return false, err
		}
		app = &now
	}
}

// await waits for the app id, confined, to run so.
func (a Apps) await(ctx context.Context, owner, id string) (bool, error) {
	limit := a.Settle
	if limit == 0 {
		limit = settle
	}
	for end := time.Now().Add(limit); ; {
		l, err := a.look(ctx, owner)
		if err != nil {
			return false, err
		}
		app := l.named(func(app *model.App) bool { return app.ID == id })
		if app == nil || !l.can(ctx, app) {
			return false, nil
		}
		if l.is(ctx, app) {
			return true, nil
		}
		if time.Now().After(end) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(poll):
		}
	}
}

// Fits reports whether app, which owner's agent is about to create in an
// answer others read, will be one it may work on, created confined: its
// folder is one an answer others still read made, or that of an app that is
// one already.
func (a Apps) Fits(ctx context.Context, agent, app *model.App) (bool, error) {
	l, err := a.look(ctx, agent.Owner)
	if err != nil {
		return false, err
	}
	folder := workspace.OwnFolder(app)
	if !workspace.CanConfine(app, l.tpls[app.Template], l.Lock) || envvars.AppGetsToken(app, l.tpls[app.Template]) || !l.alone(folder, "") {
		return false, nil
	}
	if in, ok := strings.CutPrefix(folder, path.Join(workspace.ProjectOf(agent), RunsDir)+"/"); ok {
		// One that went on in private holds what it read there.
		conversation, _, _ := strings.Cut(in, "/")
		run, err := a.DB.OpenRuns().Get(ctx, conversation)
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return run.Open(time.Now()), err
	}
	return slices.ContainsFunc(l.folders(ctx), func(open string) bool { return within(open, folder) }), nil
}

// folders are those of the apps an answer others read may work on.
func (l *look) folders(ctx context.Context) []string {
	var out []string
	for i := range l.apps {
		if app := &l.apps[i]; !workspace.WithoutOwnerFiles(app) && l.is(ctx, app) {
			out = append(out, workspace.OwnFolder(app))
		}
	}
	return out
}

// RunFolder is the folder of the home that is the conversation's own, of the
// chat app agent.
func RunFolder(agent *model.App, conversation string) string {
	return path.Join(workspace.ProjectOf(agent), RunsDir, conversation)
}

// Folders are the folders of the home the answer to conversation may read
// and change, and others may be given files from: its uploads, its own and
// those of the apps it may work on. Only the last two can run anything; its
// own is left out while something that is not confined does so there.
func (a Apps) Folders(ctx context.Context, agent *model.App, conversation string) ([]string, error) {
	l, err := a.look(ctx, agent.Owner)
	if err != nil {
		return nil, err
	}
	out := []string{path.Join(chatbridge.UploadsDir, conversation)}
	if own := RunFolder(agent, conversation); l.alone(own, "") {
		out = append(out, own)
	}
	return append(out, l.folders(ctx)...), nil
}

// inHome finds the paths of the home a command names in full.
var inHome = regexp.MustCompile(`(?:~|\$HOME|\$\{HOME\}|/home/user)/([^\s'"` + "`" + `;|&<>()$*?]+)`)

// Reach has the answer to conversation reach file, a path of the home, and
// the apps whose folders command names, confining those apps as actor; it
// reports false when file or one of them is private to it.
func (a Apps) Reach(ctx context.Context, actor model.Actor, agent *model.App, conversation, file, command string) (bool, error) {
	open, err := a.Folders(ctx, agent, conversation)
	if err != nil {
		return false, err
	}
	l, err := a.look(ctx, agent.Owner)
	if err != nil {
		return false, err
	}
	paths := []string{}
	if file != "" {
		paths = append(paths, path.Clean(file))
	}
	for _, m := range inHome.FindAllStringSubmatch(command, -1) {
		paths = append(paths, path.Clean(m[1]))
	}
	for i, p := range paths {
		if slices.ContainsFunc(open, func(dir string) bool { return within(dir, p) }) {
			continue
		}
		app := l.named(func(app *model.App) bool {
			folder := workspace.OwnFolder(app)
			return folder != "" && within(folder, p) && !within(folder, workspace.ProjectOf(agent)) && !l.agent(app)
		})
		if app == nil {
			if i == 0 && file != "" {
				return false, nil
			}
			continue // the shell is refused it
		}
		if ok, err := a.ensure(ctx, actor, l, app); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}
