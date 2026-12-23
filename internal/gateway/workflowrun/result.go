package workflowrun

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

type resultInput struct {
	Run  string `header:"Tapas-Run" maxLength:"64" doc:"The run, as the agent helper beside it names it; the helper sets it, a client cannot"`
	Body struct {
		Text string `json:"text" minLength:"1" maxLength:"500" doc:"The one line people see for this run, in plain words"`
	}
}

type resultOutput struct {
	Body struct {
		Result string `json:"result"`
	}
}

func (a *API) registerResult(api huma.API, run func(huma.Operation) huma.Operation) {
	huma.Register(api, run(huma.Operation{
		OperationID: "setRunResult", Method: http.MethodPut, Path: token.RunRoute + "/result",
		Summary:     "Set the one line people see for this run (a workflow run only)",
		Description: "Activity and the run's page show it as the run's line, in place of its agent's last words. The last write wins.",
		Errors:      []int{http.StatusUnprocessableEntity},
	}), a.setResult)
}

func (a *API) setResult(ctx context.Context, in *resultInput) (*resultOutput, error) {
	_, run, err := a.caller(ctx, in.Run)
	if err != nil {
		return nil, err
	}
	if run == "" {
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgRunResultNoRun))
	}
	if err := model.ValidRunResult(in.Body.Text); err != nil {
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgRunResultInvalid, err.Error()))
	}
	switch err := a.DB.Jobs().SetRunResult(ctx, run, in.Body.Text); {
	case errors.Is(err, store.ErrNotFound):
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgRunNotOfJob))
	case err != nil:
		return nil, problem.Internal("set the run's result", err)
	}
	out := &resultOutput{}
	out.Body.Result = in.Body.Text
	return out, nil
}
