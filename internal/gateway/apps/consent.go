package apps

import (
	"context"
	"maps"
	"net/http"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/consent"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/envvars"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// effector is an action that can tell what a checked proposal of it affects.
// A plan of any other action waits for the person.
type effector interface {
	effect(ctx context.Context, p actions.Proposal) consent.Change
}

// askerOf is who asks for the change in ctx: a coding agent's caps are set
// only while nobody but its owner opens it (authn.Authenticator.Agents).
func askerOf(ctx context.Context) consent.Asker {
	tok, ok := authn.APIToken(ctx)
	return consent.Asker{OwnAgent: ok && tok.App != nil && (tok.Scope == token.ScopeReadWrite || tok.Scope == token.ScopeChannel) &&
		authn.AgentCapsOf(ctx) != (authn.AgentCaps{})}
}

// effectOn is what action on app affects, as far as the app tells.
func (s *Workspaces) effectOn(ctx context.Context, action string, app *model.App) consent.Change {
	return consent.Change{Action: action, OwnApp: app.Owner == authn.User(ctx).ID,
		// A preview is opened by whoever opens the app it previews.
		OnlyPerson:    app.Sharing.OwnerOnly() && len(app.Editors) == 0 && app.ParentID == "",
		NoCredentials: envvars.HoldsNone(ctx, s.db, app)}
}

func (a appAction) effect(ctx context.Context, p actions.Proposal) consent.Change {
	app, err := a.target(ctx, p)
	if err != nil {
		return consent.Change{}
	}
	c := a.s.effectOn(ctx, p.Action, app)
	c.OwnWork = p.Params["author"] == app.Owner
	return c
}

func (a createAction) effect(ctx context.Context, p actions.Proposal) consent.Change {
	c := consent.Change{Action: p.Action, OwnApp: p.Owner == authn.User(ctx).ID, OnlyPerson: true}
	if t, err := a.s.db.Templates().Get(ctx, p.Params[createTemplate]); err == nil {
		c.NoCredentials = !envvars.AppGetsToken(&model.App{Template: t.Name}, &t)
	}
	return c
}

// runsAtOnce is whether the change pl, asked for in ctx, is made without
// waiting for the person.
func (a *plansAPI) runsAtOnce(ctx context.Context, pl actions.Planned) bool {
	act, _ := a.ws.actions.Get(pl.Action)
	e, ok := act.(effector)
	return ok && consent.AtOnce(askerOf(ctx), e.effect(ctx, pl.Proposal))
}

// applyAtOnce makes p, a plan stored a moment ago that waits for nobody.
func (a *plansAPI) applyAtOnce(ctx context.Context, p plans.Plan) (plans.Plan, error) {
	act, ok := a.ws.actions.Get(p.Planned.Action)
	if !ok {
		return p, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgActionNotAllowed))
	}
	au := a.audit(ctx, p.Planned.Proposal)
	au.Detail = maps.Clone(au.Detail)
	if au.Detail == nil {
		au.Detail = map[string]string{}
	}
	au.Detail["decided_by"] = "at_once"
	p, err := a.plans.Approve(ctx, authn.Actor(ctx), authn.User(ctx).ID, p.ID, au, act.Apply)
	if err != nil {
		return p, planError(p, err)
	}
	return p, nil
}

// agentAsks refuses a coding agent's own action on app when the person is
// to be asked first (internal/consent): it proposes it as a plan instead.
// One its owner lets act without asking passes, as every other caller does.
func (s *Workspaces) agentAsks(ctx context.Context, action string, app *model.App) error {
	if !authn.ViaAgentToken(ctx) || consent.AtOnce(askerOf(ctx), s.effectOn(ctx, action, app)) {
		return nil
	}
	return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAgentMustAsk))
}
