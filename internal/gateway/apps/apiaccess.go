package apps

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/envvars"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// apiAccessWords is the plain-words catalog message for each API access level.
var apiAccessWords = map[string]reasons.MessageCode{
	model.APIAccessNone:      reasons.MsgAPIAccessNone,
	model.APIAccessRead:      reasons.MsgAPIAccessRead,
	model.APIAccessReadWrite: reasons.MsgAPIAccessReadWrite,
}

// checkAPIAccess refuses API access above what template t allows. Empty
// asks for the template's default, which is never above it.
func checkAPIAccess(t *model.Template, access string) error {
	max := model.MaxAPIAccess(t)
	if model.APIAccessRank(access) > model.APIAccessRank(max) {
		return problem.FieldError("apiAccess", reasons.MsgAPIAccessTooHigh, reasons.Msg(apiAccessWords[max]))
	}
	return nil
}

type apiAccessInput struct {
	Name  string `path:"name" maxLength:"63"`
	Owner string `query:"owner" maxLength:"253" doc:"Identity name of the app's owner; default the caller"`
	Body  struct {
		APIAccess string `json:"apiAccess" enum:"None,Read,ReadWrite" doc:"None, Read (GET only) or ReadWrite. Anyone the app is shared with can make it act as you."`
	}
}

func (s *Workspaces) registerAPIAccess(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "setWorkspaceAPIAccess", Method: http.MethodPut, Path: "/api/workspaces/{name}/api-access",
		Summary: "Change whether an app can call the API as you (a running app restarts)",
		Description: "The app's old token stops working at once; the app gets a token of the new scope as " +
			"JAVO_TOKEN when it restarts, or none with None.",
		Tags:   []string{"workspaces"},
		Errors: []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, in *apiAccessInput) (*workspaceOutput, error) {
		app, err := s.authorizedEdit(ctx, &nameInput{Name: in.Name, Owner: in.Owner}, authz.ActManageApp)
		if err != nil {
			return nil, err
		}
		t, err := s.db.Templates().Get(ctx, app.Template)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return nil, problem.FieldError("template", reasons.MsgTemplateUnavailable)
		case err != nil:
			return nil, problem.Internal("read template", err)
		}
		if err := checkAPIAccess(&t, in.Body.APIAccess); err != nil {
			return nil, err
		}
		// The token acts as the owner, so only they give the app more of it.
		raised := *app
		raised.APIAccess = in.Body.APIAccess
		// Editors' code would call the API as the owner.
		if model.RunsOthersCode(app) && in.Body.APIAccess != model.APIAccessNone {
			return nil, problem.FieldError("apiAccess", reasons.MsgEditingAPIAccess)
		}
		if model.APIAccessRank(model.APIAccessOf(&raised, &t)) > model.APIAccessRank(model.APIAccessOf(app, &t)) {
			u := authn.User(ctx)
			if err := envvars.OwnerOnly(ctx, u, s.rolesOf(u), authz.Object{App: app}); err != nil {
				return nil, err
			}
		}
		if app.APIAccess != in.Body.APIAccess {
			if app, err = s.updateApp(ctx, app, func(a *model.App) { a.APIAccess = in.Body.APIAccess }); err != nil {
				return nil, err
			}
		}
		// The old token ends here, before the controller makes the new one.
		keep := token.ScopeOf(app, &t)
		if _, err := s.tokens.RevokeForApp(ctx, authn.Actor(ctx), app.ID, keep); err != nil {
			return nil, problem.Internal("revoke the app's old token", err)
		}
		return s.output(ctx, app)
	})
}

// AppTokenWanted reports whether a token of scope made for app a is still
// one the app should hold: the app exists, is not being deleted, scope is its
// own (token.ScopeOf), and a channel's is open. The owner turning model access
// on for an app made in a channel closes the channel (store.closeChannel):
// its token for the model is theirs and goes on. The token names the app by
// the name its Pod and Service carry.
func AppTokenWanted(db *store.Store) token.AppCheck {
	return func(ctx context.Context, a token.App, scope token.Scope) (bool, error) {
		app, t, ok, err := liveApp(ctx, db, a)
		if err != nil || !ok {
			return false, err
		}
		if scope == token.ScopeChannel {
			if c, err := db.Channels().Get(ctx, app.Channel); err != nil || c.Closed() {
				return false, notFoundIsNone(err)
			}
		}
		return token.ScopeOf(&app, &t) == scope, nil
	}
}

// notFoundIsNone is err, but nil for store.ErrNotFound.
func notFoundIsNone(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

// TemplateAccess decides whether owner may still use template t (the jobs
// controller's PeopleAccess, by the rule the API applies at create).
type TemplateAccess interface {
	MayUse(ctx context.Context, owner string, t *model.Template) (bool, error)
}

// AgentTokens is authn.Authenticator.Agents: what an app token's app may do
// as a coding agent, its template's agentDeploy, agentModel and agentFrames
// (with agentModel, its agent and whether its kind is chat), and whether
// its owner trusts it now (trust, at now), while the app is
// private and its owner may still use the template. It is read on every request, so turning
// any of them off, the end of trust, or taking the template away from the
// owner, takes effect at once.
func AgentTokens(db *store.Store, access TemplateAccess, trust TrustPolicy, now func() time.Time) func(context.Context, token.App) (authn.AgentCaps, error) {
	return func(ctx context.Context, a token.App) (authn.AgentCaps, error) {
		app, err := db.Apps().GetByObjectName(ctx, a.Name)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return authn.AgentCaps{}, nil
		case err != nil:
			return authn.AgentCaps{}, err
		case app.Namespace != a.Namespace || !app.DeletedAt.IsZero() || app.Sharing.Access != model.AccessPrivate:
			return authn.AgentCaps{}, nil
		}
		t, err := db.Templates().Get(ctx, app.Template)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return authn.AgentCaps{}, nil
		case err != nil:
			return authn.AgentCaps{}, err
		}
		if app.Channel != "" {
			if t.Spec.Kind != model.KindChannel {
				return authn.AgentCaps{}, nil
			}
			ok, err := access.MayUse(ctx, app.Owner, &t)
			if err != nil || !ok {
				return authn.AgentCaps{}, err
			}
			return authn.AgentCaps{Deploy: true, Model: true, Agent: t.Spec.Agent, Channel: app.Channel}, nil
		}
		private := model.MaxSharing(&t) == model.AccessPrivate
		trusted := trustedNow(&app, &t, now())
		if !private || (!t.Spec.AgentDeploy && !t.Spec.AgentModel && !t.Spec.AgentFrames && !trusted) {
			return authn.AgentCaps{}, nil
		}
		if ok, err := access.MayUse(ctx, app.Owner, &t); err != nil || !ok {
			return authn.AgentCaps{}, err
		}
		if trusted {
			if trusted, err = trust.Allowed(ctx); err != nil {
				return authn.AgentCaps{}, err
			}
		}
		caps := authn.AgentCaps{Deploy: t.Spec.AgentDeploy, Model: t.Spec.AgentModel, Trusted: trusted, Frames: t.Spec.AgentFrames}
		if caps.Model {
			caps.Agent, caps.Chat = t.Spec.Agent, t.Spec.Kind == chatKind
		}
		return caps, nil
	}
}
