package apps

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/repo"
	"github.com/nebari-dev/javo/internal/store"
)

// PublishDraft is the catalog action an editor's Publish becomes when the
// owner approves it: hidden, since only the publish route proposes it.
const PublishDraft = "publish-draft"

// maxVersions is how many of an app's newest versions its history shows.
const maxVersions = 100

// AppVersionView is one version of an app's code in its history: how it
// became live (import, publish or restore), who made it live, whose draft
// it was, and when.
type AppVersionView struct {
	ID     string `json:"id"`
	Commit string `json:"commit"`
	Kind   string `json:"kind" enum:"import,publish,restore"`
	By     Owner  `json:"by" doc:"Who made this version live"`
	Author *Owner `json:"author,omitempty" doc:"Whose draft it was, for a published draft"`
	Draft  string `json:"draft,omitempty"`
	Title  string `json:"title"`
	// RestoredFrom is the commit a restore brought back.
	RestoredFrom string    `json:"restoredFrom,omitempty"`
	At           time.Time `json:"at"`
	// Current is whether the live app runs this version.
	Current bool `json:"current"`
}

// PublishView is what became of a Publish: published at once, or waiting
// in the owner's approvals.
type PublishView struct {
	State   string       `json:"state" enum:"published,awaiting-approval"`
	Version *AppVersionView `json:"version,omitempty"`
}

type publishOutput struct {
	Status int
	Body   PublishView
}

type publishInput struct {
	Name   string `path:"name" maxLength:"63"`
	Author string `path:"author" maxLength:"253"`
	Draft  string `path:"draft" maxLength:"64"`
	Owner  string `query:"owner" maxLength:"253" doc:"Identity name of the app's owner; default the caller"`
	Body   struct {
		Head string `json:"head" maxLength:"64" doc:"The draft's latest commit you looked at (its head): only that is published"`
	}
}

type versionsOutput struct {
	Body struct {
		Items []AppVersionView `json:"items"`
	}
}

type versionOutput struct{ Body AppVersionView }

type restoreInput struct {
	Name  string `path:"name" maxLength:"63"`
	ID    string `path:"id" maxLength:"64"`
	Owner string `query:"owner" maxLength:"253" doc:"Identity name of the app's owner; default the caller"`
}

func (s *sharing) registerPublish(api huma.API) {
	errs := []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict}
	huma.Register(api, huma.Operation{
		OperationID: "publishWorkspaceDraft", Method: http.MethodPost, Path: "/api/workspaces/{name}/drafts/{author}/{draft}/publish",
		Summary: "Put a draft live (the app restarts), or ask the owner to",
		Description: "The owner, or an editor while the owner lets editors publish, publishes at once; any other editor's " +
			"publish becomes a request in the owner's approvals. Only the head you looked at is published, and a " +
			"draft that changed what the live app also changed since is refused. In the browser or with a personal token.",
		Tags: []string{"editing"}, Errors: errs,
	}, s.publishRoute)
	huma.Register(api, huma.Operation{
		OperationID: "listWorkspaceVersions", Method: http.MethodGet, Path: "/api/workspaces/{name}/versions",
		Summary: "The history of an app's code: each version, who made it live and whose draft it was",
		Tags:    []string{"editing"}, Errors: errs[:3],
	}, func(ctx context.Context, in *nameInput) (*versionsOutput, error) {
		app, err := s.decided(ctx, in, authz.ActChangeCode)
		if err != nil {
			return nil, err
		}
		items, err := s.versions(ctx, app)
		if err != nil {
			return nil, err
		}
		out := &versionsOutput{}
		out.Body.Items = items
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "restoreWorkspaceVersion", Method: http.MethodPost, Path: "/api/workspaces/{name}/versions/{id}/restore",
		Summary:     "Bring back an earlier version of an app's code, as a new version (the app restarts)",
		Description: "The owner, or an editor while the owner lets editors publish. In the browser or with a personal token.",
		Tags:        []string{"editing"}, Errors: errs,
	}, s.restoreRoute)
}

// refuseAppTokens refuses every app's and job's own token, a trusted coding
// agent's included (unlike personOnly): who may edit an app and what goes
// live are a person's decisions.
func refuseAppTokens(ctx context.Context) error {
	if authn.ViaAppToken(ctx) {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAgentBrowserOnly))
	}
	return nil
}

func (s *sharing) publishRoute(ctx context.Context, in *publishInput) (*publishOutput, error) {
	if err := refuseAppTokens(ctx); err != nil {
		return nil, err
	}
	app, err := s.editable(ctx, &nameInput{Name: in.Name, Owner: in.Owner})
	if err != nil {
		return nil, err
	}
	p := authn.User(ctx)
	d := authz.Decide(p, authz.RolesOf(p, s.roles), authz.ActPublish, authz.Object{App: app})
	switch {
	case d.Allowed:
		v, err := s.ws.publishDraft(ctx, app, in.Author, in.Draft, in.Body.Head)
		if err != nil {
			return nil, err
		}
		view, err := s.versionView(ctx, v, true)
		if err != nil {
			return nil, err
		}
		return &publishOutput{Status: http.StatusOK, Body: PublishView{State: "published", Version: &view}}, nil
	case d.Code == reasons.MsgPublishNeedsOwner && d.Via == "" && slices.Contains(app.Editors, p.ID):
		planned, err := s.ws.planPublish(ctx, app, in.Author, in.Draft, in.Body.Head)
		if err != nil {
			return nil, err
		}
		if _, err := s.ws.cfg.Plans.Create(ctx, app.Owner, plans.SourceEditor, plans.Requester{Person: p.ID}, planned); err != nil {
			return nil, problem.Internal("ask the owner", err)
		}
		return &publishOutput{Status: http.StatusAccepted, Body: PublishView{State: "awaiting-approval"}}, nil
	}
	return nil, problem.New(http.StatusForbidden, reasons.Msg(d.Code, d.Args...))
}

// editable is the app a request names, when the caller may change its code
// (owner, editor, admin), the platform has editing on and Tapas keeps the
// app's code.
func (s *sharing) editable(ctx context.Context, in *nameInput) (*model.App, error) {
	app, err := s.decided(ctx, in, authz.ActChangeCode)
	if err != nil {
		return nil, err
	}
	if !s.ws.cfg.Editing {
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgEditingOff))
	}
	if app.Source == nil || !app.Source.Managed {
		return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgDraftNotFound))
	}
	return app, nil
}

// draftAt reads the draft and checks it is at head, the commit its
// publisher saw; it answers the draft's branch and title.
func draftAt(r *repo.Repo, author, draft, head string) (branch, title string, err error) {
	branch = strings.TrimPrefix(model.DraftRef(author, draft), "refs/heads/")
	cur, err := r.Head(branch)
	if err != nil {
		return "", "", problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgDraftNotFound))
	}
	if strings.TrimSpace(head) != cur {
		return "", "", problem.New(http.StatusConflict, reasons.Msg(reasons.MsgDraftMoved))
	}
	c, err := r.Commit(cur)
	if err != nil {
		return "", "", problem.Internal("read the draft", err)
	}
	return branch, firstLine(c.Message), nil
}

// planPublish is the approval line an editor's Publish becomes.
func (s *Workspaces) planPublish(ctx context.Context, app *model.App, author, draft, head string) (actions.Planned, error) {
	r, err := loadRepo(ctx, s.db, app.ID)
	if err != nil {
		return actions.Planned{}, problem.Internal("read the repository", err)
	}
	_, title, err := draftAt(r, author, draft, head)
	if err != nil {
		return actions.Planned{}, err
	}
	whose := s.draftOwnerWords(ctx, author)
	return actions.Planned{
		Proposal: actions.Proposal{Action: PublishDraft, Target: app.Name, Owner: app.Owner,
			Params: map[string]string{"author": author, "draft": draft, "head": head}},
		TargetName: app.DisplayName,
		Summary:    reasons.Msg(reasons.MsgActionPublish, whose, title),
		Changes:    []actions.Change{{Field: "live version", From: "as it is", To: title}},
	}, nil
}

// draftOwnerWords is "Bob's draft", from the author's display name.
func (s *Workspaces) draftOwnerWords(ctx context.Context, author string) string {
	name := author
	if s.cfg.People != nil {
		if p, err := s.cfg.People.ByName(ctx, author); err == nil {
			name = displayName(p)
		}
	}
	return name + "'s draft"
}

// publishDraft puts author's draft live as the caller, at head: the live
// version becomes the draft's (refused when both changed the same files
// since the draft began), the draft is done, the history records it and the
// live app restarts on it.
func (s *Workspaces) publishDraft(ctx context.Context, app *model.App, author, draft, head string) (model.AppVersion, error) {
	r, err := loadRepo(ctx, s.db, app.ID)
	if err != nil {
		return model.AppVersion{}, problem.Internal("read the repository", err)
	}
	branch, title, err := draftAt(r, author, draft, head)
	if err != nil {
		return model.AppVersion{}, err
	}
	u := authn.User(ctx)
	by := repo.Signature{Person: u.ID, Name: displayNameOf(u), When: s.now()}
	commit, err := r.Publish(branch, by, reasons.Msg(reasons.MsgActionPublish, s.draftOwnerWords(ctx, author), title))
	var conflict *repo.ConflictError
	switch {
	case errors.As(err, &conflict):
		return model.AppVersion{}, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgDraftConflicts, s.draftOwnerWords(ctx, author), strings.Join(conflict.Paths, ", ")))
	case errors.Is(err, repo.ErrNothingToPublish):
		return model.AppVersion{}, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgNothingToPublish))
	case err != nil:
		return model.AppVersion{}, problem.Internal("publish the draft", err)
	}
	if err := r.RemoveBranch(branch); err != nil {
		return model.AppVersion{}, problem.Internal("close the draft", err)
	}
	v := model.AppVersion{Commit: commit, Kind: model.VersionPublish, By: u.ID, Author: author, Draft: draft, Title: title, At: s.now()}
	return v, s.goLive(ctx, app, r, &v)
}

// goLive saves r with version v recorded and restarts the live app on it.
func (s *Workspaces) goLive(ctx context.Context, app *model.App, r *repo.Repo, v *model.AppVersion) error {
	switch err := saveRepo(ctx, s.db, authn.Actor(ctx), app.ID, r, v); {
	case errors.Is(err, store.ErrConflict):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAppChanged))
	case errors.Is(err, store.ErrRepoTooLarge):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgEditingTooLarge))
	case err != nil:
		return problem.Internal("save the repository", err)
	}
	// The pod clones the live version at every start.
	for range 3 {
		fresh, err := s.db.Apps().Get(ctx, app.ID)
		if err != nil {
			return problem.Internal("read workspace", err)
		}
		if _, err := s.db.Apps().UpdateSpec(ctx, authn.Actor(ctx), fresh.ID, fresh.Version, func(a *model.App) error {
			a.RestartRequestedAt = time.Now()
			return nil
		}); !errors.Is(err, store.ErrConflict) {
			if err != nil {
				return problem.Internal("restart the app", err)
			}
			return nil
		}
	}
	return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAppChanged))
}

func (s *sharing) restoreRoute(ctx context.Context, in *restoreInput) (*versionOutput, error) {
	if err := refuseAppTokens(ctx); err != nil {
		return nil, err
	}
	app, err := s.editable(ctx, &nameInput{Name: in.Name, Owner: in.Owner})
	if err != nil {
		return nil, err
	}
	p := authn.User(ctx)
	if d := authz.Decide(p, authz.RolesOf(p, s.roles), authz.ActPublish, authz.Object{App: app}); !d.Allowed {
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgRestoreNeedsOwner))
	}
	versions, err := s.ws.db.Repos().Versions(ctx, app.ID, maxVersions)
	if err != nil {
		return nil, problem.Internal("read the history", err)
	}
	var old *model.AppVersion
	for i := range versions {
		if versions[i].ID == in.ID {
			old = &versions[i]
		}
	}
	if old == nil {
		return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgVersionNotFound))
	}
	r, err := loadRepo(ctx, s.ws.db, app.ID)
	if err != nil {
		return nil, problem.Internal("read the repository", err)
	}
	title := "Brought back: " + old.Title
	commit, err := r.Restore(old.Commit, repo.Signature{Person: p.ID, Name: displayNameOf(p), When: s.ws.now()}, title)
	if err != nil {
		return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgVersionNotFound))
	}
	v := model.AppVersion{Commit: commit, Kind: model.VersionRestore, By: p.ID, Title: title, RestoredFrom: old.Commit, At: s.ws.now()}
	if err := s.ws.goLive(ctx, app, r, &v); err != nil {
		return nil, err
	}
	view, err := s.versionView(ctx, v, true)
	if err != nil {
		return nil, err
	}
	return &versionOutput{Body: view}, nil
}

// versions are app's history, newest (the live one) first.
func (s *sharing) versions(ctx context.Context, app *model.App) ([]AppVersionView, error) {
	list, err := s.ws.db.Repos().Versions(ctx, app.ID, maxVersions)
	if err != nil {
		return nil, problem.Internal("read the history", err)
	}
	out := make([]AppVersionView, 0, len(list))
	for i, v := range list {
		view, err := s.versionView(ctx, v, i == 0)
		if err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	return out, nil
}

func (s *sharing) versionView(ctx context.Context, v model.AppVersion, current bool) (AppVersionView, error) {
	by, err := s.owner(ctx, v.By)
	if err != nil {
		return AppVersionView{}, err
	}
	out := AppVersionView{ID: v.ID, Commit: v.Commit, Kind: v.Kind, By: by, Draft: v.Draft, Title: v.Title, RestoredFrom: v.RestoredFrom, At: v.At, Current: current}
	if v.Author != "" {
		author, err := s.owner(ctx, v.Author)
		if err != nil {
			return AppVersionView{}, err
		}
		out.Author = &author
	}
	return out, nil
}

// publishAction is the hidden catalog action an approved request to
// publish runs, as the owner who approves it.
func (s *Workspaces) publishAction() actions.Action {
	params := func(p actions.Proposal) (author, draft, head string) {
		return p.Params["author"], p.Params["draft"], p.Params["head"]
	}
	return appAction{s: s,
		info: actions.Info{ID: PublishDraft, Summary: "Publish a draft of an app", Hidden: true},
		plan: func(ctx context.Context, app *model.App, p actions.Proposal) (actions.Planned, error) {
			author, draft, head := params(p)
			return s.planPublish(ctx, app, author, draft, head)
		},
		apply: func(ctx context.Context, app *model.App, p actions.Proposal) error {
			author, draft, head := params(p)
			_, err := s.publishDraft(ctx, app, author, draft, head)
			return err
		},
	}
}
