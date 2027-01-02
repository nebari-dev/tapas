package appcalls

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// What the call route and the consent routes both check: whether a person
// may still use an app's calls, and whether they said yes to them.

// refused is why an app may not call as a person now.
type refused int

const (
	none               refused = iota
	refusedNoAccess            // gone, or the person may not open it
	refusedNotApproved         // no approval of its calls, or a void one
	refusedFailed              // it could not be checked
)

// usable is the app id names as it is now, and none when who may still
// open it and its owner's approval of its calls holds; else why not.
func usable(ctx context.Context, db *store.Store, roles config.Roles, origin authz.Origin, id string, who authz.Principal, now time.Time) (model.App, refused) {
	app, err := db.Apps().Get(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound) || err == nil && !app.DeletedAt.IsZero():
		return app, refusedNoAccess
	case err != nil:
		slog.Error("read an app that calls connectors", "app", id, "err", err)
		return app, refusedFailed
	}
	var tpl *model.Template
	if t, err := db.Templates().Get(ctx, app.Template); err == nil {
		tpl = &t
	}
	parent, err := db.Apps().ParentOf(ctx, &app)
	if err != nil {
		slog.Error("read the parent of an app that calls connectors", "app", app.ID, "err", err)
		return app, refusedFailed
	}
	d, refusal := authz.OpenOn(who, authz.RolesOf(who, roles), authz.Object{App: &app, Parent: parent, Template: tpl}, origin)
	if !d.Allowed || refusal != "" {
		return app, refusedNoAccess
	}
	if app.Connectors == nil {
		return app, refusedNotApproved
	}
	void, err := GrantVoid(ctx, db, &app, now)
	switch {
	case err != nil:
		slog.Error("check an app's grant", "app", app.ID, "err", err)
		return app, refusedFailed
	case void != "":
		return app, refusedNotApproved
	}
	return app, none
}

// agreedTo is whether person said yes to app's calls as its owner approved
// them now.
func agreedTo(ctx context.Context, db *store.Store, person string, app model.App) (bool, error) {
	c, err := db.AppCallConsents().Get(ctx, person, app.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return false, nil
	case err != nil:
		slog.Error("read a person's yes to an app's calls", "app", app.ID, "err", err)
		return false, err
	}
	return c.Plan == app.Connectors.Plan, nil
}

// appName is how an app is named to people: its display name, else its
// short name.
func appName(app model.App) string {
	if app.DisplayName != "" {
		return app.DisplayName
	}
	return app.Name
}
