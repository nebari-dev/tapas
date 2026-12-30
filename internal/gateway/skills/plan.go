package skills

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/skillmd"
	"github.com/nebari-dev/javo/internal/store"
)

// ChangeAction is the catalog action skill-change: an agent proposes a
// change to one of the person's skills, and the person approves it, seeing
// each file before and after. The plan pins the digest of the folder as it
// was shown; a folder that changed since is not written over.
//
// It guards what goes through Tapas only: an agent that can write the home
// can change a skill's files without asking, and Knowledge then shows the
// skill as not confirmed.
func (a *API) ChangeAction() actions.Action { return changeAction{a} }

type changeAction struct{ a *API }

// The params of a skill-change proposal.
const (
	opParam      = "op"
	filesParam   = "files"
	removeParam  = "remove"
	versionParam = "version"
	// digestParam is set by Plan: the folder's digest when the plan was
	// made, empty when there was no skill.
	digestParam = "digest"
)

// The ops of a skill-change proposal.
const (
	opAdd     = "add"
	opChange  = "change"
	opRemove  = "remove"
	opRestore = "restore"
	opKeep    = "keep"
	opOff     = "off"
	opOn      = "on"
)

// FilePrefix starts the field of each file a plan shows before and after.
const FilePrefix = "file:"

func (c changeAction) Info() actions.Info {
	return actions.Info{
		ID:      actions.SkillChange,
		Summary: "Add, change, remove, restore, keep, or turn off or on one of your skills; target is the skill's folder in your home",
		Params: []actions.Param{
			{Name: opParam, Doc: "add, change, remove, restore (to a version), keep (confirm as it is), off or on"},
			{Name: filesParam, Doc: "For add and change: a JSON object, as a string, of each file's path in the skill's folder to its text; add needs SKILL.md"},
			{Name: removeParam, Doc: "For change: a JSON array, as a string, of the paths of files to delete"},
			{Name: versionParam, Doc: "For restore: the version to go back to, from GET /api/skills/detail"},
		},
		Hidden: true,
	}
}

// step is a proposal read against the skill as it is now: its files before
// and after, by path, and its name.
type step struct {
	op      string
	exists  bool
	before  folder
	after   map[string][]byte
	version int64
	name    string
	off     bool
}

// read reads proposal p of owner's skill against the folder as it is now.
func (a *API) step(ctx context.Context, owner string, p actions.Proposal) (step, error) {
	if err := a.on(); err != nil {
		return step{}, err
	}
	if _, ok := skillFolder(p.Target); !ok {
		return step{}, problem.FieldError("proposal.target", reasons.MsgSkillPath)
	}
	st := step{op: p.Params[opParam], name: path.Base(p.Target)}
	if !slices.Contains([]string{opAdd, opChange, opRemove, opRestore, opKeep, opOff, opOn}, st.op) {
		return step{}, problem.FieldError("proposal.params.op", reasons.MsgSkillOp)
	}
	off, err := a.DB.Skills().Off(ctx, owner)
	if err != nil {
		return step{}, err
	}
	st.off = slices.Contains(off, p.Target)
	if st.op == opOff || st.op == opOn {
		return st, nil
	}
	f, err := readFolder(ctx, a.Homes, owner, p.Target)
	switch {
	case errors.Is(err, errTooLarge):
		return step{}, problem.FieldError("proposal.target", reasons.MsgSkillTooLarge, tooLarge)
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return step{}, unreadable(owner, err)
	default:
		st.exists, st.before = true, f
		st.name, _, _ = front(p.Target, f.Files["SKILL.md"])
	}
	if !st.exists && st.op != opAdd && st.op != opRestore {
		return step{}, notFound()
	}
	switch st.op {
	case opAdd:
		if st.exists {
			return step{}, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgSkillExists))
		}
		if _, err := fs.Stat(files.HomeFS(ctx, a.Homes, owner, ""), p.Target); err == nil {
			return step{}, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgSkillExists))
		}
		if st.after, err = filesOf(p.Params[filesParam]); err != nil {
			return step{}, err
		}
	case opChange:
		written, err := filesOf(p.Params[filesParam])
		if err != nil {
			return step{}, err
		}
		gone, err := pathsOf(p.Params[removeParam])
		if err != nil {
			return step{}, err
		}
		st.after = maps.Clone(st.before.Files)
		maps.Copy(st.after, written)
		for _, g := range gone {
			delete(st.after, g)
		}
		if digest(st.after) == st.before.Digest {
			return step{}, problem.FieldError("proposal.params.files", reasons.MsgSkillNoChange)
		}
	case opRestore:
		st.version, err = strconv.ParseInt(p.Params[versionParam], 10, 64)
		if err != nil {
			return step{}, problem.FieldError("proposal.params.version", reasons.MsgSkillVersionNotFound)
		}
		v, err := a.DB.Skills().Version(ctx, owner, p.Target, st.version)
		if errors.Is(err, store.ErrNotFound) {
			return step{}, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgSkillVersionNotFound))
		}
		if err != nil {
			return step{}, err
		}
		st.after = v.Files
	case opKeep:
		st.after = st.before.Files
	}
	if st.op == opAdd || st.op == opChange {
		if err := check(st.after); err != nil {
			return step{}, err
		}
	}
	if st.after != nil {
		if name, _, bad := front(p.Target, st.after["SKILL.md"]); bad == "" {
			st.name = name
		}
	}
	return st, nil
}

// filesOf is the files param: a JSON object of each path to its text.
func filesOf(param string) (map[string][]byte, error) {
	var m map[string]string
	if err := json.Unmarshal([]byte(param), &m); err != nil || len(m) == 0 {
		return nil, problem.FieldError("proposal.params.files", reasons.MsgSkillFiles, "give files as a JSON object of each path to its text")
	}
	out := make(map[string][]byte, len(m))
	for p, text := range m {
		if !filePath(p) {
			return nil, problem.FieldError("proposal.params.files", reasons.MsgSkillFiles, fmt.Sprintf("%q is not a path inside the skill's folder", p))
		}
		out[p] = []byte(text)
	}
	return out, nil
}

// pathsOf is the remove param: a JSON array of paths; none when empty.
func pathsOf(param string) ([]string, error) {
	if param == "" {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal([]byte(param), &out); err != nil {
		return nil, problem.FieldError("proposal.params.remove", reasons.MsgSkillFiles, "give remove as a JSON array of paths")
	}
	for _, p := range out {
		if !filePath(p) {
			return nil, problem.FieldError("proposal.params.remove", reasons.MsgSkillFiles, fmt.Sprintf("%q is not a path inside the skill's folder", p))
		}
	}
	return out, nil
}

// filePath reports whether p is a clean path inside a skill's folder, at
// most maxFileDepth folders deep.
func filePath(p string) bool {
	clean, err := files.CleanPath(p)
	return err == nil && clean == p && p != "" && len(p) <= 1024 && !strings.HasPrefix(p, "/") &&
		!slices.Contains(strings.Split(p, "/"), "..") && strings.Count(p, "/") < maxFileDepth
}

// check refuses files a skill folder may not hold: more than Knowledge
// reads, or a SKILL.md that is missing or does not read.
func check(fileset map[string][]byte) error {
	var total int
	for _, b := range fileset {
		total += len(b)
	}
	text, ok := fileset["SKILL.md"]
	switch {
	case len(fileset) > MaxFiles || total > MaxBytes || len(text) > MaxText:
		return problem.FieldError("proposal.params.files", reasons.MsgSkillTooLarge, tooLarge)
	case !ok:
		return problem.FieldError("proposal.params.files", reasons.MsgSkillFiles, "a skill needs SKILL.md")
	}
	if _, err := skillmd.Parse(text); err != nil {
		return problem.FieldError("proposal.params.files", reasons.MsgSkillUnreadable, err.Error())
	}
	return nil
}

// Plan reads the skill as the person who proposes it, changing nothing.
// The plan shows every file it changes before and after, and pins the
// folder's digest.
func (c changeAction) Plan(ctx context.Context, p actions.Proposal) (actions.Planned, error) {
	owner := authn.User(ctx).ID
	st, err := c.a.step(ctx, owner, p)
	if err != nil {
		return actions.Planned{}, err
	}
	pinned := p
	pinned.Owner = owner
	pinned.Params = maps.Clone(p.Params)
	pinned.Params[digestParam] = ""
	if st.exists {
		pinned.Params[digestParam] = st.before.Digest
	}
	return actions.Planned{Proposal: pinned, TargetName: st.name, Summary: st.summary(), Changes: st.changes(p.Target)}, nil
}

func (st step) summary() string {
	switch st.op {
	case opAdd:
		return reasons.Msg(reasons.MsgActionSkillAdd, st.name)
	case opChange:
		return reasons.Msg(reasons.MsgActionSkillChange, st.name)
	case opRemove:
		return reasons.Msg(reasons.MsgActionSkillRemove, st.name)
	case opRestore:
		return reasons.Msg(reasons.MsgActionSkillRestore, st.version, st.name)
	case opKeep:
		return reasons.Msg(reasons.MsgActionSkillKeep, st.name)
	case opOff:
		return reasons.Msg(reasons.MsgActionSkillOff, st.name)
	}
	return reasons.Msg(reasons.MsgActionSkillOn, st.name)
}

// changes are what the plan shows: the skill's folder, whether it is on,
// and each file that differs, before and after; for keep, every file as
// it is.
func (st step) changes(target string) []actions.Change {
	yes := map[bool]string{true: "yes", false: "no"}
	switch st.op {
	case opOff, opOn:
		return []actions.Change{{Field: "skill", From: target, To: target}, {Field: "on", From: yes[!st.off], To: yes[st.op == opOn]}}
	}
	out := []actions.Change{{Field: "skill", To: target}}
	if st.exists {
		out[0].From = target
	}
	if st.op == opRemove {
		out[0].To = ""
	}
	if st.op == opKeep {
		out = append(out, actions.Change{Field: "confirmed", From: "no", To: "yes"})
	}
	after := st.after
	if st.op == opRemove {
		after = nil
	}
	all := slices.Sorted(maps.Keys(st.before.Files))
	for p := range after {
		if _, ok := st.before.Files[p]; !ok {
			all = append(all, p)
		}
	}
	slices.Sort(all)
	for _, p := range all {
		b, bok := st.before.Files[p]
		n, nok := after[p]
		if bok == nok && bytes.Equal(b, n) && st.op != opKeep {
			continue
		}
		out = append(out, actions.Change{Field: FilePrefix + p, From: shown(b, bok), To: shown(n, nok)})
	}
	return out
}

// shown is a file's content as a plan shows it: its text, or its size when
// it is not text; empty when there is no such file.
func shown(b []byte, ok bool) string {
	switch {
	case !ok:
		return ""
	case !utf8.Valid(b):
		return fmt.Sprintf("(%d bytes, not text)", len(b))
	}
	return string(b)
}

// Apply makes the approved plan in the person's browser session, from the
// skill as it is now: only when its folder is as the plan showed it.
func (c changeAction) Apply(ctx context.Context, p actions.Proposal) error {
	a := c.a
	if err := authn.NoTokens(ctx); err != nil {
		return err
	}
	owner, actor := authn.User(ctx).ID, authn.Actor(ctx)
	st, err := a.step(ctx, owner, p)
	if err != nil {
		return err
	}
	if st.op != opOff && st.op != opOn {
		now := ""
		if st.exists {
			now = st.before.Digest
		}
		if now != p.Params[digestParam] {
			return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgSkillChangedSince))
		}
	}
	switch st.op {
	case opAdd:
		_, err = a.write(ctx, actor, owner, p.Target, store.SkillAdd, st.after, false)
	case opChange:
		_, err = a.write(ctx, actor, owner, p.Target, store.SkillChange, st.after, true)
	case opRestore:
		_, err = a.write(ctx, actor, owner, p.Target, store.SkillRestore, st.after, true)
	case opRemove:
		_, err = a.remove(ctx, actor, owner, p.Target)
	case opKeep:
		_, err = a.DB.Skills().AddVersion(ctx, actor, store.SkillVersion{Owner: owner, Path: p.Target, Kind: store.SkillKeep, Digest: st.before.Digest, Files: st.before.Files})
	default:
		err = a.DB.Skills().SetOff(ctx, actor, owner, p.Target, st.op == opOff)
	}
	return err
}

// PlanAudit names the skill a plan changes in the audit log.
func (c changeAction) PlanAudit(p actions.Proposal) plans.Audit {
	return plans.Audit{Kind: "skill", Name: p.Target, Owner: p.Owner}
}
