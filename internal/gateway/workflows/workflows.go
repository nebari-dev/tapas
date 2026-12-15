// Package workflows serves sharing a job: its owner publishes it as a
// workflow, an immutable version at a time, and colleagues read the
// published versions (workflows.enabled).
package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/jobs"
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
	// Jobs makes and changes the installed copies, with the jobs routes'
	// checks.
	Jobs *jobs.API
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

type installInput struct {
	ID string `path:"id" maxLength:"64"`
	// A pointer makes the body optional.
	Body *struct {
		Version     int64  `json:"version,omitempty" minimum:"1" doc:"The version to install; default the newest"`
		DisplayName string `json:"displayName,omitempty" maxLength:"100" doc:"The copy's name; default the workflow's"`
	}
}

type versionChangeInput struct {
	Name string `path:"name" maxLength:"63"`
	Body struct {
		Version int64 `json:"version" minimum:"1" doc:"The version to run from now on, newer or older"`
	}
}

type jobOutput struct{ Body jobs.JobDetail }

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
		OperationID: "installWorkflow", Method: http.MethodPost, Path: "/api/workflows/{id}/install",
		Summary: "Install your own copy of a workflow version as a job (browser session only)",
		Description: "The copy is your job: its runs use your account, your secrets, your connected accounts and your " +
			"model allowance, never the publisher's, and its code can read and change your home folder and reach the " +
			"network as any of your jobs can. It gets no variables and no connector calls; its schedule starts " +
			"paused. A version whose template gives runs an API token is refused. A newer version reaches it only " +
			"when you move it (PUT /api/jobs/{name}/workflow-version).",
		DefaultStatus: http.StatusCreated, Security: authn.SessionOnly,
		Errors: []int{http.StatusForbidden, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusServiceUnavailable},
	}), a.install)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "setJobWorkflowVersion", Method: http.MethodPut, Path: "/api/jobs/{name}/workflow-version",
		Summary: "Move your installed copy to another version of its workflow, newer or older (browser session only)",
		Description: "From the next run on the job runs that version. Its plain variables and size stay; its secrets and " +
			"any connector calls approved for it are removed and its schedule pauses, so you give the new code its " +
			"credentials again.",
		Security: authn.SessionOnly,
		Errors:   []int{http.StatusForbidden, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusServiceUnavailable},
	}), a.setVersion)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "deleteWorkflow", Method: http.MethodDelete, Path: "/api/workflows/{id}",
		Summary: "Withdraw a workflow you published, with every version (browser session only)",
		Description: "Only its publisher or a platform admin, signed in in the browser. Nobody can read or install it " +
			"afterwards; copies already installed stay their owners' jobs.",
		DefaultStatus: http.StatusNoContent, Security: authn.SessionOnly, Errors: []int{http.StatusForbidden},
	}), a.withdraw)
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

// session refuses any API token: installing and moving a copy are the
// person's own choice in the browser.
func (a *API) session(ctx context.Context) error {
	if err := a.on(); err != nil {
		return err
	}
	if authn.NoTokens(ctx) != nil {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgWorkflowSessionOnly))
	}
	return nil
}

// install makes the caller's copy of a version: a job of theirs whose file
// is written to their home under Workflows/<name>/v<N>/.
func (a *API) install(ctx context.Context, in *installInput) (*jobOutput, error) {
	if err := a.session(ctx); err != nil {
		return nil, err
	}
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
	version, display := w.Latest, w.DisplayName
	if in.Body != nil {
		if in.Body.Version != 0 {
			version = in.Body.Version
		}
		if in.Body.DisplayName != "" {
			display = in.Body.DisplayName
		}
	}
	v, err := a.versionOf(ctx, w.ID, version)
	if err != nil {
		return nil, err
	}
	spec := v.Spec
	if sc := spec.Schedule; sc != nil {
		paused := *sc
		paused.Paused = true
		spec.Schedule = &paused
	}
	u := authn.User(ctx)
	detail, err := a.Jobs.CreateInstalled(ctx, display, spec, model.JobInstalled{Workflow: w.ID, Version: v.Version}, func(job *model.Job) error {
		p, err := a.place(ctx, u.ID, w, v)
		job.Spec.Source.Path = p
		return err
	})
	if err != nil {
		return nil, err
	}
	return &jobOutput{Body: detail}, nil
}

// setVersion moves the caller's own installed copy to another version.
func (a *API) setVersion(ctx context.Context, in *versionChangeInput) (*jobOutput, error) {
	if err := a.session(ctx); err != nil {
		return nil, err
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
	if job.Installed == nil {
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgJobNotInstalled))
	}
	w, err := a.DB.Workflows().Get(ctx, job.Installed.Workflow)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, errNotFound()
	case err != nil:
		return nil, problem.Internal("read workflow", err)
	}
	v, err := a.versionOf(ctx, w.ID, in.Body.Version)
	if err != nil {
		return nil, err
	}
	spec, _, err := a.Jobs.InstallSpec(ctx, v.Spec)
	if err != nil {
		return nil, err
	}
	p, err := a.place(ctx, u.ID, w, v)
	if err != nil {
		return nil, err
	}
	saved, err := a.DB.Jobs().InstallVersion(ctx, authn.Actor(ctx), job.ID, job.Version, model.JobInstalled{Workflow: w.ID, Version: v.Version},
		func(j *model.Job) error {
			j.Spec = withVersion(j.Spec, spec, p)
			return nil
		})
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgJobNotFound))
	case errors.Is(err, store.ErrConflict):
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgJobChanged))
	case err != nil:
		return nil, a.Jobs.SaveError(err)
	}
	detail, err := a.Jobs.Detail(ctx, &saved)
	if err != nil {
		return nil, err
	}
	return &jobOutput{Body: detail}, nil
}

// withVersion is the spec cur gets from a version's spec v, its file at
// source: what runs comes from v; the name, variables, history and
// notifications stay the owner's. The schedule's times come from v, paused
// until the owner resumes it for the new code.
func withVersion(cur, v model.JobSpec, source string) model.JobSpec {
	next := v
	next.Source.Path = source
	next.DisplayName, next.Env, next.Environment = cur.DisplayName, cur.Env, cur.Environment
	next.History, next.Notify = cur.History, cur.Notify
	if sc := v.Schedule; sc != nil {
		kept := *sc
		kept.Paused = true
		next.Schedule = &kept
	}
	return next
}

// versionOf reads one version, 404 when missing.
func (a *API) versionOf(ctx context.Context, id string, version int64) (model.WorkflowVersion, error) {
	v, err := a.DB.Workflows().Version(ctx, id, version)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return model.WorkflowVersion{}, errNotFound()
	case err != nil:
		return model.WorkflowVersion{}, problem.Internal("read workflow version", err)
	}
	return v, nil
}

// place writes version v's file into person's home under
// Workflows/<name>/v<N>/, never over anything, and answers its path; ""
// for a version with no file.
func (a *API) place(ctx context.Context, person string, w model.Workflow, v model.WorkflowVersion) (string, error) {
	if v.SourceName == "" {
		return "", nil
	}
	if a.Homes == nil {
		return "", problem.Unavailable()
	}
	dir := path.Join("Workflows", w.Name, "v"+strconv.FormatInt(v.Version, 10))
	got, err := a.Homes.Put(ctx, person, dir, v.SourceName, bytes.NewReader(v.Source), model.MaxWorkflowSource)
	switch {
	case errors.Is(err, files.ErrHomeStarting):
		return "", problem.Unavailable()
	case errors.Is(err, files.ErrNoSpace):
		return "", problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowNoSpace))
	case err != nil:
		return "", problem.Internal("write workflow file", err)
	}
	return path.Join(dir, got), nil
}

// withdraw deletes a workflow, for its publisher or a platform admin.
func (a *API) withdraw(ctx context.Context, in *idInput) (*struct{}, error) {
	if err := a.session(ctx); err != nil {
		return nil, err
	}
	w, err := a.DB.Workflows().Get(ctx, in.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, errNotFound()
	case err != nil:
		return nil, problem.Internal("read workflow", err)
	}
	u := authn.User(ctx)
	if w.Publisher != u.ID && !slices.Contains(authz.RolesOf(u, a.Roles), authz.RolePlatformAdmin) {
		return nil, errNotFound()
	}
	if err := a.DB.Workflows().Delete(ctx, authn.Actor(ctx), w.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, problem.Internal("delete workflow", err)
	}
	return nil, nil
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
