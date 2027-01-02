// Package appcalls lets an app call connectors as the person using it
// (#551): the app-connectors plan its owner approves, the short-lived
// identity the app proxy hands the app for each signed-in person, the
// route the app calls with it, and that person's consent.
package appcalls

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/gateway/jobs"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// GrantVoid is why app's grant no longer holds, or "" while it holds or the
// app has none. It follows a job's (jobs.GrantVoid), in this order: the
// approval's end date has come (VoidEnded); the app runs code its owner
// does not write alone, as editors, a managed source or a preview do
// (VoidOthersCode), so that someone else could change what its calls do;
// what the app runs differs from what was approved (VoidAppChanged); the
// app has another owner than the one who approved it (VoidOwnerChanged);
// a listed tool's mode or its connector's address is not the approved one
// (VoidToolMode); the owner's email differs from the one copied at approval
// (VoidOwnerEmail). Everything is read from db; nothing is written.
func GrantVoid(ctx context.Context, db *store.Store, app *model.App, now time.Time) (string, error) {
	c := app.Connectors
	switch {
	case c == nil:
		return "", nil
	case c.Until != nil && !now.Before(*c.Until):
		return connectors.VoidEnded, nil
	case model.RunsOthersCode(app) || app.ParentID != "":
		return connectors.VoidOthersCode, nil
	case app.RunsDigest() != c.RunsDigest:
		return connectors.VoidAppChanged, nil
	case app.Owner != c.ApprovedBy:
		return connectors.VoidOwnerChanged, nil
	}
	for _, call := range c.Calls {
		changed, err := jobs.ToolModeChanged(ctx, db, call)
		if err != nil {
			return "", err
		}
		if changed {
			return connectors.VoidToolMode, nil
		}
	}
	email := ""
	owner, err := db.People(store.IDRange{}).ByName(ctx, app.Owner)
	switch {
	case err == nil:
		email = owner.Email
	case !errors.Is(err, store.ErrNotFound):
		return "", fmt.Errorf("grant of app %s: read owner %s: %w", app.ID, app.Owner, err)
	}
	if email != c.OwnerEmail {
		return connectors.VoidOwnerEmail, nil
	}
	return "", nil
}
