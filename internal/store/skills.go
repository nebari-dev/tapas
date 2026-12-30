package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// The kinds of a skill version: how the folder came to be as it is kept.
const (
	// SkillKeep is a folder the person kept as Tapas found it.
	SkillKeep = "keep"
	// SkillAdd and SkillChange are a folder an approved change wrote.
	SkillAdd    = "add"
	SkillChange = "change"
	// SkillRemove is a folder removed; the version keeps what it held.
	SkillRemove = "remove"
	// SkillRestore is a folder put back from an earlier version.
	SkillRestore = "restore"
)

// MaxSkillVersions is how many versions of one skill are kept: the newest.
const MaxSkillVersions = 20

// SkillVersion is one row of skill_versions: a skill's folder (Path, in
// Owner's home) as the person confirmed it. Files maps each file's path in
// the folder to its content, and Runnable is the paths of those its owner
// could run, sorted; both nil in History and Latest.
type SkillVersion struct {
	Owner, Path  string
	Version      int64
	Kind, Digest string
	Files        map[string][]byte
	Runnable     []string
	CreatedAt    time.Time
}

// Skills is the skill_off and skill_versions tables.
type Skills struct{ s *Store }

// Skills returns the skills tables.
func (s *Store) Skills() *Skills { return &Skills{s} }

const skillKind = "skill"

// Off is the folders of owner's skills that are off, sorted.
func (k *Skills) Off(ctx context.Context, owner string) ([]string, error) {
	return k.s.q.ListSkillOff(ctx, owner)
}

// SetOff turns owner's skill at path off or on. It is audited as skill.off
// or skill.on when it changed something.
func (k *Skills) SetOff(ctx context.Context, actor model.Actor, owner, path string, off bool) error {
	return k.s.mutatePerson(ctx, actor, owner, func(q *sqlcgen.Queries) (effect, error) {
		was, err := q.ListSkillOff(ctx, owner)
		if err != nil {
			return effect{}, err
		}
		isOff := false
		for _, p := range was {
			isOff = isOff || p == path
		}
		if isOff == off {
			return effect{}, nil
		}
		action := "skill.on"
		if off {
			action = "skill.off"
			err = q.InsertSkillOff(ctx, sqlcgen.InsertSkillOffParams{Owner: owner, Path: path, UpdatedAt: dbtime.From(now())})
		} else {
			_, err = q.DeleteSkillOff(ctx, sqlcgen.DeleteSkillOffParams{Owner: owner, Path: path})
		}
		if err != nil {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: action, kind: skillKind, name: path, owner: owner}}, nil
	})
}

// AddVersion stores v as the next version of its skill and drops the
// versions past MaxSkillVersions, under the owner's write lock. It is
// audited as skill.<kind>, with the version and digest and not the files.
func (k *Skills) AddVersion(ctx context.Context, actor model.Actor, v SkillVersion) (SkillVersion, error) {
	files := v.Files
	if files == nil {
		files = map[string][]byte{}
	}
	raw, err := json.Marshal(files)
	if err != nil {
		return SkillVersion{}, err
	}
	runnable, err := json.Marshal(append([]string{}, v.Runnable...))
	if err != nil {
		return SkillVersion{}, err
	}
	err = k.s.mutatePerson(ctx, actor, v.Owner, func(q *sqlcgen.Queries) (effect, error) {
		last, err := q.MaxSkillVersion(ctx, sqlcgen.MaxSkillVersionParams{Owner: v.Owner, Path: v.Path})
		if err != nil {
			return effect{}, err
		}
		v.Version, v.CreatedAt = last+1, now()
		err = q.InsertSkillVersion(ctx, sqlcgen.InsertSkillVersionParams{
			Owner: v.Owner, Path: v.Path, Version: v.Version, Kind: v.Kind, Digest: v.Digest, Files: string(raw), Runnable: string(runnable), CreatedAt: dbtime.From(v.CreatedAt),
		})
		if err != nil {
			return effect{}, err
		}
		if v.Version > MaxSkillVersions {
			if err := q.PruneSkillVersions(ctx, sqlcgen.PruneSkillVersionsParams{Owner: v.Owner, Path: v.Path, Version: v.Version - MaxSkillVersions}); err != nil {
				return effect{}, err
			}
		}
		return effect{audit: &auditRow{action: "skill." + v.Kind, kind: skillKind, name: v.Path, owner: v.Owner,
			detail: map[string]any{"version": v.Version, "digest": v.Digest, "files": len(files)}}}, nil
	})
	return v, err
}

// Version is owner's version of the skill at path, with its files;
// ErrNotFound when there is none.
func (k *Skills) Version(ctx context.Context, owner, path string, version int64) (SkillVersion, error) {
	r, err := k.s.q.GetSkillVersion(ctx, sqlcgen.GetSkillVersionParams{Owner: owner, Path: path, Version: version})
	if errors.Is(err, sql.ErrNoRows) {
		return SkillVersion{}, ErrNotFound
	}
	if err != nil {
		return SkillVersion{}, err
	}
	v := SkillVersion{Owner: r.Owner, Path: r.Path, Version: r.Version, Kind: r.Kind, Digest: r.Digest, CreatedAt: r.CreatedAt.Time()}
	if err := json.Unmarshal([]byte(r.Files), &v.Files); err != nil {
		return SkillVersion{}, err
	}
	if err := json.Unmarshal([]byte(r.Runnable), &v.Runnable); err != nil {
		return SkillVersion{}, err
	}
	return v, nil
}

// History is owner's versions of the skill at path, newest first, without
// their files.
func (k *Skills) History(ctx context.Context, owner, path string) ([]SkillVersion, error) {
	rows, err := k.s.q.ListSkillHistory(ctx, sqlcgen.ListSkillHistoryParams{Owner: owner, Path: path})
	if err != nil {
		return nil, err
	}
	out := make([]SkillVersion, 0, len(rows))
	for _, r := range rows {
		out = append(out, SkillVersion{Owner: r.Owner, Path: r.Path, Version: r.Version, Kind: r.Kind, Digest: r.Digest, CreatedAt: r.CreatedAt.Time()})
	}
	return out, nil
}

// Latest is the newest version of each of owner's skills, by path, without
// their files.
func (k *Skills) Latest(ctx context.Context, owner string) (map[string]SkillVersion, error) {
	rows, err := k.s.q.ListLatestSkillVersions(ctx, owner)
	if err != nil {
		return nil, err
	}
	out := make(map[string]SkillVersion, len(rows))
	for _, r := range rows {
		out[r.Path] = SkillVersion{Owner: r.Owner, Path: r.Path, Version: r.Version, Kind: r.Kind, Digest: r.Digest, CreatedAt: r.CreatedAt.Time()}
	}
	return out, nil
}
