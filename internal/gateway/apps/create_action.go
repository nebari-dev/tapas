package apps

import (
	"context"
	"net/http"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// createAction is the catalog action create-app: an agent proposes a new
// app for the person, and the person approves it in the browser, where it
// is created through createFor, the path of POST /api/workspaces: the same
// checks, limits, naming and audit. Planning runs those checks as the
// proposer's person and stores nothing. The plan pins what it shows: the
// app's short name as its target, the name as given, the size, and the
// coding agent that proposed it, whose app it then is (model.App.MadeBy),
// as one it created itself would be.
type createAction struct{ s *Workspaces }

// The params of a create-app proposal; name and agent are Tapas's, pinned
// when it is planned.
const (
	createTemplate = "template"
	createFile     = "file"
	createSize     = "size"
	createCommand  = "command"
	createName     = "name"
	createAgent    = "agent"
)

func (createAction) Info() actions.Info {
	return actions.Info{
		ID:      actions.CreateApp,
		Summary: reasons.Msg(reasons.MsgActionCreateAppInfo),
		Params: []actions.Param{
			{Name: createTemplate, Doc: "The template's name, from GET /api/templates"},
			{Name: createFile, Doc: "The file the template opens, from the home folder, for a template with fileExtensions"},
			{Name: createSize, Doc: "One of the names from GET /api/sizes; default the default size"},
			{Name: createCommand, Doc: "The command line, for a template whose userCommand is Optional or Required"},
		},
		Hidden: true,
	}
}

// request is the create p asks for, named name, for the coding agent agent
// ("" for none).
func (createAction) request(p actions.Proposal, name, agent string) appRequest {
	return appRequest{displayName: name, template: p.Params[createTemplate], file: p.Params[createFile],
		size: p.Params[createSize], launch: launch{command: p.Params[createCommand]}, madeBy: agent}
}

// mayPropose refuses a proposal for another person, and one with an app's
// or job's own token that may not create apps (a coding agent with deploy
// rights may, within its limits).
func mayPropose(ctx context.Context, p actions.Proposal) error {
	if p.Owner != "" && p.Owner != authn.User(ctx).ID {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgCreateAppOwnOnly))
	}
	if authn.NoAppTokensExceptAgents(ctx) != nil {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgWorkloadTokenReadOnly))
	}
	return nil
}

// Plan checks the app p asks for as a create would (template, name, file,
// command, size, the limits) and that its name is free, as the person who
// proposes it, and creates nothing. The target is the app's name as shown.
func (a createAction) Plan(ctx context.Context, p actions.Proposal) (actions.Planned, error) {
	if err := mayPropose(ctx, p); err != nil {
		return actions.Planned{}, err
	}
	s, u := a.s, authn.User(ctx)
	b := a.request(p, p.Target, authn.Actor(ctx).Agent)
	app, _, err := s.planCreate(ctx, u, b)
	if err != nil {
		return actions.Planned{}, err
	}
	if err := s.nameFree(ctx, u, b.displayName); err != nil {
		return actions.Planned{}, err
	}
	if err := s.db.Apps().Room(ctx, u.ID); err != nil {
		return actions.Planned{}, problem.Internal("count apps", err)
	}
	t, err := s.db.Templates().Get(ctx, app.Template)
	if err != nil {
		return actions.Planned{}, problem.Internal("read template", err)
	}
	tpl := t.Spec.DisplayName
	if tpl == "" {
		tpl = t.Name
	}
	pinned := actions.Proposal{Action: p.Action, Target: app.Name, Owner: u.ID, Params: map[string]string{
		createTemplate: app.Template, createName: b.displayName,
	}}
	changes := []actions.Change{{Field: "app", To: b.displayName}, {Field: "template", To: tpl}}
	for _, v := range []struct{ param, field, value string }{
		{createFile, "file", app.File}, {createCommand, "command", app.Command}, {createSize, "size", app.Size}, {createAgent, "", b.madeBy},
	} {
		if v.value == "" {
			continue
		}
		pinned.Params[v.param] = v.value
		if v.field != "" {
			changes = append(changes, actions.Change{Field: v.field, To: v.value})
		}
	}
	return actions.Planned{Proposal: pinned, TargetName: b.displayName, Changes: changes,
		Summary: reasons.Msg(reasons.MsgActionCreateApp, b.displayName, tpl)}, nil
}

// Apply creates the approved app as the person approving it, in their
// browser session, through createFor: every check again, and the coding
// agent that proposed it as pinned then.
func (a createAction) Apply(ctx context.Context, p actions.Proposal) error {
	if err := mayPropose(ctx, p); err != nil {
		return err
	}
	_, err := a.s.createFor(ctx, authn.User(ctx), a.request(p, p.Params[createName], p.Params[createAgent]))
	return err
}

// PlanAudit names the app a plan creates in the audit log, by its short name.
func (createAction) PlanAudit(p actions.Proposal) plans.Audit {
	return plans.Audit{Kind: "app", Name: p.Target, Owner: p.Owner}
}
