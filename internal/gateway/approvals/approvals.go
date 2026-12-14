// Package approvals serves the approvals API apps call to ask people for a
// business decision (internal/approvals): an app's own token creates, reads
// and withdraws its requests; people list what waits for them and decide
// in the browser.
package approvals

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/approvals"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// Apps finds an app by its object name; *store.Apps satisfies it.
type Apps interface {
	GetByObjectName(ctx context.Context, objectName string) (model.App, error)
}

// API serves /api/approval-requests.
type API struct {
	Service *approvals.Service
	Apps    Apps
}

type createInput struct {
	Body approvals.NewApprovalRequest
}

type idInput struct {
	ID string `path:"id" maxLength:"64"`
}

type decideInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		Decision string `json:"decision" enum:"approve,decline"`
		Comment  string `json:"comment,omitempty" maxLength:"2000" doc:"Optional; the app and the other approvers read it"`
	}
}

type requestOutput struct{ Body approvals.ApprovalRequest }

// Register adds the routes.
func (a *API) Register(api huma.API) {
	tag := []string{"approvals"}
	route := authn.ApprovalRequestsRoute
	huma.Register(api, huma.Operation{
		OperationID: "createApprovalRequest", Method: http.MethodPost, Path: route,
		Summary:     "Ask people for a decision, in steps (an app's own token only)",
		Description: "Each step is decided by any one of its approvers; a turn-down ends the request. Poll the request, or name a callbackPath on the app to be nudged after every change.",
		Tags:        tag, DefaultStatus: http.StatusCreated,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusUnprocessableEntity, http.StatusTooManyRequests},
	}, func(ctx context.Context, in *createInput) (*requestOutput, error) {
		app, err := a.callingApp(ctx)
		if err != nil {
			return nil, err
		}
		r, err := a.Service.Create(ctx, authn.Actor(ctx), app, in.Body)
		if err != nil {
			return nil, requestError(r, err)
		}
		return &requestOutput{Body: r}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listApprovalRequests", Method: http.MethodGet, Path: route,
		Summary: "Apps' requests waiting for your decision now, oldest first; not for an app's or job's own token", Tags: tag,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []approvals.ApprovalRequest }, error) {
		if tok, ok := authn.APIToken(ctx); ok && tok.Workload() {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgApprovalPersonOnly))
		}
		list, err := a.Service.Waiting(ctx, authn.User(ctx))
		if err != nil {
			return nil, problem.Internal("list approval requests", err)
		}
		return &struct{ Body []approvals.ApprovalRequest }{Body: list}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getApprovalRequest", Method: http.MethodGet, Path: route + "/{id}",
		Summary: "An approval request and its decisions: for the app that asked and the people it names", Tags: tag,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound},
	}, func(ctx context.Context, in *idInput) (*requestOutput, error) {
		var r approvals.ApprovalRequest
		var err error
		switch tok, ok := authn.APIToken(ctx); {
		case ok && tok.App != nil:
			var app approvals.App
			if app, err = a.callingApp(ctx); err == nil {
				r, err = a.Service.ForApp(ctx, app, in.ID)
			}
		case ok && tok.Workload():
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgApprovalPersonOnly))
		default:
			r, err = a.Service.ForPerson(ctx, authn.User(ctx), in.ID)
		}
		if err != nil {
			return nil, requestError(r, err)
		}
		return &requestOutput{Body: r}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "decideApprovalRequest", Method: http.MethodPost, Path: route + "/{id}/decide",
		Summary: "Approve or turn down the step waiting for you (browser session only)", Tags: tag, Security: authn.SessionOnly,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, in *decideInput) (*requestOutput, error) {
		if authn.ViaToken(ctx) {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgApprovalSessionOnly))
		}
		r, err := a.Service.Decide(ctx, authn.User(ctx), in.ID, in.Body.Decision == approvals.Approve, in.Body.Comment)
		if err != nil {
			return nil, requestError(r, err)
		}
		return &requestOutput{Body: r}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cancelApprovalRequest", Method: http.MethodPost, Path: route + "/{id}/cancel",
		Summary: "Withdraw a pending request (the app that asked, with its own token)", Tags: tag,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict},
	}, func(ctx context.Context, in *idInput) (*requestOutput, error) {
		app, err := a.callingApp(ctx)
		if err != nil {
			return nil, err
		}
		r, err := a.Service.Cancel(ctx, authn.Actor(ctx), app, in.ID)
		if err != nil {
			return nil, requestError(r, err)
		}
		return &requestOutput{Body: r}, nil
	})
}

// callingApp is the app whose own token the request came with. Any other
// caller is refused, a coding agent's token too: an agent proposes plans.
func (a *API) callingApp(ctx context.Context) (approvals.App, error) {
	tok, ok := authn.APIToken(ctx)
	if !ok || tok.App == nil {
		return approvals.App{}, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgApprovalAppTokenOnly))
	}
	if authn.AgentCapsOf(ctx) != (authn.AgentCaps{}) {
		return approvals.App{}, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgApprovalNotForAgents))
	}
	out := approvals.App{Namespace: tok.App.Namespace, Name: tok.App.Name, Short: tok.App.Short, Owner: tok.Owner}
	// The display name is for people to read; the token names the app.
	if app, err := a.Apps.GetByObjectName(ctx, tok.App.Name); err == nil && app.Namespace == tok.App.Namespace {
		out.DisplayName = app.DisplayName
	}
	return out, nil
}

// requestError maps the service's errors to catalog answers.
func requestError(r approvals.ApprovalRequest, err error) error {
	var bad *approvals.InvalidError
	switch {
	case errors.As(err, &bad):
		return problem.FieldError(bad.Field, bad.Code, bad.Args...)
	case errors.Is(err, approvals.ErrNotFound):
		return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgApprovalNotFound))
	case errors.Is(err, approvals.ErrDone):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgApprovalDone, stateWords(r.State)))
	case errors.Is(err, approvals.ErrStepDecided):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgApprovalStepDecided, r.Step+1, len(r.Steps)))
	case errors.Is(err, approvals.ErrNotYourTurn):
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgApprovalNotYourTurn))
	case errors.Is(err, approvals.ErrOwnRequest):
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgApprovalOwnRequest))
	case errors.Is(err, approvals.ErrTooMany):
		return problem.New(http.StatusTooManyRequests, reasons.Msg(reasons.MsgApprovalTooMany))
	case errors.Is(err, approvals.ErrDecidedAStep):
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgApprovalDecidedAStep))
	}
	return problem.Internal("approval request", err)
}

func stateWords(state string) string {
	switch state {
	case approvals.Approved:
		return reasons.Msg(reasons.MsgApprovalStateApproved)
	case approvals.Declined:
		return reasons.Msg(reasons.MsgApprovalStateDeclined)
	case approvals.Cancelled:
		return reasons.Msg(reasons.MsgApprovalStateCancel)
	}
	return reasons.Msg(reasons.MsgApprovalStateExpired)
}
