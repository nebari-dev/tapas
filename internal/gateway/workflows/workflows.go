// Package workflows serves sharing a workflow folder: the owner of a job
// that runs one (engine workflow) publishes the folder, an immutable
// version at a time, to the workflow registry in Nebi's bundle layout, and
// colleagues read the published versions (workflows.enabled).
package workflows

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/storage"
	"github.com/nebari-dev/javo/internal/jobs/engines/workflow"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workflowbundle"
)

// API serves the workflow routes. With Enabled false every route answers
// 404, saying sharing is off.
type API struct {
	DB       *store.Store
	Roles    config.Roles
	Homes    storage.Homes
	Enabled  bool
	Registry workflowbundle.Registry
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
	Versions    []WorkflowVersionView `json:"versions,omitempty" doc:"Every version, newest first"`
}

// WorkflowVersionView is one published version: where it is, pinned by
// digest, and what its folder holds. It never holds the publisher's
// variables, schedule or secrets: those were never in the folder.
type WorkflowVersionView struct {
	Version     int64                `json:"version"`
	Notes       string               `json:"notes"`
	PublishedAt time.Time            `json:"publishedAt"`
	Template    string               `json:"template" doc:"The template the publisher ran it with"`
	Ref         string               `json:"ref" doc:"repository@digest: what every install pulls"`
	Digest      string               `json:"digest" doc:"The version's manifest digest"`
	Kind        string               `json:"kind" enum:"script,agent" doc:"script runs fixed code; agent gives the template's coding agent a prompt"`
	Run         []string             `json:"run,omitempty" doc:"A script workflow's command"`
	Prompt      string               `json:"prompt,omitempty" doc:"An agent workflow's task"`
	Inputs      []model.JobParameter `json:"inputs,omitempty"`
	Triggers    []string             `json:"triggers"`
	Connectors  []string             `json:"connectors,omitempty" doc:"The connector calls it asks for; installing grants none"`
	Model       bool                 `json:"model,omitempty"`
	Files       []model.WorkflowFile `json:"files"`
	Size        int64                `json:"size"`
	Skill       string               `json:"skill,omitempty" doc:"Its SKILL.md, on GET of one version"`
}

type publishInput struct {
	Name string `path:"name" maxLength:"63"`
	Body struct {
		Notes string `json:"notes,omitempty" maxLength:"2000" doc:"What this version changes"`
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
		Summary: "Publish your job's workflow folder as the next version of a workflow (browser session only)",
		Description: "Only the job's owner, signed in in the browser, of a job with engine workflow. The folder as it is now " +
			"(SKILL.md, workflow.yaml, pixi.toml, pixi.lock and its other files; never .pixi, .git or .env) is pushed to the " +
			"workflow registry as a Nebi bundle; the version is its digest. The job's variables, secrets and schedule are " +
			"never part of it. A published version never changes.",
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
		Summary: "One version of a workflow, with its SKILL.md", Errors: []int{http.StatusForbidden},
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
	case job.Spec.Engine != workflow.ID:
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowNotAFolder))
	case job.MadeBy != "":
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowAgentMade))
	case job.Spec.Template == model.BackupTemplate:
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowBackup))
	}
	folder, err := a.readFolder(ctx, u.ID, job.Spec.Source.Path)
	if err != nil {
		return nil, err
	}
	content, err := folder.Check()
	if err != nil {
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowFolderInvalid, err.Error()))
	}
	switch latest, err := a.DB.Workflows().Latest(ctx, u.ID, content.Name); {
	case err == nil && latest.Content.ContentDigest == content.ContentDigest:
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgWorkflowUnchanged))
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return nil, problem.Internal("read latest version", err)
	}
	pushed, err := a.push(ctx, u.ID, content.Name, folder)
	if err != nil {
		return nil, err
	}
	display := job.Spec.DisplayName
	if display == "" {
		display = content.Name
	}
	wf := model.Workflow{Publisher: u.ID, Name: content.Name, DisplayName: display, Description: content.Description}
	v := model.WorkflowVersion{
		Repository: a.Registry.Repository(u.ID, content.Name), Digest: pushed.Digest, Template: job.Spec.Template,
		Content: pushed.Content, Notes: in.Body.Notes,
	}
	saved, err := a.DB.Workflows().Publish(ctx, authn.Actor(ctx), wf, v)
	switch {
	case errors.Is(err, store.ErrUnchanged):
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgWorkflowUnchanged))
	case errors.Is(err, store.ErrConflict):
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgJobChanged))
	case err != nil:
		return nil, problem.Invalid(err)
	}
	stored, err := a.DB.Workflows().Get(ctx, saved.WorkflowID)
	if err != nil {
		return nil, problem.Internal("read workflow", err)
	}
	return &workflowOutput{Body: view(stored)}, nil
}

// push pushes folder as the next version of the publisher's workflow
// name, tagged v<latest+1>: a label only, installs pull by digest.
func (a *API) push(ctx context.Context, publisher, name string, folder workflowbundle.Folder) (workflowbundle.Pushed, error) {
	failed := problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgWorkflowRegistryFailed))
	if !a.Registry.Configured() {
		return workflowbundle.Pushed{}, failed
	}
	repo := a.Registry.Repository(publisher, name)
	target, err := a.Registry.Open(ctx, repo)
	if err != nil {
		slog.ErrorContext(ctx, "open the workflow registry", "err", err, "repository", repo)
		return workflowbundle.Pushed{}, failed
	}
	tag := "v1"
	if latest, err := a.DB.Workflows().Latest(ctx, publisher, name); err == nil {
		tag = "v" + strconv.FormatInt(latest.Version+1, 10)
	}
	pushed, err := workflowbundle.Push(ctx, target, tag, repo, folder)
	if err != nil {
		slog.ErrorContext(ctx, "push a workflow", "err", err, "repository", repo)
		return workflowbundle.Pushed{}, failed
	}
	return pushed, nil
}

// readFolder reads the folder dir of the person's home as a workflow
// folder: every file under it but a .pixi environment and .git history,
// within workflowbundle's limits.
func (a *API) readFolder(ctx context.Context, person, dir string) (workflowbundle.Folder, error) {
	missing := problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowFolderMissing, dir))
	tooBig := problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowFolderInvalid,
		fmt.Sprintf("a workflow folder has at most %d files of %d bytes in all", workflowbundle.MaxFiles, workflowbundle.MaxBytes)))
	if a.Homes == nil {
		return workflowbundle.Folder{}, missing
	}
	var folder workflowbundle.Folder
	var total int64
	var walk func(rel string) error
	walk = func(rel string) error {
		listing, err := a.Homes.List(ctx, person, path.Join(dir, rel))
		switch {
		case errors.Is(err, files.ErrHomeStarting):
			return problem.Unavailable()
		case err != nil:
			return missing
		case listing.Truncated:
			return tooBig
		}
		for _, e := range listing.Entries {
			p := path.Join(rel, e.Name)
			if e.IsDir {
				if e.Name == ".pixi" || e.Name == ".git" {
					continue
				}
				if err := walk(p); err != nil {
					return err
				}
				continue
			}
			if total += e.Size; len(folder.Files) >= workflowbundle.MaxFiles || total > workflowbundle.MaxBytes {
				return tooBig
			}
			data, err := a.readFile(ctx, person, path.Join(dir, p))
			if err != nil {
				return err
			}
			folder.Files = append(folder.Files, workflowbundle.File{Path: p, Data: data})
		}
		return nil
	}
	if err := walk(""); err != nil {
		return workflowbundle.Folder{}, err
	}
	return folder, nil
}

// readFile is the content of the file p of the person's home, at most
// workflowbundle.MaxBytes.
func (a *API) readFile(ctx context.Context, person, p string) ([]byte, error) {
	r, _, err := a.Homes.Open(ctx, person, p)
	switch {
	case errors.Is(err, files.ErrHomeStarting):
		return nil, problem.Unavailable()
	case err != nil:
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowFolderMissing, p))
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, workflowbundle.MaxBytes+1))
	if err != nil {
		return nil, problem.Internal("read workflow file", err)
	}
	return data, nil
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
	if out.Body.Skill, err = a.skill(ctx, v); err != nil {
		return nil, err
	}
	return out, nil
}

func view(w model.Workflow) Workflow {
	return Workflow{
		ID: w.ID, Name: w.Name, DisplayName: w.DisplayName, Description: w.Description, Publisher: w.Publisher,
		Latest: w.Latest, UpdatedAt: w.UpdatedAt.UTC(),
	}
}

// skill is the version's SKILL.md, read from the registry by its digest.
func (a *API) skill(ctx context.Context, v model.WorkflowVersion) (string, error) {
	failed := problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgWorkflowRegistryFailed))
	if !a.Registry.Configured() {
		return "", failed
	}
	target, err := a.Registry.Open(ctx, v.Repository)
	if err != nil {
		return "", failed
	}
	folder, err := workflowbundle.Pull(ctx, target, v.Digest)
	if err != nil {
		slog.ErrorContext(ctx, "pull a workflow", "err", err, "ref", v.Ref())
		return "", failed
	}
	b, _ := folder.File(workflowbundle.SkillMD)
	return string(b), nil
}

func versionView(v model.WorkflowVersion) WorkflowVersionView {
	m := v.Content.Manifest
	return WorkflowVersionView{
		Version: v.Version, Notes: v.Notes, PublishedAt: v.PublishedAt.UTC(), Template: v.Template,
		Ref: v.Ref(), Digest: v.Digest, Kind: m.Kind, Run: m.Run, Prompt: m.Prompt, Inputs: m.Inputs,
		Triggers: m.Triggers, Connectors: m.Connectors, Model: m.Model, Files: v.Content.Files, Size: v.Content.Size,
	}
}
