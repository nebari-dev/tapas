package apps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// maxListedChanges is how many of an app's newest changes the list shows.
const maxListedChanges = 100

// ChangeView is one change to an app's code and what became of it.
type ChangeView struct {
	ID     string `json:"id"`
	Author Owner  `json:"author" doc:"Who proposed it"`
	Branch string `json:"branch"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	State  string `json:"state" enum:"Requested,Open,Failed,Merging,Merged,Conflict"`
	// PullNumber and PullURL are the pull request; 0 and empty until opened.
	PullNumber int32  `json:"pullNumber"`
	PullURL    string `json:"pullURL"`
	HeadSHA    string `json:"headSha"`
	// Message is why it failed or could not be merged.
	Message string `json:"message,omitempty"`
	// Preview is the app that previews it, when it has one.
	Preview *ChangePreview `json:"preview,omitempty"`
	// MergeRequestedBy and MergedBy name who asked to merge it and who merged it.
	MergeRequestedBy *Owner    `json:"mergeRequestedBy,omitempty"`
	MergedBy         *Owner    `json:"mergedBy,omitempty"`
	MergeCommit      string    `json:"mergeCommit,omitempty"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// ChangePreview is the preview app of a change: its owner (the author) and
// short name, and its address.
type ChangePreview struct {
	Name  string `json:"name"`
	Owner string `json:"owner"`
	URL   string `json:"url"`
}

type changeOutput struct{ Body ChangeView }

type changesOutput struct {
	Body struct {
		// Repository is what to clone and branch from: the app's repository,
		// the branch it runs from, the folder and the file it opens.
		Repository ChangeRepository `json:"repository"`
		Items      []ChangeView     `json:"items"`
	}
}

// ChangeRepository is where an app's code is, for whoever changes it.
type ChangeRepository struct {
	URL  string `json:"url"`
	Ref  string `json:"ref" doc:"The branch the app runs from; empty is the repository's default branch"`
	Path string `json:"path"`
	File string `json:"file"`
}

type newChangeInput struct {
	Name  string `path:"name" maxLength:"63"`
	Owner string `query:"owner" maxLength:"253" doc:"Identity name of the app's owner; default the caller"`
	Body  struct {
		Branch string `json:"branch" maxLength:"255" doc:"The branch of the app's repository the change was pushed to"`
		Title  string `json:"title" maxLength:"200"`
		Body   string `json:"body,omitempty" maxLength:"4000" doc:"What the change does, for whoever reviews it"`
	}
}

func (s *sharing) registerChanges(api huma.API) {
	tagged := func(op huma.Operation) huma.Operation {
		op.Tags = []string{"collaborators"}
		op.Errors = append(op.Errors, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound)
		return op
	}
	huma.Register(api, tagged(huma.Operation{
		OperationID: "listWorkspaceChanges", Method: http.MethodGet, Path: "/api/workspaces/{name}/changes",
		Summary: "The changes proposed to an app's code, newest first, with who made and merged each",
	}), func(ctx context.Context, in *nameInput) (*changesOutput, error) {
		app, err := s.decided(ctx, in, authz.ActChangeCode)
		if err != nil {
			return nil, err
		}
		list, err := s.ws.db.AppChanges().List(ctx, app.ID, maxListedChanges)
		if err != nil {
			return nil, problem.Internal("list changes", err)
		}
		kids, err := s.ws.db.Previews().Children(ctx, app.ID)
		if err != nil {
			return nil, problem.Internal("list previews", err)
		}
		out := &changesOutput{}
		out.Body.Items = []ChangeView{}
		if src := app.Source; src != nil {
			out.Body.Repository = ChangeRepository{URL: src.URL, Ref: src.Ref, Path: src.Path, File: app.File}
		}
		for _, c := range list {
			v, err := s.changeView(ctx, app, kids, c)
			if err != nil {
				return nil, err
			}
			out.Body.Items = append(out.Body.Items, v)
		}
		return out, nil
	})
	huma.Register(api, tagged(huma.Operation{
		OperationID: "createWorkspaceChange", Method: http.MethodPost, Path: "/api/workspaces/{name}/changes",
		Summary: "Propose a change to an app's code from a branch of its repository",
		Description: "Push the branch first. Tapas opens its pull request into the branch the app runs from, " +
			"with the app's repository token; the pull request gets a preview that runs as you. " +
			"The owner or a collaborator, or their own coding agent.",
		DefaultStatus: http.StatusAccepted,
		Errors:        []int{http.StatusConflict, http.StatusUnprocessableEntity},
	}), s.createChange)
}

// createChange stores the change for the controller to open. The caller's
// own coding agent may propose it for them: a change is code on a branch,
// which the owner (or a collaborator they allowed to) still has to merge.
func (s *sharing) createChange(ctx context.Context, in *newChangeInput) (*changeOutput, error) {
	app, err := s.decided(ctx, &nameInput{Name: in.Name, Owner: in.Owner}, authz.ActChangeCode)
	if err != nil {
		return nil, err
	}
	if err := s.mayChange(app); err != nil {
		return nil, err
	}
	b := in.Body
	branch, title := strings.TrimSpace(b.Branch), strings.TrimSpace(b.Title)
	var errs []problem.Field
	if branch == "" || model.CheckGitRef(branch) != nil || branch == "HEAD" || branch == app.Source.Ref {
		errs = append(errs, problem.Field{Name: "branch", Msg: reasons.Msg(reasons.MsgChangeBranchInvalid)})
	}
	if title == "" {
		errs = append(errs, problem.Field{Name: "title", Msg: reasons.Msg(reasons.MsgChangeTitleRequired)})
	}
	if len(errs) > 0 {
		return nil, problem.Fields(errs...)
	}
	c, err := s.ws.db.AppChanges().Request(ctx, authn.Actor(ctx), *app, branch, title, model.PrintableText(strings.TrimSpace(b.Body)))
	switch {
	case errors.Is(err, store.ErrExists):
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgChangeOnBranch))
	case errors.Is(err, store.ErrNotFound):
		return nil, errNotFound()
	case err != nil:
		return nil, problem.Internal("store the change", err)
	}
	v, err := s.changeView(ctx, app, nil, c)
	if err != nil {
		return nil, err
	}
	return &changeOutput{Body: v}, nil
}

// mayChange refuses a change of app's code while the platform has
// collaboration off, for a preview (changed through its parent), and for an
// app that does not run from a GitHub repository.
func (s *sharing) mayChange(app *model.App) error {
	if !s.ws.cfg.Collaboration {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgCollaborationOff))
	}
	if app.ParentID != "" {
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgPreviewManaged))
	}
	if _, _, github := model.GitHubRepo(sourceURL(app)); !github {
		return problem.FieldError("branch", reasons.MsgCollaborationNeedsGitHub)
	}
	return nil
}

func (s *sharing) changeView(ctx context.Context, app *model.App, kids []model.App, c model.AppChange) (ChangeView, error) {
	author, err := s.owner(ctx, c.Author)
	if err != nil {
		return ChangeView{}, err
	}
	v := ChangeView{
		ID: c.ID, Author: author, Branch: c.Branch, Title: c.Title, Body: c.Body, State: c.State,
		PullNumber: c.PullNumber, HeadSHA: c.HeadSHA, Message: c.Message, MergeCommit: c.MergeCommit,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
	if gh, repo, ok := model.GitHubRepo(sourceURL(app)); ok && c.PullNumber > 0 {
		v.PullURL = fmt.Sprintf("https://github.com/%s/%s/pull/%d", gh, repo, c.PullNumber)
	}
	for i := range kids {
		if k := &kids[i]; c.PullNumber > 0 && k.PullNumber == c.PullNumber && k.DeletedAt.IsZero() {
			v.Preview = &ChangePreview{Name: k.Name, Owner: k.Owner, URL: s.ws.appURL(ctx, k)}
		}
	}
	for _, who := range []struct {
		id  string
		out **Owner
	}{{c.MergeRequestedBy, &v.MergeRequestedBy}, {c.MergedBy, &v.MergedBy}} {
		if who.id == "" {
			continue
		}
		o, err := s.owner(ctx, who.id)
		if err != nil {
			return ChangeView{}, err
		}
		*who.out = &o
	}
	return v, nil
}

// owner is a person by identity name and display name; one who is gone
// shows by name.
func (s *sharing) owner(ctx context.Context, id string) (Owner, error) {
	out := Owner{ID: id, DisplayName: id}
	switch p, err := s.people.ByName(ctx, id); {
	case err == nil:
		out.DisplayName = displayName(p)
	case !errors.Is(err, store.ErrNotFound):
		return Owner{}, problem.Internal("read identity", err)
	}
	return out, nil
}
