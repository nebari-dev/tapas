package apps

import (
	"context"
	"errors"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/store"
)

// AppModels is authn.Authenticator.AppModels: whether the app an app token
// is bound to may call the gateway's model as its owner. It may while the
// app exists and is not being deleted, its template sets modelAccess, its
// owner turned model access on, it is not public (ModelAccessAllowed), and
// the owner may still use the template. Otherwise sharing does not matter: a
// shared app's calls are its owner's. It is read on every model call, so
// turning any of them off takes effect at once.
func AppModels(db *store.Store, access TemplateAccess) func(context.Context, token.App) (bool, error) {
	return func(ctx context.Context, a token.App) (bool, error) {
		app, err := db.Apps().GetByObjectName(ctx, a.Name)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return false, nil
		case err != nil:
			return false, err
		case app.Namespace != a.Namespace || !app.DeletedAt.IsZero() || !app.ModelAccess:
			return false, nil
		}
		t, err := db.Templates().Get(ctx, app.Template)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return false, nil
		case err != nil:
			return false, err
		case !ModelAccessAllowed(&app, &t):
			return false, nil
		}
		return access.MayUse(ctx, app.Owner, &t)
	}
}
