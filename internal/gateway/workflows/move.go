package workflows

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/jobs"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

type jobOutput struct{ Body jobs.JobDetail }

type moveInput struct {
	Name string `path:"name" maxLength:"63"`
	Body struct {
		Version int64 `json:"version" minimum:"1" doc:"The version to run from now on, newer or older"`
	}
}

func (a *API) registerMove(api huma.API) {
	huma.Register(api, tagged(huma.Operation{
		OperationID: "setJobWorkflowVersion", Method: http.MethodPut, Path: "/api/jobs/{name}/workflow-version",
		Summary: "Move your installed copy to another version of its workflow, newer or older (browser session only)",
		Description: "The version's files go to their own folder, Workflows/<name>/v<N>/ (a folder already there is " +
			"kept as it is), and from the next run on the job runs that version's task there. Its name, schedule, " +
			"size, plain variables and input values stay; an input the version adds gets its default. Its secrets " +
			"and any connector calls approved for it are removed, so you give the new code its credentials again. " +
			"Read what changes first: GET /api/workflows/{id}/versions/{version}/changes?from=<current>.",
		Security: authn.SessionOnly,
		Errors:   []int{http.StatusForbidden, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusBadGateway, http.StatusServiceUnavailable},
	}), a.move)
}

func (a *API) move(ctx context.Context, in *moveInput) (*jobOutput, error) {
	if err := a.installer(ctx); err != nil {
		return nil, err
	}
	job, err := a.ownJob(ctx, in.Name)
	if err != nil {
		return nil, err
	}
	if job.Installed == nil {
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgJobNotInstalled))
	}
	w, err := a.workflow(ctx, job.Installed.Workflow)
	if err != nil {
		return nil, err
	}
	v, err := a.versionOf(ctx, w.ID, in.Body.Version)
	if err != nil {
		return nil, err
	}
	b, err := a.read(ctx, v)
	if err != nil {
		return nil, err
	}
	u := authn.User(ctx)
	folder := installFolder(w, v.Version)
	written := false
	place := func() error {
		err := a.unpack(ctx, u.ID, folder, b)
		var p *problem.Details
		if errors.As(err, &p) && p.Status == http.StatusConflict {
			// The version is in the home already, from an earlier
			// install or move: its folder is the person's and stays.
			return nil
		}
		written = err == nil
		return err
	}
	undo := func() {
		if written {
			a.removeFolder(ctx, u.ID, folder)
		}
	}
	detail, err := a.Jobs.MoveInstalled(ctx, job, model.JobInstalled{Workflow: w.ID, Version: v.Version}, folder, b.spec.Task,
		keepValues(job.Spec.Parameters, b.spec.Parameters()), place, undo)
	if err != nil {
		return nil, err
	}
	return &jobOutput{Body: detail}, nil
}

// keepValues is the new version's parameters with the installer's value of
// each input both versions have with the same type; any other keeps the
// version's default.
func keepValues(cur, next []model.JobParameter) []model.JobParameter {
	for i, p := range next {
		for _, c := range cur {
			if c.Name == p.Name && c.Type == p.Type {
				next[i].Default = c.Default
			}
		}
	}
	return next
}
