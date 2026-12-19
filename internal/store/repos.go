package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// MaxRepoBytes is the most an app's repository holds, its objects' content
// together.
const MaxRepoBytes = 200 << 20

// ErrRepoTooLarge is a save that would take a repository over its limit.
var ErrRepoTooLarge = errors.New("store: the repository would be too large")

// tableAppRepos is the Change.Table a repository's save announces, with the
// app's id.
const tableAppRepos = "app_repos"

// RepoObject is one Git object of an app's repository: its hash, its type
// (go-git's plumbing.ObjectType) and its content.
type RepoObject struct {
	Hash string
	Type int8
	Data []byte
}

// RefUpdate moves a branch (a full ref name) from Old to New; an empty Old is
// a new branch, an empty New one removed.
type RefUpdate struct {
	Name, Old, New string
}

// Repos are the Git repositories Tapas keeps for apps people edit together
// (app_repo_objects, app_repo_refs), the tokens their pods clone them with
// (app_repo_tokens) and their history (app_versions).
type Repos struct{ s *Store }

// Repos returns the app repositories.
func (s *Store) Repos() *Repos { return &Repos{s} }

// Load is the app's repository: every object and its branches.
func (r *Repos) Load(ctx context.Context, appID string) ([]RepoObject, map[string]string, error) {
	rows, err := r.s.q.ListRepoObjects(ctx, appID)
	if err != nil {
		return nil, nil, err
	}
	objs := make([]RepoObject, len(rows))
	for i, row := range rows {
		objs[i] = RepoObject{Hash: row.Hash, Type: int8(row.Type), Data: row.Data}
	}
	refRows, err := r.s.q.ListRepoRefs(ctx, appID)
	if err != nil {
		return nil, nil, err
	}
	refs := map[string]string{}
	for _, row := range refRows {
		refs[row.Name] = row.Hash
	}
	return objs, refs, nil
}

// Save adds objects to the app's repository and moves branches, in one
// transaction: a branch moves only from the value in its update (else
// ErrConflict, and nothing is saved), and the repository stays within
// MaxRepoBytes (else ErrRepoTooLarge). version, when set, records a version
// of the live app in its history. It is audited as app.repo.update with the
// branches moved, and announced. A missing or deleted app is ErrNotFound.
func (r *Repos) Save(ctx context.Context, actor model.Actor, appID string, objects []RepoObject, refs []RefUpdate, version *model.AppVersion) error {
	return r.SaveWithin(ctx, actor, appID, objects, refs, version, MaxRepoBytes)
}

// SaveWithin is Save with the size limit given.
func (r *Repos) SaveWithin(ctx context.Context, actor model.Actor, appID string, objects []RepoObject, refs []RefUpdate, version *model.AppVersion, limit int64) error {
	return r.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		app, err := liveApp(ctx, q, appID)
		if err != nil {
			return effect{}, err
		}
		// One save of an app's repository at a time (on Postgres; SQLite
		// writes one at a time anyway), so a new draft's number is free.
		if n, err := q.LockLiveApp(ctx, appID); err != nil || n == 0 {
			if err == nil {
				err = ErrNotFound
			}
			return effect{}, err
		}
		for _, o := range objects {
			if err := q.InsertRepoObject(ctx, sqlcgen.InsertRepoObjectParams{AppID: appID, Hash: o.Hash, Type: int32(o.Type), Data: o.Data}); err != nil {
				return effect{}, err
			}
		}
		if size, err := q.RepoSize(ctx, appID); err != nil {
			return effect{}, err
		} else if size > limit {
			return effect{}, ErrRepoTooLarge
		}
		moved := make([]map[string]string, 0, len(refs))
		for _, u := range refs {
			var n int64
			switch {
			case u.Old == "":
				n, err = q.InsertRepoRef(ctx, sqlcgen.InsertRepoRefParams{AppID: appID, Name: u.Name, Hash: u.New})
			case u.New == "":
				n, err = q.DeleteRepoRef(ctx, sqlcgen.DeleteRepoRefParams{AppID: appID, Name: u.Name, Hash: u.Old})
			default:
				n, err = q.MoveRepoRef(ctx, sqlcgen.MoveRepoRefParams{Hash: u.New, AppID: appID, Name: u.Name, Hash_2: u.Old})
			}
			if err != nil {
				return effect{}, err
			}
			if n == 0 {
				return effect{}, ErrConflict
			}
			if err := noteDraft(ctx, q, appID, u); err != nil {
				return effect{}, err
			}
			moved = append(moved, map[string]string{"ref": u.Name, "old": u.Old, "new": u.New})
		}
		detail := map[string]any{"refs": moved}
		if v := version; v != nil {
			if err := q.InsertAppVersion(ctx, sqlcgen.InsertAppVersionParams{
				ID: newID(), AppID: appID, CommitHash: v.Commit, Kind: v.Kind, ByPerson: v.By, Author: v.Author,
				Draft: v.Draft, Title: v.Title, RestoredFrom: v.RestoredFrom, CreatedAt: dbtime.From(now()),
			}); err != nil {
				return effect{}, err
			}
			detail["version"] = map[string]string{"commit": v.Commit, "kind": v.Kind, "author": v.Author, "draft": v.Draft}
		}
		eff := appKind.effect("app.repo.update", app, Change{Table: tableAppRepos, ID: appID})
		eff.audit.detail = detail
		return eff, nil
	})
}

// Versions are the app's history, newest first, at most limit.
func (r *Repos) Versions(ctx context.Context, appID string, limit int) ([]model.AppVersion, error) {
	rows, err := r.s.q.ListAppVersions(ctx, sqlcgen.ListAppVersionsParams{AppID: appID, Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]model.AppVersion, len(rows))
	for i, v := range rows {
		out[i] = model.AppVersion{
			ID: v.ID, AppID: v.AppID, Commit: v.CommitHash, Kind: v.Kind, By: v.ByPerson, Author: v.Author,
			Draft: v.Draft, Title: v.Title, RestoredFrom: v.RestoredFrom, At: v.CreatedAt.Time(),
		}
	}
	return out, nil
}

// NewCloneToken makes the app a new clone token, replacing any earlier one
// (which stops working at once), and returns it with its generation. Only
// its hash is stored. The controller's own write: not audited, not
// announced.
func (r *Repos) NewCloneToken(ctx context.Context, appID string) (string, int64, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", 0, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	gen, err := r.s.q.UpsertRepoToken(ctx, sqlcgen.UpsertRepoTokenParams{AppID: appID, TokenHash: tokenHash(token)})
	return token, gen, err
}

// CloneTokenGeneration is the generation of the app's clone token; 0 when
// it has none.
func (r *Repos) CloneTokenGeneration(ctx context.Context, appID string) (int64, error) {
	row, err := r.s.q.GetRepoToken(ctx, appID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return row.Generation, err
}

// CloneTokenValid reports whether token is the app's clone token.
func (r *Repos) CloneTokenValid(ctx context.Context, appID, token string) (bool, error) {
	row, err := r.s.q.GetRepoToken(ctx, appID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare([]byte(row.TokenHash), []byte(tokenHash(token))) == 1, nil
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// noteDraft keeps app_drafts in step with a branch update: a draft branch
// made gets its number (the one it had, when it comes back), one removed is
// marked gone.
func noteDraft(ctx context.Context, q *sqlcgen.Queries, appID string, u RefUpdate) error {
	author, _, ok := model.ParseDraftRef(u.Name)
	switch {
	case !ok:
		return nil
	case u.New == "":
		return q.MarkDraftGone(ctx, sqlcgen.MarkDraftGoneParams{AppID: appID, Ref: u.Name})
	case u.Old == "":
		next, err := q.NextDraftNumber(ctx, appID)
		if err != nil {
			return err
		}
		return q.UpsertDraft(ctx, sqlcgen.UpsertDraftParams{AppID: appID, Ref: u.Name, Author: author, Number: next})
	}
	return nil
}

// Drafts are the app's drafts that exist now, by number.
func (r *Repos) Drafts(ctx context.Context, appID string) ([]model.Draft, error) {
	rows, err := r.s.q.ListDrafts(ctx, appID)
	if err != nil {
		return nil, err
	}
	out := make([]model.Draft, 0, len(rows))
	for _, row := range rows {
		_, name, _ := model.ParseDraftRef(row.Ref)
		out = append(out, model.Draft{Ref: row.Ref, Author: row.Author, Name: name, Head: row.Hash, Number: int32(row.Number)})
	}
	return out, nil
}

// Drop removes objects of the app's repository that no branch reaches any
// more (a removed draft's), so they never count against its limit. The
// caller reads them from a repository it saved first; dropping is the
// gateway's own housekeeping, not audited.
func (r *Repos) Drop(ctx context.Context, appID string, hashes []string) error {
	return r.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		for _, h := range hashes {
			if err := q.DeleteRepoObject(ctx, sqlcgen.DeleteRepoObjectParams{AppID: appID, Hash: h}); err != nil {
				return err
			}
		}
		return nil
	})
}
