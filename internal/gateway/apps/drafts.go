package apps

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// AppDraftView is one draft of an app: whose it is, what it is called, its
// latest change and its preview.
type AppDraftView struct {
	Name   string `json:"name"`
	Author Owner  `json:"author"`
	// Title is the first line of the draft's latest change of its own (a
	// merge that brought it up to date is skipped).
	Title string `json:"title"`
	Head  string `json:"head" doc:"The draft's latest commit"`
	// Number is the draft's number in the app, which its preview keeps.
	Number    int32          `json:"number"`
	UpdatedAt time.Time      `json:"updatedAt"`
	Preview   *ChangePreview `json:"preview,omitempty"`
	// Conflicts are the files the draft and the live app both changed since
	// the draft began: while any, it cannot be published.
	Conflicts []string `json:"conflicts"`
}

// ChangePreview is the preview app of a draft: its owner (the draft's
// author) and short name, and its address.
type ChangePreview struct {
	Name  string `json:"name"`
	Owner string `json:"owner"`
	URL   string `json:"url"`
}

// CodeRepository is where a person's Git reaches the app's code: Path on
// this server (CodePath), with their own API token as the password.
type CodeRepository struct {
	Path string `json:"path"`
	// Live is the branch the live app runs from; drafts are
	// drafts/<your name>/<draft>.
	Live string `json:"live"`
	// File is the file the app opens, from the top of the code.
	File string `json:"file"`
}

type draftsOutput struct {
	Body struct {
		Repository CodeRepository `json:"repository"`
		Items      []AppDraftView `json:"items"`
	}
}

func (s *sharing) registerDrafts(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listWorkspaceDrafts", Method: http.MethodGet, Path: "/api/workspaces/{name}/drafts",
		Summary:     "The drafts of an app people edit together, each with its author and preview",
		Description: "The owner, the people who can edit the app and platform admins.",
		Tags:        []string{"editing"},
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound},
	}, func(ctx context.Context, in *nameInput) (*draftsOutput, error) {
		app, err := s.decided(ctx, in, authz.ActChangeCode)
		if err != nil {
			return nil, err
		}
		out := &draftsOutput{}
		out.Body.Items = []AppDraftView{}
		if app.Source == nil || !app.Source.Managed {
			return out, nil
		}
		out.Body.Repository = CodeRepository{Path: CodePath + app.Owner + "/" + app.Name + ".git", Live: model.LiveBranch, File: app.File}
		items, err := s.drafts(ctx, app)
		if err != nil {
			return nil, err
		}
		out.Body.Items = items
		return out, nil
	})
}

// drafts are the views of app's drafts, by number.
func (s *sharing) drafts(ctx context.Context, app *model.App) ([]AppDraftView, error) {
	list, err := s.ws.db.Repos().Drafts(ctx, app.ID)
	if err != nil {
		return nil, problem.Internal("list drafts", err)
	}
	if len(list) == 0 {
		return []AppDraftView{}, nil
	}
	r, err := loadRepo(ctx, s.ws.db, app.ID)
	if err != nil {
		return nil, problem.Internal("read the repository", err)
	}
	kids, err := s.ws.db.Previews().Children(ctx, app.ID)
	if err != nil {
		return nil, problem.Internal("list previews", err)
	}
	out := make([]AppDraftView, 0, len(list))
	for _, d := range list {
		author, err := s.owner(ctx, d.Author)
		if err != nil {
			return nil, err
		}
		v := AppDraftView{Name: d.Name, Author: author, Head: d.Head, Number: d.Number, Conflicts: []string{}}
		if conflicts, err := r.Conflicts("drafts/" + d.Author + "/" + d.Name); err == nil && conflicts != nil {
			v.Conflicts = conflicts
		}
		if c, err := r.Commit(d.Head); err == nil {
			v.UpdatedAt = c.When
		}
		if c, err := r.Change(d.Head); err == nil {
			v.Title = firstLine(c.Message)
		}
		for i := range kids {
			if k := &kids[i]; k.PullNumber == d.Number && k.DeletedAt.IsZero() {
				v.Preview = &ChangePreview{Name: k.Name, Owner: k.Owner, URL: s.ws.appURL(ctx, k)}
			}
		}
		out = append(out, v)
	}
	return out, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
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
