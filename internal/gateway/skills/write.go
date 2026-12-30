package skills

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"path"
	"slices"

	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// current is the skill at p of owner's home, read whole, and whether there
// is one; field names the request field a skill too large is blamed on.
func (a *API) current(ctx context.Context, owner, p, field string) (folder, bool, error) {
	f, err := readFolder(ctx, a.Homes, owner, p)
	switch {
	case errors.Is(err, errTooLarge):
		return folder{}, false, problem.FieldError(field, reasons.MsgSkillTooLarge, tooLarge)
	case errors.Is(err, fs.ErrNotExist):
		return folder{}, false, nil
	case err != nil:
		return folder{}, false, unreadable(owner, err)
	}
	return f, true, nil
}

// keep records the skill at p of owner's home, read whole, as a version
// of kind (keep, or remove before its folder is deleted).
func (a *API) keep(ctx context.Context, actor model.Actor, owner, p, kind string) (store.SkillVersion, error) {
	f, ok, err := a.current(ctx, owner, p, "body.path")
	if err != nil {
		return store.SkillVersion{}, err
	}
	if !ok {
		return store.SkillVersion{}, notFound()
	}
	return a.record(ctx, actor, owner, p, kind, f.Files)
}

// remove keeps what the skill at p holds as a version of kind remove,
// which puts it back, then deletes its folder.
func (a *API) remove(ctx context.Context, actor model.Actor, owner, p string) (store.SkillVersion, error) {
	v, err := a.keep(ctx, actor, owner, p, store.SkillRemove)
	if err != nil {
		return store.SkillVersion{}, err
	}
	if err := a.Homes.RemoveFolder(ctx, owner, p); err != nil {
		return store.SkillVersion{}, unreadable(owner, err)
	}
	return v, nil
}

// record adds fileset, what the folder p of owner's home holds now, as a
// version of kind, with which of its files the owner may run.
func (a *API) record(ctx context.Context, actor model.Actor, owner, p, kind string, fileset map[string][]byte) (store.SkillVersion, error) {
	run, err := a.runnable(ctx, owner, p, fileset)
	if err != nil {
		return store.SkillVersion{}, unreadable(owner, err)
	}
	return a.DB.Skills().AddVersion(ctx, actor, store.SkillVersion{Owner: owner, Path: p, Kind: kind, Digest: digest(fileset), Files: fileset, Runnable: run})
}

// runnable is the paths of fileset, in the folder p, that the owner may
// run, sorted: one look at each folder that holds them.
func (a *API) runnable(ctx context.Context, owner, p string, fileset map[string][]byte) ([]string, error) {
	dirs := map[string]bool{}
	for f := range fileset {
		dirs[path.Dir(f)] = true
	}
	run := []string{}
	for _, d := range slices.Sorted(maps.Keys(dirs)) {
		names, err := a.Homes.Executables(ctx, owner, path.Join(p, d))
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			if f := path.Join(d, n); hasFile(fileset, f) {
				run = append(run, f)
			}
		}
	}
	slices.Sort(run)
	return run, nil
}

func hasFile(fileset map[string][]byte, f string) bool {
	_, ok := fileset[f]
	return ok
}

// write makes the folder p of owner's home hold fileset in place of
// before (nil for a folder that is not there): it writes each file that is
// new or changed, deletes each file of before that fileset lacks, and
// leaves every other file, and every link, as it is. A file it writes may
// run when run lists it, and otherwise keeps the mode it had. SKILL.md is
// written last, so the agent reads the new instructions only once the rest
// is in place. Then fileset is recorded as a version of kind.
//
// A write that fails part way stops there and says so: no version is
// recorded, so the skill shows as changed.
func (a *API) write(ctx context.Context, actor model.Actor, owner, p, kind string, before, fileset map[string][]byte, run []string) (store.SkillVersion, error) {
	var steps []string
	for _, f := range slices.Sorted(maps.Keys(fileset)) {
		if b, ok := before[f]; (!ok || !bytes.Equal(b, fileset[f])) && f != "SKILL.md" {
			steps = append(steps, f)
		}
	}
	for _, f := range slices.Sorted(maps.Keys(before)) {
		if _, ok := fileset[f]; !ok {
			steps = append(steps, f)
		}
	}
	if b, ok := before["SKILL.md"]; !ok || !bytes.Equal(b, fileset["SKILL.md"]) {
		steps = append(steps, "SKILL.md")
	}
	for done, f := range steps {
		var err error
		if b, ok := fileset[f]; ok {
			err = a.Homes.WriteFile(ctx, owner, path.Join(p, f), b, slices.Contains(run, f))
		} else {
			err = a.Homes.DeleteFile(ctx, owner, path.Join(p, f))
		}
		if err != nil {
			return store.SkillVersion{}, stopped(owner, p, f, done, err)
		}
	}
	return a.record(ctx, actor, owner, p, kind, fileset)
}

// stopped is the error of a write of the skill at p that failed at its
// file f, after done files were written or deleted.
func stopped(owner, p, f string, done int, err error) error {
	if done > 0 {
		slog.Warn("skills.write_stopped", "person", owner, "skill", p, "done", done, "error", err)
		return problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgSkillWriteStopped))
	}
	switch {
	case errors.Is(err, files.ErrNotFound):
		// A folder on the way is something else, such as a link.
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgSkillNotAFolder))
	case errors.Is(err, files.ErrExists):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgSkillFiles, "something other than a file is at "+f))
	}
	return unreadable(owner, err)
}
