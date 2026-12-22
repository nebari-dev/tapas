package apps

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-git/go-git/v5/plumbing"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/envvars"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/storage"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/repo"
	"github.com/nebari-dev/javo/internal/store"
)

// firstVersion is the message of the version made from the home folder.
const firstVersion = "First version"

// homeWait is how long making an app editable waits for its owner's home
// to open, as a home listing does (storage.HomeStartWait).
var homeWait = storage.HomeStartWait

// loadRepo is the app's repository as Tapas keeps it.
func loadRepo(ctx context.Context, db *store.Store, appID string) (*repo.Repo, error) {
	stored, refs, err := db.Repos().Load(ctx, appID)
	if err != nil {
		return nil, err
	}
	objs := make([]repo.Object, len(stored))
	for i, o := range stored {
		objs[i] = repo.Object{Hash: o.Hash, Type: plumbing.ObjectType(o.Type), Data: o.Data}
	}
	return repo.Load(objs, refs)
}

// saveRepo saves what changed in r since it was loaded, recording version
// when set (store.Repos.Save).
func saveRepo(ctx context.Context, db *store.Store, actor model.Actor, appID string, r *repo.Repo, version *model.AppVersion) error {
	objs, refs := r.Changes()
	stored := make([]store.RepoObject, len(objs))
	for i, o := range objs {
		stored[i] = store.RepoObject{Hash: o.Hash, Type: int8(o.Type), Data: o.Data}
	}
	updates := make([]store.RefUpdate, len(refs))
	for i, u := range refs {
		updates[i] = store.RefUpdate{Name: u.Name, Old: u.Old, New: u.New}
	}
	if err := db.Repos().Save(ctx, actor, appID, stored, updates, version); err != nil {
		return err
	}
	// What only a removed draft reached goes; a failure leaves it for later.
	if drop := r.Unreachable(); len(drop) > 0 {
		if err := db.Repos().Drop(ctx, appID, drop); err != nil {
			slog.Warn("drop unreachable repository objects", "app", appID, "err", err)
		}
	}
	return nil
}

func (s *Workspaces) registerEditing(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "makeWorkspaceEditable", Method: http.MethodPost, Path: "/api/workspaces/{name}/editing",
		Summary: "Keep an app's files in Tapas, so people can edit it together (the app restarts)",
		Description: "Copies the folder that holds the app's file from your home into a repository Tapas keeps, as the " +
			"app's first version; from then on the app runs from it, and the home folder is no longer read. " +
			"The owner only, in the browser or with a personal token.",
		Tags: []string{"editing"},
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict,
			http.StatusUnprocessableEntity, http.StatusServiceUnavailable},
	}, s.makeEditable)
}

// makeEditable imports the app's folder from its owner's home as the first
// version on the live branch, then points the app at it.
func (s *Workspaces) makeEditable(ctx context.Context, in *nameInput) (*workspaceOutput, error) {
	if err := refuseAppTokens(ctx); err != nil {
		return nil, err
	}
	app, err := s.authorizedEdit(ctx, in, authz.ActManageApp)
	if err != nil {
		return nil, err
	}
	u := authn.User(ctx)
	if err := envvars.MayChangeCode(ctx, u, s.rolesOf(u), authz.Object{App: app}); err != nil {
		return nil, err
	}
	if !s.cfg.Editing {
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgEditingOff))
	}
	switch {
	case app.Source != nil && app.Source.Managed:
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAlreadyEditable))
	case app.Source != nil:
		return nil, problem.FieldError("source", reasons.MsgEditingOutsideCode)
	}
	folder := path.Dir(app.File)
	if app.File == "" || folder == "." || folder == "/" {
		return nil, problem.FieldError("file", reasons.MsgEditingNeedsFolder)
	}
	t, err := s.db.Templates().Get(ctx, app.Template)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, problem.FieldError("template", reasons.MsgTemplateUnavailable)
	case err != nil:
		return nil, problem.Internal("read template", err)
	}
	managed := &model.Source{Managed: true}
	if err := checkRepoFit(&t, managed); err != nil {
		return nil, err
	}
	// Kept code may come to hold what editors write: the app must be one
	// that can run it (a template that may be shared, no API, model or Nebi
	// access as the owner), rather than lose what it had.
	if code := editableRefusal(app, &t); code != "" {
		return nil, problem.FieldError("source", code)
	}
	if s.homes == nil {
		return nil, problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgEditingNoHomeAccess))
	}
	r, err := loadRepo(ctx, s.db, app.ID)
	if err != nil {
		return nil, problem.Internal("read the repository", err)
	}
	// A first try that saved the repository but not the app has its
	// version already.
	if _, err := r.Head(repo.Live); errors.Is(err, repo.ErrNoBranch) {
		hctx := files.WithNamespace(ctx, app.Namespace)
		if err := s.homeOpen(hctx, app.Owner, folder); err != nil {
			return nil, err
		}
		by := repo.Signature{Person: u.ID, Name: displayNameOf(u), When: s.now()}
		commit, err := r.Import(files.HomeFS(hctx, s.homes, app.Owner, folder), by, firstVersion)
		switch {
		case errors.Is(err, repo.ErrTooLarge), errors.Is(err, files.ErrFolderTooLarge):
			return nil, problem.FieldError("file", reasons.MsgEditingTooLarge)
		case errors.Is(err, repo.ErrEmpty):
			return nil, problem.FieldError("file", reasons.MsgEditingEmpty)
		case errors.Is(err, files.ErrHomeStarting):
			return nil, homeStillStarting()
		case err != nil:
			slog.Warn("make editable: read the home", "app", app.ID, "err", err)
			return nil, problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgEditingNoHomeAccess))
		}
		version := &model.AppVersion{Commit: commit, Kind: model.VersionImport, By: u.ID, Title: firstVersion}
		switch err := saveRepo(ctx, s.db, authn.Actor(ctx), app.ID, r, version); {
		case errors.Is(err, store.ErrRepoTooLarge):
			return nil, problem.FieldError("file", reasons.MsgEditingTooLarge)
		case errors.Is(err, store.ErrConflict):
			return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAppChanged))
		case err != nil:
			return nil, problem.Internal("save the repository", err)
		}
	}
	// A sample was copied into the folder now kept: the pod never copies
	// it out of the home again.
	saved, err := s.updateApp(ctx, app, func(a *model.App) { a.Source, a.File, a.Sample = managed, path.Base(app.File), false })
	if err != nil {
		return nil, err
	}
	return s.output(ctx, saved)
}

// homeOpen waits, for at most homeWait, until owner's home answers for
// folder: asking starts its file pod when none runs, so an app made
// editable soon after it started does not fail on a home that is still
// opening. Any answer but "starting" is left to the copy that follows.
func (s *Workspaces) homeOpen(ctx context.Context, owner, folder string) error {
	deadline := time.After(homeWait)
	for {
		if _, err := s.homes.List(ctx, owner, folder); !errors.Is(err, files.ErrHomeStarting) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return homeStillStarting()
		case <-time.After(storage.HomeStartRetry):
		}
	}
}

// homeStillStarting is the answer when the owner's home did not open in time.
func homeStillStarting() error {
	return problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgEditingHomeStarting)).WithHeader("Retry-After", "30")
}

// displayNameOf is the name a commit shows for p.
func displayNameOf(p authz.Principal) string {
	for _, n := range []string{p.DisplayName, p.Username, p.ID} {
		if n != "" {
			return n
		}
	}
	return ""
}

// RepoClone serves the repositories Tapas keeps to the clone steps of app
// pods, read only, at /api/repos/<app id>.git/: a request must carry the
// app's clone token (store.Repos.NewCloneToken) as its Basic password. It
// sits beside the API, outside its sign-in: the token is the only key.
func RepoClone(db *store.Store) http.Handler {
	return repo.UploadOnly(func(r *http.Request) (*repo.Repo, error) {
		rest := strings.TrimPrefix(r.URL.Path, RepoClonePath)
		id, _, ok := strings.Cut(rest, ".git/")
		if !ok || id == "" || strings.Contains(id, "/") {
			return nil, &repo.HTTPError{Status: http.StatusNotFound, Text: "no such repository"}
		}
		_, token, hasAuth := r.BasicAuth()
		if !hasAuth || token == "" {
			return nil, &repo.HTTPError{Status: http.StatusUnauthorized, Text: "a clone token is needed"}
		}
		valid, err := db.Repos().CloneTokenValid(r.Context(), id, token)
		if err != nil {
			return nil, err
		}
		if !valid {
			return nil, &repo.HTTPError{Status: http.StatusUnauthorized, Text: "a clone token is needed"}
		}
		// A deleted app's pods clone nothing more.
		if app, err := db.Apps().Get(r.Context(), id); err != nil || !app.DeletedAt.IsZero() {
			return nil, &repo.HTTPError{Status: http.StatusNotFound, Text: "no such repository"}
		}
		return loadRepo(r.Context(), db, id)
	})
}

// RepoClonePath is where RepoClone is mounted.
const RepoClonePath = "/api/repos/"
