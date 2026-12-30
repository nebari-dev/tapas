// Package skills serves a person's skills for Knowledge: the skills the
// chat's agent (pi) finds in their home, in the open SKILL.md format, with
// where each is, whether it is off, and whether the person confirmed it as
// it is now (nebari-dev/tapas#555).
//
// What a skill says is never run or rendered here: it is read as text,
// within limits, from the folders pi reads, and no link is followed. Off is
// kept in the database and sent with every chat message, so nothing written
// in the home turns a skill back on. Versions the person confirmed are kept
// in the database too: a skill whose files differ from the last version the
// person confirmed was changed by something else (an agent can write the
// home), and is shown so.
package skills

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

const (
	listRoute    = "/api/skills"
	detailRoute  = "/api/skills/detail"
	versionRoute = "/api/skills/version"
	keepRoute    = "/api/skills/keep"
	removeRoute  = "/api/skills/remove"
	restoreRoute = "/api/skills/restore"
	offRoute     = "/api/skills/off"
)

// Homes reads and writes a person's home: files.Lister in production.
type Homes interface {
	files.FolderReader
	WriteFile(ctx context.Context, userID, path string, data []byte, exec bool) error
	DeleteFile(ctx context.Context, userID, path string) error
	Executables(ctx context.Context, userID, dir string) ([]string, error)
	RemoveFolder(ctx context.Context, userID, path string) error
}

// API is the skills routes.
type API struct {
	DB    *store.Store
	Homes Homes
}

// The states of a skill: how its files stand against the last version the
// person confirmed.
const (
	// StateConfirmed: the files are the last version the person confirmed.
	StateConfirmed = "confirmed"
	// StateNew: no version was ever confirmed; it came from outside
	// Knowledge and its approvals.
	StateNew = "new"
	// StateChanged: the files differ from the last version confirmed.
	StateChanged = "changed"
	// StateUnchecked: too large or unreadable to compare.
	StateUnchecked = "unchecked"
	// StateRemoved: removed in Knowledge; its last version puts it back.
	StateRemoved = "removed"
	// StateMissing: its folder went away outside Knowledge.
	StateMissing = "missing"
)

// SkillView is one skill as Knowledge shows it.
type SkillView struct {
	Path        string `json:"path" doc:"The skill's folder, as a path in your home; it names the skill in every other call"`
	Name        string `json:"name" doc:"SKILL.md's name, or the folder's when SKILL.md does not read (see problem)"`
	Description string `json:"description" doc:"SKILL.md's description; empty when it does not read"`
	Folder      string `json:"folder" enum:".pi/agent/skills,.agents/skills" doc:"Where in your home the chat's agent finds it"`
	Off         bool   `json:"off" doc:"You turned it off: the chat's agent is not told of it, and /skill: of it does not load it"`
	State       string `json:"state" enum:"confirmed,new,changed,unchecked,removed,missing" doc:"confirmed: as you last kept or approved it. new: never confirmed, it came from outside Knowledge. changed: its files differ from the version you last confirmed. unchecked: too large or unreadable to compare. removed: you removed it; its last version puts it back. missing: its folder went away without your approval"`
	Problem     string `json:"problem,omitempty" doc:"Why it could not be read whole or SKILL.md does not read"`
	Version     int64  `json:"version,omitempty" doc:"The last version you confirmed; absent when none"`
}

// SkillList is the list's answer.
type SkillList struct {
	Skills  []SkillView `json:"skills" doc:"Your skills, by path"`
	Removed []SkillView `json:"removed" doc:"Skills you confirmed whose folder is gone: removed in Knowledge, or missing; each by path, named as its last version"`
}

// SkillVersionText is one version of a skill, to read before going back
// to it.
type SkillVersionText struct {
	SkillVersionView
	Text  string          `json:"text" doc:"SKILL.md of this version, as written; never rendered or run"`
	Files []SkillFileView `json:"files" doc:"The files of this version, by path"`
}

// SkillChanged is the version a change recorded.
type SkillChanged struct {
	Version int64 `json:"version" doc:"The version recorded; going back to it undoes what came after"`
}

// SkillFileView is one file of a skill's folder.
type SkillFileView struct {
	Path string `json:"path" doc:"Its path in the skill's folder"`
	Size int64  `json:"size"`
}

// SkillVersionView is one version of a skill you confirmed.
type SkillVersionView struct {
	Version   int64     `json:"version"`
	Kind      string    `json:"kind" enum:"keep,add,change,remove,restore" doc:"keep: kept as found. add, change: written by a change you approved. remove: removed, with what it held. restore: put back from an earlier version"`
	CreatedAt time.Time `json:"createdAt"`
	Current   bool      `json:"current" doc:"The skill's files are this version's now"`
}

// SkillDetail is one skill with its text.
type SkillDetail struct {
	SkillView
	Text    string             `json:"text" doc:"SKILL.md as written, as text; never rendered or run. Empty when it could not be read"`
	Files   []SkillFileView    `json:"files" doc:"The files of its folder, by path; empty when it could not be read whole"`
	History []SkillVersionView `json:"history" doc:"The versions you confirmed, newest first"`
}

type pathInput struct {
	Path string `query:"path" required:"true" maxLength:"1024" doc:"The skill's folder, as a path in your home"`
}

type versionInput struct {
	Path    string `query:"path" required:"true" maxLength:"1024" doc:"The skill's folder, as a path in your home"`
	Version int64  `query:"version" required:"true" minimum:"1"`
}

type skillChangeInput struct {
	Body struct {
		Path    string `json:"path" maxLength:"1024" doc:"The skill's folder, as a path in your home"`
		Version int64  `json:"version,omitempty" minimum:"1" doc:"For restore: the version to put back"`
	}
}

type skillOffInput struct {
	Body struct {
		Path string `json:"path" maxLength:"1024" doc:"The skill's folder, as a path in your home"`
		Off  bool   `json:"off" doc:"true turns it off, false on"`
	}
}

// Register adds the skills routes.
func (a *API) Register(api huma.API) {
	tagged := func(op huma.Operation) huma.Operation {
		op.Tags = []string{"skills"}
		op.Errors = append(op.Errors, http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable)
		return op
	}
	huma.Register(api, tagged(huma.Operation{
		OperationID: "listSkills", Method: http.MethodGet, Path: listRoute,
		Summary: "Your skills: the SKILL.md folders the chat's agent finds in your home",
		Description: "The skills in .pi/agent/skills and .agents/skills of your home, a folder with a SKILL.md at most three folders " +
			"below one, each with its name and description, whether you turned it off, and whether its files are the version " +
			"you last confirmed. 503 while your home cannot be read.",
	}), a.list)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getSkill", Method: http.MethodGet, Path: detailRoute,
		Summary:     "One of your skills, with SKILL.md as written and the versions you confirmed",
		Description: "404 when the path is no skill of yours; 422 when it is not inside .pi/agent/skills or .agents/skills.",
		Errors:      []int{http.StatusNotFound, http.StatusUnprocessableEntity},
	}), a.detail)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "setSkillOff", Method: http.MethodPut, Path: offRoute,
		Summary: "Turn one of your skills off or on (browser session only)",
		Description: "From your next message the chat's agent is not told of a skill that is off, and /skill: of it does not load it. " +
			"Only you, signed in in the browser, can: an agent proposes it as a skill-change plan. 422 for a path that is " +
			"not a skill folder.",
		DefaultStatus: http.StatusNoContent,
		Security:      authn.SessionOnly,
		Errors:        []int{http.StatusUnprocessableEntity},
	}), a.setOff)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getSkillVersion", Method: http.MethodGet, Path: versionRoute,
		Summary:     "One version of a skill you confirmed, with its SKILL.md",
		Description: "404 when there is no such version.",
		Errors:      []int{http.StatusNotFound, http.StatusUnprocessableEntity},
	}), a.version)
	change := func(id, route, summary, description string, h func(context.Context, *skillChangeInput) (*struct{ Body SkillChanged }, error)) {
		huma.Register(api, tagged(huma.Operation{
			OperationID: id, Method: http.MethodPost, Path: route,
			Summary:     summary + " (browser session only)",
			Description: description + " Only you, signed in in the browser, can: an agent proposes it as a skill-change plan.",
			Security:    authn.SessionOnly,
			Errors:      []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
		}), h)
	}
	change("keepSkill", keepRoute, "Confirm one of your skills as it is now",
		"Records its files as a version, so a later change made without your approval shows. 422 when it is too large to read whole.", a.keepRoute)
	change("removeSkill", removeRoute, "Remove one of your skills",
		"Records what it holds as a version, then deletes its folder; restoring that version undoes it. 422 when it is too large to read whole.", a.removeRoute)
	change("restoreSkill", restoreRoute, "Put back a version of one of your skills",
		"Writes that version's files that differ from the folder and deletes the files it lacks, leaving other files and links as they are; files that could run in that version can again. Records it as a new version. 404 when there is no such version; 409 when something other than a folder is at the path; 503 when the write stopped part way, with no version recorded.", a.restoreRoute)
}

// changing is who changes owner's skill at p in a browser session, or why not.
func (a *API) changing(ctx context.Context, p string) (model.Actor, string, error) {
	if authn.NoTokens(ctx) != nil {
		return model.Actor{}, "", problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgSkillSessionOnly))
	}
	if err := a.on(); err != nil {
		return model.Actor{}, "", err
	}
	if _, ok := skillFolder(p); !ok {
		return model.Actor{}, "", problem.FieldError("body.path", reasons.MsgSkillPath)
	}
	return authn.Actor(ctx), authn.User(ctx).ID, nil
}

func changed(v store.SkillVersion, err error) (*struct{ Body SkillChanged }, error) {
	if err != nil {
		return nil, err
	}
	return &struct{ Body SkillChanged }{Body: SkillChanged{Version: v.Version}}, nil
}

func (a *API) keepRoute(ctx context.Context, in *skillChangeInput) (*struct{ Body SkillChanged }, error) {
	actor, owner, err := a.changing(ctx, in.Body.Path)
	if err != nil {
		return nil, err
	}
	return changed(a.keep(ctx, actor, owner, in.Body.Path, store.SkillKeep))
}

func (a *API) removeRoute(ctx context.Context, in *skillChangeInput) (*struct{ Body SkillChanged }, error) {
	actor, owner, err := a.changing(ctx, in.Body.Path)
	if err != nil {
		return nil, err
	}
	return changed(a.remove(ctx, actor, owner, in.Body.Path))
}

func (a *API) restoreRoute(ctx context.Context, in *skillChangeInput) (*struct{ Body SkillChanged }, error) {
	actor, owner, err := a.changing(ctx, in.Body.Path)
	if err != nil {
		return nil, err
	}
	v, err := a.DB.Skills().Version(ctx, owner, in.Body.Path, in.Body.Version)
	if errors.Is(err, store.ErrNotFound) {
		return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgSkillVersionNotFound))
	}
	if err != nil {
		return nil, err
	}
	now, _, err := a.current(ctx, owner, in.Body.Path, "body.path")
	if err != nil {
		return nil, err
	}
	return changed(a.write(ctx, actor, owner, in.Body.Path, store.SkillRestore, now.Files, v.Files, v.Runnable))
}

func (a *API) version(ctx context.Context, in *versionInput) (*struct{ Body SkillVersionText }, error) {
	if err := a.on(); err != nil {
		return nil, err
	}
	if _, ok := skillFolder(in.Path); !ok {
		return nil, problem.FieldError("path", reasons.MsgSkillPath)
	}
	v, err := a.DB.Skills().Version(ctx, authn.User(ctx).ID, in.Path, in.Version)
	if errors.Is(err, store.ErrNotFound) {
		return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgSkillVersionNotFound))
	}
	if err != nil {
		return nil, err
	}
	out := SkillVersionText{SkillVersionView: SkillVersionView{Version: v.Version, Kind: v.Kind, CreatedAt: v.CreatedAt}, Text: string(v.Files["SKILL.md"]), Files: fileViews(v.Files)}
	return &struct{ Body SkillVersionText }{Body: out}, nil
}

// fileViews are fileset's paths and sizes, by path.
func fileViews(fileset map[string][]byte) []SkillFileView {
	out := make([]SkillFileView, 0, len(fileset))
	for p, b := range fileset {
		out = append(out, SkillFileView{Path: p, Size: int64(len(b))})
	}
	slices.SortFunc(out, func(x, y SkillFileView) int { return strings.Compare(x.Path, y.Path) })
	return out
}

func notFound() error { return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgSkillNotFound)) }

func (a *API) on() error {
	if a.DB == nil || a.Homes == nil {
		return problem.Unavailable()
	}
	return nil
}

func (a *API) list(ctx context.Context, _ *struct{}) (*struct{ Body SkillList }, error) {
	if err := a.on(); err != nil {
		return nil, err
	}
	owner := authn.User(ctx).ID
	paths, err := find(files.HomeFS(ctx, a.Homes, owner, ""))
	if err != nil {
		return nil, unreadable(owner, err)
	}
	marks, err := a.marks(ctx, owner)
	if err != nil {
		return nil, err
	}
	out := &struct{ Body SkillList }{Body: SkillList{Skills: make([]SkillView, 0, len(paths))}}
	spent := 0
	for _, p := range paths {
		if spent >= listBudget {
			v := base(p, marks)
			v.Problem = reasons.Msg(reasons.MsgSkillNotListed)
			out.Body.Skills = append(out.Body.Skills, v)
			continue
		}
		v, f, err := a.read(ctx, owner, p, marks)
		for _, b := range f.Files {
			spent += len(b)
		}
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed since it was found
		}
		if err != nil {
			return nil, unreadable(owner, err)
		}
		out.Body.Skills = append(out.Body.Skills, v)
	}
	out.Body.Removed = gone(paths, marks)
	return out, nil
}

// gone are the skills with a version whose folder holds no skill now:
// removed in Knowledge, or missing when they went some other way.
func gone(found []string, m marks) []SkillView {
	out := []SkillView{}
	for _, p := range slices.Sorted(maps.Keys(m.latest)) {
		last := m.latest[p]
		folderOf, ok := skillFolder(p)
		if !ok || slices.Contains(found, p) {
			continue
		}
		v := SkillView{Path: p, Folder: folderOf, Off: slices.Contains(m.off, p), State: StateMissing, Version: last.Version}
		if last.Kind == store.SkillRemove {
			v.State = StateRemoved
		}
		v.Name, v.Description, _ = front(p, last.Files["SKILL.md"])
		out = append(out, v)
	}
	return out
}

func (a *API) detail(ctx context.Context, in *pathInput) (*struct{ Body SkillDetail }, error) {
	if err := a.on(); err != nil {
		return nil, err
	}
	if _, ok := skillFolder(in.Path); !ok {
		return nil, problem.FieldError("path", reasons.MsgSkillPath)
	}
	owner := authn.User(ctx).ID
	marks, err := a.marks(ctx, owner)
	if err != nil {
		return nil, err
	}
	v, f, err := a.read(ctx, owner, in.Path, marks)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, notFound()
	}
	if err != nil {
		return nil, unreadable(owner, err)
	}
	d := SkillDetail{SkillView: v, Files: fileViews(f.Files), History: []SkillVersionView{}}
	d.Text = string(f.Files["SKILL.md"])
	history, err := a.DB.Skills().History(ctx, owner, in.Path)
	if err != nil {
		return nil, err
	}
	for i, h := range history {
		d.History = append(d.History, SkillVersionView{Version: h.Version, Kind: h.Kind, CreatedAt: h.CreatedAt, Current: i == 0 && v.State == StateConfirmed})
	}
	return &struct{ Body SkillDetail }{Body: d}, nil
}

func (a *API) setOff(ctx context.Context, in *skillOffInput) (*struct{}, error) {
	actor, owner, err := a.changing(ctx, in.Body.Path)
	if err != nil {
		return nil, err
	}
	return nil, a.DB.Skills().SetOff(ctx, actor, owner, in.Body.Path, in.Body.Off)
}

// marks are what the database holds of a person's skills: the paths that
// are off and each skill's last version.
type marks struct {
	off    []string
	latest map[string]store.SkillVersion
}

func (a *API) marks(ctx context.Context, owner string) (marks, error) {
	off, err := a.DB.Skills().Off(ctx, owner)
	if err != nil {
		return marks{}, err
	}
	latest, err := a.DB.Skills().Latest(ctx, owner)
	return marks{off: off, latest: latest}, err
}

// read is the skill at p of owner's home as Knowledge shows it, and its
// files when they were read whole; fs.ErrNotExist when p holds no
// SKILL.md. A skill too large to read is shown, with its problem.
func (a *API) read(ctx context.Context, owner, p string, m marks) (SkillView, folder, error) {
	v := base(p, m)
	last, kept := m.latest[p]
	f, err := readFolder(ctx, a.Homes, owner, p)
	switch {
	case errors.Is(err, errTooLarge):
		v.Problem = reasons.Msg(reasons.MsgSkillTooLarge, tooLarge)
		return v, folder{}, nil
	case err != nil:
		return SkillView{}, folder{}, err
	}
	name, description, bad := front(p, f.Files["SKILL.md"])
	v.Name, v.Description = name, description
	if bad != "" {
		v.Problem = reasons.Msg(reasons.MsgSkillUnreadable, bad)
	}
	switch {
	case !kept:
		v.State = StateNew
	case last.Kind != store.SkillRemove && last.Digest == f.Digest:
		v.State = StateConfirmed
	default:
		v.State = StateChanged
	}
	return v, f, nil
}

// base is the skill at p as Knowledge shows it before its files are read:
// named by its folder, unchecked.
func base(p string, m marks) SkillView {
	folderOf, _ := skillFolder(p)
	v := SkillView{Path: p, Name: path.Base(p), Folder: folderOf, Off: slices.Contains(m.off, p), State: StateUnchecked}
	if last, ok := m.latest[p]; ok {
		v.Version = last.Version
	}
	return v
}

// unreadable logs why owner's home could not be read and answers 503.
func unreadable(owner string, err error) error {
	slog.Warn("skills.read_failed", "person", owner, "error", err)
	return problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgSkillsUnreadable))
}
