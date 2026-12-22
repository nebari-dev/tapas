package workflows

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/store"
)

func (a *API) registerWithdraw(api huma.API) {
	huma.Register(api, tagged(huma.Operation{
		OperationID: "deleteWorkflow", Method: http.MethodDelete, Path: "/api/workflows/{id}",
		Summary: "Withdraw a workflow you published, with every version (browser session only)",
		Description: "Only its publisher or a platform admin, signed in in the browser. Nobody can read or install it " +
			"afterwards; copies already installed stay their owners' jobs, with their files.",
		DefaultStatus: http.StatusNoContent, Security: authn.SessionOnly, Errors: []int{http.StatusForbidden},
	}), a.withdraw)
}

// withdraw removes a workflow from the catalogue, for its publisher or a
// platform admin; to anyone else it does not exist.
func (a *API) withdraw(ctx context.Context, in *idInput) (*struct{}, error) {
	if err := a.session(ctx); err != nil {
		return nil, err
	}
	w, err := a.workflow(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	u := authn.User(ctx)
	if w.Publisher != u.ID && !slices.Contains(authz.RolesOf(u, a.Roles), authz.RolePlatformAdmin) {
		return nil, errNotFound()
	}
	if err := a.DB.Workflows().Withdraw(ctx, authn.Actor(ctx), w.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, problem.Internal("withdraw workflow", err)
	}
	return nil, nil
}
