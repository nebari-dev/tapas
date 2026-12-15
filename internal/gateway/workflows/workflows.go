// Package workflows serves sharing a job: its owner publishes it as a
// workflow, an immutable version at a time, and colleagues read the
// published versions (workflows.enabled).
package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/storage"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// API serves the workflow routes. With Enabled false every route answers
// 404, saying sharing is off.
type API struct {
	DB      *store.Store
	Roles   config.Roles
	Homes   storage.Homes
	Enabled bool
}

// Workflow is a published workflow; Versions is set on GET of one.
type Workflow struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	DisplayName string                `json:"displayName"`
	Description string                `json:"description"`
	Publisher   string                `json:"publisher" doc:"Identity name of the person who published it"`
	Latest      int64                 `json:"latest" doc:"The newest version"`
	UpdatedAt   time.Time             `json:"updatedAt"`
	Versions    []WorkflowVersionView `json:"versions,omitempty" doc:"Every version, newest first, without its file"`
}

// WorkflowVersionView is one published version: what a copy of it runs. It never
// holds the publisher's variables.
type WorkflowVersionView struct {
	Version     int64                `json:"version"`
	Notes       string               `json:"notes"`
	PublishedAt time.Time            `json:"publishedAt"`
	Template    string               `json:"template"`
	Engine      string               `json:"engine"`
	Kernel      string               `json:"kernel,omitempty"`
	Command     []string             `json:"command,omitempty"`
	Parameters  []model.JobParameter `json:"parameters,omitempty"`
	Schedule    *WorkflowSchedule    `json:"schedule,omitempty" doc:"The publisher's schedule; an installed copy starts with it paused"`
	SourceName  string               `json:"sourceName,omitempty" doc:"The file the version runs; empty for a command"`
	Source      *string              `json:"source,omitempty" doc:"The file's content, on GET of one version"`
}

// WorkflowSchedule is a version's schedule.
type WorkflowSchedule struct {
	Cron     string `json:"cron"`
	TimeZone string `json:"timeZone"`
}

type publishInput struct {
	Name string `path:"name" maxLength:"63"`
	Body struct {
		Description string `json:"description,omitempty" maxLength:"2000" doc:"What the workflow does; replaces the one shown so far"`
		Notes       string `json:"notes,omitempty" maxLength:"2000" doc:"What this version changes"`
	}
}

type workflowOutput struct{ Body Workflow }

type listOutput struct {
	Body struct {
		Items []Workflow `json:"items"`
	}
}

type idInput struct {
	ID string `path:"id" maxLength:"64"`
}

type versionInput struct {
	ID      string `path:"id" maxLength:"64"`
	Version int64  `path:"version" minimum:"1"`
}

type versionOutput struct{ Body WorkflowVersionView }

// Register adds the workflow routes.
func (a *API) Register(api huma.API) {
	tagged := func(op huma.Operation) huma.Operation {
		op.Tags = []string{"workflows"}
		op.Errors = append(op.Errors, http.StatusUnauthorized, http.StatusNotFound)
		return op
	}
	huma.Register(api, tagged(huma.Operation{
		OperationID: "publishJob", Method: http.MethodPost, Path: "/api/jobs/{name}/publish",
		Summary: "Publish your job as the next version of a workflow (browser session only)",
		Description: "Only the job's owner, signed in in the browser. The version holds the job's file as it is now and " +
			"what its runs execute, never its variables or secrets. A published version never changes.",
		DefaultStatus: http.StatusCreated, Security: authn.SessionOnly,
		Errors: []int{http.StatusForbidden, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusServiceUnavailable},
	}), a.publish)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "listWorkflows", Method: http.MethodGet, Path: "/api/workflows",
		Summary: "Published workflows, most recently published first", Errors: []int{http.StatusForbidden},
	}), a.list)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getWorkflow", Method: http.MethodGet, Path: "/api/workflows/{id}",
		Summary: "A published workflow with its versions", Errors: []int{http.StatusForbidden},
	}), a.get)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getWorkflowVersion", Method: http.MethodGet, Path: "/api/workflows/{id}/versions/{version}",
		Summary: "One version of a workflow, with its file", Errors: []int{http.StatusForbidden},
	}), a.version)
}

func (a *API) on() error {
	if !a.Enabled {
		return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgWorkflowsOff))
	}
	return nil
}

func errNotFound() error {
	return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgWorkflowNotFound))
}

// reader checks the caller may read workflows: whoever may create jobs.
func (a *API) reader(ctx context.Context) error {
	if err := a.on(); err != nil {
		return err
	}
	u := authn.User(ctx)
	if d := authz.Decide(u, authz.RolesOf(u, a.Roles), authz.ActCreateJob, authz.Object{}); !d.Allowed {
		return problem.New(http.StatusForbidden, reasons.Msg(d.Code))
	}
	return nil
}

// publish adds the next version of the caller's own job name. The job is
// looked up as the caller's only: no ?owner=, so not even a platform admin
// publishes someone else's.
func (a *API) publish(ctx context.Context, in *publishInput) (*workflowOutput, error) {
	if err := a.on(); err != nil {
		return nil, err
	}
	if err := authn.NoTokens(ctx); err != nil {
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgWorkflowSessionOnly))
	}
	if err := a.reader(ctx); err != nil {
		return nil, err
	}
	u := authn.User(ctx)
	job, err := a.DB.Jobs().GetByOwnerName(ctx, u.ID, in.Name)
	switch {
	case errors.Is(err, store.ErrNotFound) || err == nil && !job.DeletedAt.IsZero():
		return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgJobNotFound))
	case err != nil:
		return nil, problem.Internal("read job", err)
	}
	if d := authz.Decide(u, authz.RolesOf(u, a.Roles), authz.ActManageJob, authz.Object{Job: &job}); !d.Allowed || d.Via != "owner" {
		return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgJobNotFound))
	}
	switch {
	case job.Spec.Environment != nil:
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowEnvironment))
	case job.MadeBy != "":
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowAgentMade))
	case job.Spec.Template == model.BackupTemplate:
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowBackup))
	}
	v := model.WorkflowVersion{Spec: job.Spec, Notes: in.Body.Notes}
	v.Spec.Env = nil
	if p := job.Spec.Source.Path; p != "" {
		if v.Source, err = a.read(ctx, u.ID, p); err != nil {
			return nil, err
		}
		v.SourceName = path.Base(p)
		if path.Ext(v.SourceName) == ".ipynb" {
			if v.Source, err = withoutOutputs(v.Source); err != nil {
				return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowNotebookInvalid))
			}
		}
		v.Spec.Source.Path = v.SourceName
	}
	display := job.Spec.DisplayName
	if display == "" {
		display = job.Name
	}
	wf := model.Workflow{Publisher: u.ID, Name: job.Name, DisplayName: display, Description: in.Body.Description}
	saved, err := a.DB.Workflows().Publish(ctx, authn.Actor(ctx), wf, v)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgJobChanged))
		}
		return nil, problem.Invalid(err)
	}
	stored, err := a.DB.Workflows().Get(ctx, saved.WorkflowID)
	if err != nil {
		return nil, problem.Internal("read workflow", err)
	}
	return &workflowOutput{Body: view(stored)}, nil
}

// read is the content of the file p in the person's home, at most
// model.MaxWorkflowSource bytes.
func (a *API) read(ctx context.Context, person, p string) ([]byte, error) {
	if a.Homes == nil {
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowSourceMissing, p))
	}
	r, info, err := a.Homes.Open(ctx, person, p)
	switch {
	case errors.Is(err, files.ErrHomeStarting):
		return nil, problem.Unavailable()
	case err != nil:
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowSourceMissing, p))
	}
	defer r.Close()
	tooLarge := problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowSourceTooLarge, model.MaxWorkflowSource))
	if info.Size > model.MaxWorkflowSource {
		return nil, tooLarge
	}
	data, err := io.ReadAll(io.LimitReader(r, model.MaxWorkflowSource+1))
	if err != nil {
		return nil, problem.Internal("read job file", err)
	}
	if len(data) > model.MaxWorkflowSource {
		return nil, tooLarge
	}
	return data, nil
}

// withoutOutputs is the notebook nb with every code cell's outputs and
// execution count cleared: a run's outputs may hold data or printed tokens
// of the publisher's. The code and every other field are kept.
func withoutOutputs(nb []byte) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(nb, &doc); err != nil {
		return nil, err
	}
	var cells []map[string]json.RawMessage
	if err := json.Unmarshal(doc["cells"], &cells); err != nil {
		return nil, err
	}
	for _, c := range cells {
		if string(c["cell_type"]) == `"code"` {
			c["outputs"], c["execution_count"] = json.RawMessage(`[]`), json.RawMessage(`null`)
		}
	}
	b, err := json.Marshal(cells)
	if err != nil {
		return nil, err
	}
	doc["cells"] = b
	return json.Marshal(doc)
}

func (a *API) list(ctx context.Context, _ *struct{}) (*listOutput, error) {
	if err := a.reader(ctx); err != nil {
		return nil, err
	}
	all, err := a.DB.Workflows().List(ctx)
	if err != nil {
		return nil, problem.Internal("list workflows", err)
	}
	out := &listOutput{}
	out.Body.Items = make([]Workflow, 0, len(all))
	for _, w := range all {
		out.Body.Items = append(out.Body.Items, view(w))
	}
	return out, nil
}

func (a *API) get(ctx context.Context, in *idInput) (*workflowOutput, error) {
	if err := a.reader(ctx); err != nil {
		return nil, err
	}
	w, err := a.DB.Workflows().Get(ctx, in.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, errNotFound()
	case err != nil:
		return nil, problem.Internal("read workflow", err)
	}
	versions, err := a.DB.Workflows().Versions(ctx, w.ID)
	if err != nil {
		return nil, problem.Internal("list workflow versions", err)
	}
	out := &workflowOutput{Body: view(w)}
	for _, v := range versions {
		out.Body.Versions = append(out.Body.Versions, versionView(v))
	}
	return out, nil
}

func (a *API) version(ctx context.Context, in *versionInput) (*versionOutput, error) {
	if err := a.reader(ctx); err != nil {
		return nil, err
	}
	v, err := a.DB.Workflows().Version(ctx, in.ID, in.Version)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, errNotFound()
	case err != nil:
		return nil, problem.Internal("read workflow version", err)
	}
	out := &versionOutput{Body: versionView(v)}
	if v.SourceName != "" {
		src := string(v.Source)
		out.Body.Source = &src
	}
	return out, nil
}

func view(w model.Workflow) Workflow {
	return Workflow{
		ID: w.ID, Name: w.Name, DisplayName: w.DisplayName, Description: w.Description, Publisher: w.Publisher,
		Latest: w.Latest, UpdatedAt: w.UpdatedAt.UTC(),
	}
}

func versionView(v model.WorkflowVersion) WorkflowVersionView {
	out := WorkflowVersionView{
		Version: v.Version, Notes: v.Notes, PublishedAt: v.PublishedAt.UTC(), Template: v.Spec.Template,
		Engine: v.Spec.Engine, Kernel: v.Spec.Kernel, Command: v.Spec.Command, Parameters: v.Spec.Parameters,
		SourceName: v.SourceName,
	}
	if sc := v.Spec.Schedule; sc != nil {
		out.Schedule = &WorkflowSchedule{Cron: sc.Cron, TimeZone: sc.TimeZone}
	}
	return out
}
