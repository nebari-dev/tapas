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

// EditorsView is who besides the owner changes an app's code, and what
// the caller may do about it.
type EditorsView struct {
	// Enabled is the platform's switch (source.editing.enabled).
	Enabled bool     `json:"enabled"`
	Editors []Person `json:"editors"`
	// EditorsCanPublish lets every editor publish a draft to the live
	// app; off, only the owner publishes.
	EditorsCanPublish bool `json:"editorsCanPublish"`
	// CanManage is whether the caller may take editors away (authz
	// ManageEditors); CanAdd whether they may also add people and let
	// editors publish (the owner only).
	CanManage bool `json:"canManage"`
	CanAdd    bool `json:"canAdd"`
	// CanPublish is whether the caller may publish a draft (authz Publish).
	CanPublish bool `json:"canPublish"`
	// Refusal says why this app cannot take editors; empty when it can.
	Refusal string `json:"refusal,omitempty"`
	// NoHome and PublishRisk are the sentences to show with the list and with
	// the publish switch.
	NoHome      string `json:"noHome"`
	PublishRisk string `json:"publishRisk"`
}

type editorsOutput struct{ Body EditorsView }

type editorsInput struct {
	Name  string `path:"name" maxLength:"63"`
	Owner string `query:"owner" maxLength:"253" doc:"Identity name of the app's owner; default the caller"`
	Body  struct {
		Users             []string `json:"users" maxItems:"50" doc:"Identity names of the editors: the whole list"`
		EditorsCanPublish bool     `json:"editorsCanPublish" doc:"Let every editor publish a draft to the live app"`
	}
}

func (s *sharing) registerEditors(api huma.API) {
	tagged := func(op huma.Operation) huma.Operation {
		op.Tags = []string{"editors"}
		op.Errors = append(op.Errors, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound)
		return op
	}
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getEditors", Method: http.MethodGet, Path: "/api/workspaces/{name}/editors",
		Summary: "Who can edit an app besides its owner",
	}), func(ctx context.Context, in *nameInput) (*editorsOutput, error) {
		app, err := s.decided(ctx, in, authz.ActChangeCode)
		if err != nil {
			return nil, err
		}
		return s.editors(ctx, app)
	})
	huma.Register(api, tagged(huma.Operation{
		OperationID: "setEditors", Method: http.MethodPut, Path: "/api/workspaces/{name}/editors",
		Summary: "Change who can edit an app, and whether editors publish",
		Description: "The whole list. Only the owner adds people or lets editors publish; a platform admin " +
			"may also take people away and stop their publishing. In the browser or with a personal token only.",
		Errors: []int{http.StatusConflict, http.StatusUnprocessableEntity},
	}), s.setEditors)
	s.registerDrafts(api)
	s.registerPublish(api)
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

func (s *sharing) editors(ctx context.Context, app *model.App) (*editorsOutput, error) {
	p := authn.User(ctx)
	roles := authz.RolesOf(p, s.roles)
	may := func(act authz.Action) bool { return authz.Decide(p, roles, act, authz.Object{App: app}).Allowed }
	v := EditorsView{
		Enabled: s.ws.cfg.Editing, Editors: []Person{}, EditorsCanPublish: app.EditorsPublish,
		CanManage: may(authz.ActManageEditors), CanAdd: may(authz.ActWidenSharing), CanPublish: may(authz.ActPublish),
		NoHome: reasons.Msg(reasons.MsgEditorsNoHome), PublishRisk: reasons.Msg(reasons.MsgEditorsPublishRisk),
	}
	t, err := s.template(ctx, app)
	if err != nil {
		return nil, err
	}
	if code := s.editingRefusal(app, t); code != "" {
		v.Refusal = reasons.Msg(code)
	}
	for _, id := range app.Editors {
		person, err := s.person(ctx, id)
		if err != nil {
			return nil, err
		}
		if !v.CanManage {
			// Editors know each other by name; addresses are the owner's to see.
			person.Email = ""
		}
		v.Editors = append(v.Editors, person)
	}
	return &editorsOutput{Body: v}, nil
}

// editingRefusal is why app, from template t, cannot be shared for
// editing; empty when it can. Apps must each have an origin of their own
// (subdomains), and Tapas must keep the app's code (editors change it in
// drafts there). Editors open the app as people it is shared with by name
// do, so its template must allow that and must not hand whoever opens it
// code that runs as the owner. Their code must not act or spend as the
// owner either: no API access, model access or Nebi sign-in.
func (s *sharing) editingRefusal(app *model.App, t *model.Template) reasons.MessageCode {
	// Where apps share an origin, a page of the app could act as whoever
	// opens it with code an editor wrote.
	if s.ws.Origin().Shared {
		return reasons.MsgEditingOwnOrigin
	}
	if app.Source != nil && !app.Source.Managed {
		// Its code is changed where it lives; Tapas cannot take it over.
		return reasons.MsgEditingOutsideRepo
	}
	if app.Source == nil {
		return reasons.MsgEditingNeedsTapasCode
	}
	return editableRefusal(app, t)
}

// editableRefusal is why app, from template t, cannot run code someone
// other than its owner wrote; empty when it can. Its template must let it be
// shared with named people and must not hand whoever opens it code that runs
// as the owner, and it must not act or spend as the owner: no API access,
// model access or Nebi sign-in.
func editableRefusal(app *model.App, t *model.Template) reasons.MessageCode {
	if t == nil || model.AccessRank(model.MaxSharing(t)) < model.AccessRank(model.AccessRestricted) || model.RunsAnyCode(t) {
		return reasons.MsgEditingTemplate
	}
	if model.APIAccessOf(app, t) != model.APIAccessNone {
		return reasons.MsgEditingAPIAccess
	}
	if app.ModelAccess {
		return reasons.MsgEditingModelAccess
	}
	if model.NebiTokenFor(app, t) {
		return reasons.MsgEditingNebi
	}
	return ""
}

func (s *sharing) setEditors(ctx context.Context, in *editorsInput) (*editorsOutput, error) {
	if err := refuseAppTokens(ctx); err != nil {
		return nil, err
	}
	app, err := s.decided(ctx, &nameInput{Name: in.Name, Owner: in.Owner}, authz.ActManageEditors)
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
	added := slices.DeleteFunc(slices.Clone(users), func(u string) bool { return slices.Contains(app.Editors, u) })
	publishOn := in.Body.EditorsCanPublish && !app.EditorsPublish
	if len(added) > 0 || publishOn {
		if err := s.mayAdd(ctx, app, users, added); err != nil {
			return nil, err
		}
	}
	saved, err := s.ws.db.Apps().SetEditors(ctx, authn.Actor(ctx), app.ID, app.Version, users, in.Body.EditorsCanPublish)
	switch {
	case errors.Is(err, store.ErrConflict):
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAppChanged))
	case errors.Is(err, store.ErrNotFound):
		return nil, errNotFound()
	case err != nil:
		if fe := problem.Invalid(err); fe != nil {
			return nil, fe
		}
		return nil, problem.Internal("change editors", err)
	}
	return s.editors(ctx, &saved)
}

// mayAdd checks a change that lets more people change the app's code, or
// lets them publish: only the owner makes it, on a platform with
// editing on, for an app that can have editors, served where a
// page cannot act through its visitor's session, and only for people who
// exist and are not the owner.
func (s *sharing) mayAdd(ctx context.Context, app *model.App, users, added []string) error {
	p := authn.User(ctx)
	if d := authz.Decide(p, authz.RolesOf(p, s.roles), authz.ActWidenSharing, authz.Object{App: app}); !d.Allowed {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgEditorsAddOwner))
	}
	if !s.ws.cfg.Editing {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgEditingOff))
	}
	t, err := s.template(ctx, app)
	if err != nil {
		return err
	}
	if code := s.editingRefusal(app, t); code != "" {
		return problem.FieldError("users", code)
	}
	var errs []problem.Field
	for i, id := range users {
		field := "users[" + strconv.Itoa(i) + "]"
		if id == app.Owner {
			errs = append(errs, problem.Field{Name: field, Msg: reasons.Msg(reasons.MsgEditorIsOwner)})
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
