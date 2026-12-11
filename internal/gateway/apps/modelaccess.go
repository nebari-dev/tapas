package apps

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

type modelAccessInput struct {
	Name  string `path:"name" maxLength:"63"`
	Owner string `query:"owner" maxLength:"253" doc:"Identity name of the app's owner; default the caller"`
	Body  struct {
		ModelAccess bool `json:"modelAccess" doc:"Let the app call the model endpoint with its own token, as you. Anyone the app is shared with can make it spend as you."`
	}
}

// modelAccessAllowed reports whether apps from t may have model access
// turned on: the platform (ai.agent.apps) and t allow it.
func (s *Workspaces) modelAccessAllowed(t *model.Template) bool {
	return s.cfg.AppModels && t != nil && t.Spec.ModelAccess
}

func (s *Workspaces) registerModelAccess(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "setWorkspaceModelAccess", Method: http.MethodPut, Path: "/api/workspaces/{name}/model-access",
		Summary: "Change whether an app can call the model as you (no restart)",
		Description: "With it on, the app calls $JAVO_URL/api/ai/openai/v1 with its JAVO_TOKEN; the calls are yours, " +
			"whoever uses the app. Only the owner turns it on; whoever may manage the app may turn it off.",
		Tags:   []string{"workspaces"},
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, in *modelAccessInput) (*workspaceOutput, error) {
		app, err := s.authorizedEdit(ctx, &nameInput{Name: in.Name, Owner: in.Owner}, authz.ActManageApp)
		if err != nil {
			return nil, err
		}
		if in.Body.ModelAccess && !app.ModelAccess {
			if err := s.mayTurnModelAccessOn(ctx, app); err != nil {
				return nil, err
			}
		}
		if app.ModelAccess != in.Body.ModelAccess {
			if app, err = s.updateApp(ctx, app, func(a *model.App) { a.ModelAccess = in.Body.ModelAccess }); err != nil {
				return nil, err
			}
		}
		return s.output(ctx, app)
	})
}

// mayTurnModelAccessOn refuses turning app's model access on unless the
// caller is its owner in person (never with an app's or job's own token),
// the platform and the template allow it, and the app's token may POST.
func (s *Workspaces) mayTurnModelAccessOn(ctx context.Context, app *model.App) error {
	if authn.NoAppTokens(ctx) != nil || authn.User(ctx).ID != app.Owner {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgModelAccessOwnerOnly))
	}
	t, err := s.db.Templates().Get(ctx, app.Template)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return problem.FieldError("modelAccess", reasons.MsgModelAccessNotAllowed)
	case err != nil:
		return problem.Internal("read template", err)
	}
	if !s.modelAccessAllowed(&t) {
		return problem.FieldError("modelAccess", reasons.MsgModelAccessNotAllowed)
	}
	if model.APIAccessOf(app, &t) != model.APIAccessReadWrite {
		return problem.FieldError("modelAccess", reasons.MsgModelAccessNeedsReadWrite)
	}
	return nil
}
