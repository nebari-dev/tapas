package apps

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/auth/token"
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

// modelAccessAllowed reports whether app, from template t, may have model
// access turned on: the platform (ai.agent.apps) and t allow it, and the app
// is not public (ModelAccessAllowed).
func (s *Workspaces) modelAccessAllowed(app *model.App, t *model.Template) bool {
	return s.cfg.AppModels && t != nil && ModelAccessAllowed(app, t)
}

// ModelAccessAllowed reports whether app, from template t, may call the
// model when its owner turns that on: t sets modelAccess and app is not
// public. A public app may be opened by anyone with its link, signed in or
// not, so it would hand the platform's model to everyone.
func ModelAccessAllowed(app *model.App, t *model.Template) bool {
	return t.Spec.ModelAccess && app.Sharing.Access != model.AccessPublic
}

func (s *Workspaces) registerModelAccess(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "setWorkspaceModelAccess", Method: http.MethodPut, Path: "/api/workspaces/{name}/model-access",
		Summary: "Change whether an app can call the model as you",
		Description: "With it on, the app calls $JAVO_URL/api/ai/openai/v1 with its JAVO_TOKEN; the calls are yours, " +
			"whoever uses the app. Only the owner turns it on; whoever may manage the app may turn it off. " +
			"An app without API access gets a token that can only call the model, and restarts to get or lose it; any other keeps its token and runs on.",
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
			if err := s.revokeModelToken(ctx, app); err != nil {
				return nil, err
			}
		}
		return s.output(ctx, app)
	})
}

// revokeModelToken ends the token for the model alone of app once its model
// access is off. Nothing else changes with the switch: an app with API
// access keeps its token.
func (s *Workspaces) revokeModelToken(ctx context.Context, app *model.App) error {
	t, err := s.db.Templates().Get(ctx, app.Template)
	switch {
	case errors.Is(err, store.ErrNotFound):
		// Without its template the app's token is refused (AppTokenWanted).
		return nil
	case err != nil:
		return problem.Internal("read template", err)
	}
	if _, err := s.tokens.RevokeForApp(ctx, authn.Actor(ctx), app.ID, token.ScopeOf(app, &t)); err != nil {
		return problem.Internal("revoke the app's old token", err)
	}
	return nil
}

// mayTurnModelAccessOn refuses turning app's model access on unless the
// caller is its owner in person (never with an app's or job's own token,
// not even a trusted coding agent's) and no condition is missing
// (modelAccessRefusal).
func (s *Workspaces) mayTurnModelAccessOn(ctx context.Context, app *model.App) error {
	if !ownerInPerson(ctx, app) {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgModelAccessOwnerOnly))
	}
	t, err := s.db.Templates().Get(ctx, app.Template)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return problem.FieldError("modelAccess", reasons.MsgModelAccessTemplate)
	case err != nil:
		return problem.Internal("read template", err)
	}
	if code := s.modelAccessRefusal(app, &t); code != "" {
		return problem.FieldError("modelAccess", code)
	}
	return nil
}

// ownerInPerson reports whether the caller is app's owner in the browser or
// with a personal token, the only one who turns its model access on.
func ownerInPerson(ctx context.Context, app *model.App) bool {
	return !authn.ViaAppToken(ctx) && authn.User(ctx).ID == app.Owner
}

// modelAccessRefusal is the first condition app, from template t (nil when
// gone), misses to call the model, worded with who can change it: the
// admin's (the platform, the template) before the owner's (no one else's
// code, not public). Empty when none is missing.
func (s *Workspaces) modelAccessRefusal(app *model.App, t *model.Template) reasons.MessageCode {
	switch {
	case !s.cfg.AppModels:
		return reasons.MsgModelAccessPlatformOff
	case t == nil || !t.Spec.ModelAccess:
		return reasons.MsgModelAccessTemplate
	case model.RunsOthersCode(app):
		return reasons.MsgModelAccessOthersCode
	case !ModelAccessAllowed(app, t):
		return reasons.MsgModelAccessPublic
	}
	return ""
}

// modelAccessRefusalText is modelAccessRefusal for the app page, and while
// model access is off, that only the owner turns it on for anyone else.
// It is empty while model access is off and t does not offer it: there is
// nothing to turn on for this kind of app.
func (s *Workspaces) modelAccessRefusalText(ctx context.Context, app *model.App, t *model.Template) string {
	if !app.ModelAccess && (t == nil || !t.Spec.ModelAccess) {
		return ""
	}
	code := s.modelAccessRefusal(app, t)
	if code == "" && !app.ModelAccess && !ownerInPerson(ctx, app) {
		code = reasons.MsgModelAccessOwnerOnly
	}
	if code == "" {
		return ""
	}
	return reasons.Msg(code)
}

// modelAccessNotice is what turning model access on ends, for the caller who
// may do so now: the work of the channel's agent on an app made in a Slack
// channel (store.closeChannel). Empty when it ends nothing, also once the
// channel is closed. A channel that cannot be read counts as open.
func (s *Workspaces) modelAccessNotice(ctx context.Context, app *model.App, t *model.Template) string {
	if t == nil || app.ModelAccess || !model.MadeInChannel(app, t) || !t.Spec.ModelAccess || s.modelAccessRefusalText(ctx, app, t) != "" {
		return ""
	}
	if c, err := s.db.Channels().Get(ctx, app.Channel); errors.Is(err, store.ErrNotFound) || err == nil && c.Closed() {
		return ""
	}
	return reasons.Msg(reasons.MsgModelAccessEndsChannel)
}
