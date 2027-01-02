package appcalls

import (
	"context"
	"errors"
	"net/http"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// Writer reads and writes the app of an app-connectors plan for the person
// in ctx (broker.AppWriter): their own app by its short name, never
// another's.
type Writer struct {
	DB *store.Store
	// User and Actor are who the request in ctx comes from; nil is
	// authn.User and authn.Actor.
	User  func(context.Context) authz.Principal
	Actor func(context.Context) model.Actor
}

func (w *Writer) user(ctx context.Context) authz.Principal {
	if w.User != nil {
		return w.User(ctx)
	}
	return authn.User(ctx)
}

func (w *Writer) actor(ctx context.Context) model.Actor {
	if w.Actor != nil {
		return w.Actor(ctx)
	}
	return authn.Actor(ctx)
}

// PlanApp reads the caller's own app target and its owner's email now; an
// app that is not theirs, or deleted, is 404.
func (w *Writer) PlanApp(ctx context.Context, target string) (connectors.AppPlanned, error) {
	app, err := w.app(ctx, target)
	if err != nil {
		return connectors.AppPlanned{}, err
	}
	return w.planned(ctx, &app)
}

func (w *Writer) app(ctx context.Context, target string) (model.App, error) {
	app, err := w.DB.Apps().GetByOwnerName(ctx, w.user(ctx).ID, target)
	switch {
	case errors.Is(err, store.ErrNotFound) || err == nil && !app.DeletedAt.IsZero():
		return model.App{}, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgAppNotFound))
	case err != nil:
		return model.App{}, problem.Internal("read an app for its connector plan", err)
	}
	return app, nil
}

func (w *Writer) planned(ctx context.Context, app *model.App) (connectors.AppPlanned, error) {
	email := ""
	switch owner, err := w.DB.People(store.IDRange{}).ByName(ctx, app.Owner); {
	case err == nil:
		email = owner.Email
	case !errors.Is(err, store.ErrNotFound):
		return connectors.AppPlanned{}, problem.Internal("read an app's owner for its connector plan", err)
	}
	return connectors.AppPlanned{
		ID: app.ID, Name: app.Name, DisplayName: app.DisplayName, Owner: app.Owner, OwnerEmail: email,
		RunsDigest: app.RunsDigest(), OthersCode: model.RunsOthersCode(app) || app.ParentID != "",
	}, nil
}

// ApplyApp writes c as the grant of the caller's app target while it is
// still the app pin names, at the version just read: otherwise 409 and
// nothing is written.
func (w *Writer) ApplyApp(ctx context.Context, target string, pin connectors.AppPin, c model.AppConnectors) error {
	app, err := w.app(ctx, target)
	if err != nil {
		return err
	}
	planned, err := w.planned(ctx, &app)
	if err != nil {
		return err
	}
	if planned.Pin() != pin {
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAppPlanChanged))
	}
	switch _, err := w.DB.Apps().GrantConnectors(ctx, w.actor(ctx), app.ID, app.Version, c); {
	case errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrNotFound):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAppPlanChanged))
	case err != nil:
		return problem.Internal("write an app's connector grant", err)
	}
	return nil
}
