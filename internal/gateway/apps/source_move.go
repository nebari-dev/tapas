package apps

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/envvars"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/templates"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

type moveSourceInput struct {
	Name  string `path:"name" maxLength:"63"`
	Owner string `query:"owner" maxLength:"253" doc:"Identity name of the app's owner; default the caller"`
	Body  struct {
		URL         string  `json:"url" maxLength:"2048" doc:"https address of the repository the app's folder was pushed to, such as https://github.com/example-org/report"`
		Ref         string  `json:"ref,omitempty" maxLength:"255" doc:"Branch, tag or commit; empty means the repository's default branch"`
		Path        string  `json:"path,omitempty" maxLength:"1024" doc:"Folder inside the repository; empty means its root"`
		File        *string `json:"file,omitempty" maxLength:"1024" doc:"The file the template opens, relative to path; absent keeps the name of the file the app opens now"`
		TokenSecret string  `json:"tokenSecret,omitempty" maxLength:"100" doc:"The name of one of your secrets that holds the access token of a private repository"`
	}
}

func (s *Workspaces) registerMoveSource(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "setWorkspaceSource", Method: http.MethodPut, Path: "/api/workspaces/{name}/source",
		Summary: "Run an app from a repository instead of the home folder (the app restarts)",
		Description: "Push the app's folder to the repository first: from then on the app runs from a clone of it, " +
			"which other people can change on branches. An app that already runs from a repository answers 409.",
		Tags:   []string{"workspaces"},
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
	}, s.moveSource)
}

// moveSource gives an app that runs from the home folder a repository, the
// way a create from a repository would have: the same checks of the
// template, the address and the file, and the token from one of the
// owner's secrets.
func (s *Workspaces) moveSource(ctx context.Context, in *moveSourceInput) (*workspaceOutput, error) {
	app, err := s.authorizedEdit(ctx, &nameInput{Name: in.Name, Owner: in.Owner}, authz.ActManageApp)
	if err != nil {
		return nil, err
	}
	if app.Source != nil {
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAlreadyFromRepo))
	}
	t, err := s.db.Templates().Get(ctx, app.Template)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, problem.FieldError("template", reasons.MsgTemplateUnavailable)
	case err != nil:
		return nil, problem.Internal("read template", err)
	}
	b := in.Body
	src := (&SourceBody{URL: b.URL, Ref: b.Ref, Path: b.Path}).model()
	if err := checkRepoFit(&t, src); err != nil {
		return nil, err
	}
	file := path.Base(app.File)
	if app.File == "" {
		file = ""
	}
	if b.File != nil {
		file = strings.TrimSpace(*b.File)
	}
	file, ok := templates.CleanFile(file)
	if !ok {
		return nil, problem.FieldError("file", reasons.MsgSourcePathInvalid)
	}
	if !(file == "" && t.Spec.Build != nil) && !templates.OpensFile(file, t.Spec.FileExtensions) {
		return nil, problem.FieldError("file", reasons.MsgFileWrongType, strings.Join(t.Spec.FileExtensions, ", "))
	}
	u := authn.User(ctx)
	// What the app runs is its owner's to change: never a platform admin's,
	// never an app's token but a coding agent's on its own app that holds
	// no credentials.
	if err := envvars.MayChangeCode(ctx, u, s.rolesOf(u), authz.Object{App: app}); err != nil {
		return nil, err
	}
	if b.TokenSecret != "" {
		if _, err := checkGitTokenSecret(ctx, s.db, u, s.rolesOf(u), app, b.TokenSecret, "tokenSecret"); err != nil {
			return nil, err
		}
	}
	saved, err := s.updateApp(ctx, app, func(a *model.App) { a.Source, a.File = src, file })
	if err != nil {
		return nil, err
	}
	if b.TokenSecret != "" {
		if err := s.db.Secrets().SetGitToken(ctx, authn.Actor(ctx), *saved, b.TokenSecret); err != nil {
			return nil, envvars.SaveError(err, errNotFound, errNotFound)
		}
	}
	return s.output(ctx, saved)
}
