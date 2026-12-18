package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// tableAppChanges is the Change.Table a change's write announces, with the
// app's id: the preview reconciler opens and merges an app's changes when
// it looks at that app.
const tableAppChanges = "app_changes"

// AppChanges is the app_changes table: changes to apps' code proposed from
// branches of their repositories. The gateway requests them as the person
// who proposed them (audited); the controller records what the code host
// answered (its own bookkeeping, announced but not audited).
type AppChanges struct{ s *Store }

// AppChanges returns the app_changes table.
func (s *Store) AppChanges() *AppChanges { return &AppChanges{s} }

// Request stores a change of app's code that actor proposes from branch,
// with them as its author. A missing or deleted app is ErrNotFound; a live
// change on the same branch is ErrExists. It is audited as
// app.change.request and announced for the controller.
func (c *AppChanges) Request(ctx context.Context, actor model.Actor, app model.App, branch, title, body string) (model.AppChange, error) {
	var out model.AppChange
	err := c.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		live, err := liveApp(ctx, q, app.ID)
		if err != nil {
			return effect{}, err
		}
		n, err := q.CountLiveAppChanges(ctx, sqlcgen.CountLiveAppChangesParams{AppID: app.ID, Branch: branch})
		if err != nil {
			return effect{}, err
		}
		if n > 0 {
			return effect{}, ErrExists
		}
		at := dbtime.From(now())
		id := newID()
		if err := q.InsertAppChange(ctx, sqlcgen.InsertAppChangeParams{
			ID: id, AppID: app.ID, Author: actor.Person, Branch: branch, Title: title, Body: body,
			State: model.ChangeRequested, CreatedAt: at, UpdatedAt: at,
		}); err != nil {
			return effect{}, err
		}
		row, err := q.GetAppChange(ctx, id)
		if err != nil {
			return effect{}, err
		}
		out = changeOf(row)
		eff := appKind.effect("app.change.request", live, Change{Table: tableAppChanges, ID: app.ID})
		eff.audit.detail = map[string]string{"change": id, "branch": branch, "title": title}
		return eff, nil
	})
	return out, err
}

// Get returns one change or ErrNotFound.
func (c *AppChanges) Get(ctx context.Context, id string) (model.AppChange, error) {
	row, err := c.s.q.GetAppChange(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return model.AppChange{}, ErrNotFound
	}
	if err != nil {
		return model.AppChange{}, err
	}
	return changeOf(row), nil
}

// List returns the app's changes, newest first, at most limit.
func (c *AppChanges) List(ctx context.Context, appID string, limit int) ([]model.AppChange, error) {
	rows, err := c.s.q.ListAppChanges(ctx, sqlcgen.ListAppChangesParams{AppID: appID, Limit: int32(limit)})
	return changesOf(rows), err
}

// InState returns the app's changes in state, oldest first.
func (c *AppChanges) InState(ctx context.Context, appID, state string) ([]model.AppChange, error) {
	rows, err := c.s.q.ListAppChangesInState(ctx, sqlcgen.ListAppChangesInStateParams{AppID: appID, State: state})
	return changesOf(rows), err
}

// Opened records the pull request the controller opened for a Requested
// change. A change in any other state is ErrConflict.
func (c *AppChanges) Opened(ctx context.Context, id string, number int32, headSHA string) error {
	return c.controllerWrite(ctx, id, func(q *sqlcgen.Queries) (int64, error) {
		return q.SetAppChangeOpened(ctx, sqlcgen.SetAppChangeOpenedParams{
			PullNumber: int64(number), HeadSha: headSHA, UpdatedAt: dbtime.From(now()), ID: id,
		})
	})
}

// Failed records why the controller could not go on with a change that is
// in state from (the text is cut to model.MaxChangeMessage). A change in
// another state is ErrConflict.
func (c *AppChanges) Failed(ctx context.Context, id, from, message string) error {
	if r := []rune(message); len(r) > model.MaxChangeMessage {
		message = string(r[:model.MaxChangeMessage])
	}
	return c.controllerWrite(ctx, id, func(q *sqlcgen.Queries) (int64, error) {
		return q.SetAppChangeFailed(ctx, sqlcgen.SetAppChangeFailedParams{
			Message: message, UpdatedAt: dbtime.From(now()), ID: id, State: from,
		})
	})
}

// controllerWrite runs one of the controller's own updates of a change: no
// audit row, an announcement for the change's app, ErrConflict when it
// matched no row (the change moved on, or is gone).
func (c *AppChanges) controllerWrite(ctx context.Context, id string, write func(*sqlcgen.Queries) (int64, error)) error {
	return c.s.mutate(ctx, systemController, func(q *sqlcgen.Queries) (effect, error) {
		row, err := q.GetAppChange(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return effect{}, ErrConflict
		}
		if err != nil {
			return effect{}, err
		}
		n, err := write(q)
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrConflict
		}
		return effect{changes: []Change{{Table: tableAppChanges, ID: row.AppID}}}, nil
	})
}

func changesOf(rows []sqlcgen.AppChange) []model.AppChange {
	out := make([]model.AppChange, len(rows))
	for i, r := range rows {
		out[i] = changeOf(r)
	}
	return out
}

func changeOf(r sqlcgen.AppChange) model.AppChange {
	return model.AppChange{
		ID: r.ID, AppID: r.AppID, Author: r.Author, Branch: r.Branch, Title: r.Title, Body: r.Body, State: r.State,
		PullNumber: int32(r.PullNumber), HeadSHA: r.HeadSha, Message: r.Message, MergeRequestedBy: r.MergeRequestedBy, MergeVia: r.MergeVia,
		MergeHead: r.MergeHead, MergedBy: r.MergedBy, MergeCommit: r.MergeCommit,
		CreatedAt: r.CreatedAt.Time(), UpdatedAt: r.UpdatedAt.Time(),
	}
}
