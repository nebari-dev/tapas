package apps

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// CollaboratorsView is who besides the owner changes an app's code, and what
// the caller may do about it.
type CollaboratorsView struct {
	// Enabled is the platform's switch (source.collaboration.enabled).
	Enabled       bool     `json:"enabled"`
	Collaborators []Person `json:"collaborators"`
	// CollaboratorsMayMerge lets every collaborator merge a change into the
	// live app; off, the owner (or a platform admin) merges.
	CollaboratorsMayMerge bool `json:"collaboratorsMayMerge"`
	// CanManage is whether the caller may take collaborators away (authz
	// ManageCollaborators); CanAdd whether they may also add people and let
	// collaborators merge (the owner only).
	CanManage bool `json:"canManage"`
	CanAdd    bool `json:"canAdd"`
	// CanMerge is whether the caller may merge a change (authz MergeChange).
	CanMerge bool `json:"canMerge"`
	// Refusal says why this app cannot take collaborators; empty when it can.
	Refusal string `json:"refusal,omitempty"`
	// NoHome and MergeRisk are the sentences to show with the list and with
	// the merge switch.
	NoHome    string `json:"noHome"`
	MergeRisk string `json:"mergeRisk"`
}

type collaboratorsOutput struct{ Body CollaboratorsView }

type collaboratorsInput struct {
	Name  string `path:"name" maxLength:"63"`
	Owner string `query:"owner" maxLength:"253" doc:"Identity name of the app's owner; default the caller"`
	Body  struct {
		Users                 []string `json:"users" maxItems:"50" doc:"Identity names of the collaborators: the whole list"`
		CollaboratorsMayMerge bool     `json:"collaboratorsMayMerge" doc:"Let every collaborator merge a change into the live app"`
	}
}

func (s *sharing) registerCollaborators(api huma.API) {
	tagged := func(op huma.Operation) huma.Operation {
		op.Tags = []string{"collaborators"}
		op.Errors = append(op.Errors, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound)
		return op
	}
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getCollaborators", Method: http.MethodGet, Path: "/api/workspaces/{name}/collaborators",
		Summary: "Who besides the owner changes an app's code",
	}), func(ctx context.Context, in *nameInput) (*collaboratorsOutput, error) {
		app, err := s.decided(ctx, in, authz.ActChangeCode)
		if err != nil {
			return nil, err
		}
		return s.collaborators(ctx, app)
	})
	huma.Register(api, tagged(huma.Operation{
		OperationID: "setCollaborators", Method: http.MethodPut, Path: "/api/workspaces/{name}/collaborators",
		Summary: "Change who besides the owner changes an app's code, and whether they merge",
		Description: "The whole list. Only the owner adds people or lets collaborators merge; a platform admin " +
			"may also take people away and stop their merging. In the browser or with a personal token only.",
		Errors: []int{http.StatusConflict, http.StatusUnprocessableEntity},
	}), s.setCollaborators)
	s.registerChanges(api)
}

// decided reads the app in names and asks authz whether the caller may do
// act on it. Someone who may not even open it gets "not found"; anyone else
// refused gets the reason.
func (s *sharing) decided(ctx context.Context, in *nameInput, act authz.Action) (*model.App, error) {
	app, err := s.ws.byName(ctx, in)
	if err != nil {
		return nil, err
	}
	t, err := s.template(ctx, app)
	if err != nil {
		return nil, err
	}
	p := authn.User(ctx)
	// The template tells whether a refused caller may open the app, so
	// whether they hear the reason or "not found".
	d := authz.Decide(p, authz.RolesOf(p, s.roles), act, authz.Object{App: app, Template: t})
	switch {
	case d.Allowed:
		return app, nil
	case d.Code == reasons.MsgAppNotFound || d.Code == "":
		return nil, errNotFound()
	}
	return nil, problem.New(http.StatusForbidden, reasons.Msg(d.Code, d.Args...))
}

func (s *sharing) collaborators(ctx context.Context, app *model.App) (*collaboratorsOutput, error) {
	p := authn.User(ctx)
	roles := authz.RolesOf(p, s.roles)
	may := func(act authz.Action) bool { return authz.Decide(p, roles, act, authz.Object{App: app}).Allowed }
	v := CollaboratorsView{
		Enabled: s.ws.cfg.Collaboration, Collaborators: []Person{}, CollaboratorsMayMerge: app.CollaboratorsMerge,
		CanManage: may(authz.ActManageCollaborators), CanAdd: may(authz.ActWidenSharing), CanMerge: may(authz.ActMergeChange),
		NoHome: reasons.Msg(reasons.MsgCollaboratorsNoHome), MergeRisk: reasons.Msg(reasons.MsgCollaboratorsMergeRisk),
	}
	t, err := s.template(ctx, app)
	if err != nil {
		return nil, err
	}
	if code := collaborationRefusal(app, t); code != "" {
		v.Refusal = reasons.Msg(code)
	}
	for _, id := range app.Collaborators {
		person, err := s.person(ctx, id)
		if err != nil {
			return nil, err
		}
		v.Collaborators = append(v.Collaborators, person)
	}
	return &collaboratorsOutput{Body: v}, nil
}

// collaborationRefusal is why app, from template t, cannot take
// collaborators; empty when it can. Collaborators work on branches of a
// GitHub repository and open the app as people it is shared with by name
// do, so its template must allow that and must not hand whoever opens it
// code that runs as the owner. Their code must not act or spend as the
// owner either: no API access, no model access.
func collaborationRefusal(app *model.App, t *model.Template) reasons.MessageCode {
	if _, _, github := model.GitHubRepo(sourceURL(app)); !github {
		return reasons.MsgCollaborationNeedsGitHub
	}
	if t == nil || model.AccessRank(model.MaxSharing(t)) < model.AccessRank(model.AccessRestricted) || model.RunsAnyCode(t) {
		return reasons.MsgCollaborationTemplate
	}
	if model.APIAccessOf(app, t) != model.APIAccessNone {
		return reasons.MsgCollaborationAPIAccess
	}
	if app.ModelAccess {
		return reasons.MsgCollaborationModelAccess
	}
	return ""
}

func sourceURL(app *model.App) string {
	if app.Source == nil {
		return ""
	}
	return app.Source.URL
}

func (s *sharing) setCollaborators(ctx context.Context, in *collaboratorsInput) (*collaboratorsOutput, error) {
	// No app's own token, not even a trusted agent's: who works on an app is
	// its owner's choice in person.
	if authn.ViaAppToken(ctx) {
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAgentBrowserOnly))
	}
	app, err := s.decided(ctx, &nameInput{Name: in.Name, Owner: in.Owner}, authz.ActManageCollaborators)
	if err != nil {
		return nil, err
	}
	if app.ParentID != "" {
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgPreviewManaged))
	}
	users := make([]string, 0, len(in.Body.Users))
	for _, u := range in.Body.Users {
		if u = strings.TrimSpace(u); u != "" && !slices.Contains(users, u) {
			users = append(users, u)
		}
	}
	added := slices.DeleteFunc(slices.Clone(users), func(u string) bool { return slices.Contains(app.Collaborators, u) })
	mergeOn := in.Body.CollaboratorsMayMerge && !app.CollaboratorsMerge
	if len(added) > 0 || mergeOn {
		if err := s.mayAdd(ctx, app, users, added); err != nil {
			return nil, err
		}
	}
	saved, err := s.ws.db.Apps().SetCollaborators(ctx, authn.Actor(ctx), app.ID, app.Version, users, in.Body.CollaboratorsMayMerge)
	switch {
	case errors.Is(err, store.ErrConflict):
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAppChanged))
	case errors.Is(err, store.ErrNotFound):
		return nil, errNotFound()
	case err != nil:
		if fe := problem.Invalid(err); fe != nil {
			return nil, fe
		}
		return nil, problem.Internal("change collaborators", err)
	}
	return s.collaborators(ctx, &saved)
}

// mayAdd checks a change that lets more people change the app's code, or
// lets them merge: only the owner makes it, on a platform with
// collaboration on, for an app that can have collaborators, served where a
// page cannot act through its visitor's session, and only for people who
// exist and are not the owner.
func (s *sharing) mayAdd(ctx context.Context, app *model.App, users, added []string) error {
	p := authn.User(ctx)
	if d := authz.Decide(p, authz.RolesOf(p, s.roles), authz.ActWidenSharing, authz.Object{App: app}); !d.Allowed {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgCollaboratorsAddOwner))
	}
	if !s.ws.cfg.Collaboration {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgCollaborationOff))
	}
	t, err := s.template(ctx, app)
	if err != nil {
		return err
	}
	if code := collaborationRefusal(app, t); code != "" {
		return problem.FieldError("users", code)
	}
	if !s.urls.AppsOnOtherHost() && !s.oneHost {
		return problem.FieldError("users", reasons.MsgShareNeedsAppsHost)
	}
	var errs []problem.Field
	for i, id := range users {
		field := "users[" + strconv.Itoa(i) + "]"
		if id == app.Owner {
			errs = append(errs, problem.Field{Name: field, Msg: reasons.Msg(reasons.MsgCollaboratorIsOwner)})
			continue
		}
		if !slices.Contains(added, id) {
			continue
		}
		if _, err := s.people.ByName(ctx, id); errors.Is(err, store.ErrNotFound) {
			errs = append(errs, problem.Field{Name: field, Msg: reasons.Msg(reasons.MsgShareTargetUnknown, id)})
		} else if err != nil {
			return problem.Internal("read identity", err)
		}
	}
	if len(errs) > 0 {
		return problem.Fields(errs...)
	}
	return nil
}
