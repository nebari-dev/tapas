package jobs

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/controller/jobs"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/templates"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// InstalledView names the workflow version an installed job runs.
type InstalledView struct {
	Workflow string `json:"workflow" doc:"The workflow's id"`
	Version  int64  `json:"version"`
	Events   bool   `json:"events,omitempty" doc:"Its version has the event trigger: it can have an event address"`
}

// Installing is the job an installed workflow version becomes: a job of
// the caller's that runs one pixi task of Folder in place (engine
// workflow), on Template, with Parameters, and with Schedule (nil runs on
// demand), always stored paused.
type Installing struct {
	DisplayName, Template, Folder, Task string
	Parameters                          []model.JobParameter
	Schedule                            *model.JobSchedule
}

// preferredWorkflowTemplate is the template a copy runs on when the caller
// names none and may use it: pixi brings everything a workflow needs, so
// the smallest jobs image will do.
const preferredWorkflowTemplate = "jobs-python"

// WorkflowTemplate is the template an installed workflow runs on: name
// when it is given, else jobs-python, else the first by name of the
// templates the caller may use that offer engine workflow and give runs no
// API token.
func (s *API) WorkflowTemplate(ctx context.Context, name string) (string, error) {
	if name != "" {
		return name, nil
	}
	all, err := s.DB.Templates().List(ctx)
	if err != nil {
		return "", problem.Internal("list templates", err)
	}
	u := authn.User(ctx)
	var usable []string
	for _, t := range all {
		if t.Spec.Jobs == nil || !slices.Contains(t.Spec.Jobs.Engines, model.EngineWorkflow) || model.DefaultAPIAccess(&t) != model.APIAccessNone ||
			!authz.Decide(u, authz.RolesOf(u, s.Roles), authz.ActUseTemplate, authz.Object{Template: &t}).Allowed {
			continue
		}
		if t.Name == preferredWorkflowTemplate {
			return t.Name, nil
		}
		usable = append(usable, t.Name)
	}
	if len(usable) == 0 {
		return "", problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowNoTemplate))
	}
	slices.Sort(usable)
	return usable[0], nil
}

// CreateInstalled makes the caller's copy of a workflow version from in,
// with every check of a job made with the form, marked as installed from
// inst: no variables, no secrets, no environment and no connector grant.
// A template whose runs get an API token is refused: someone else's code
// would act as the caller through all of Tapas. place runs after every
// check, before the job is stored, to put the version's files in the
// caller's home; when storing then fails, undo runs.
func (s *API) CreateInstalled(ctx context.Context, in Installing, inst model.JobInstalled, place func() error, undo func()) (JobDetail, error) {
	b := &jobBody{DisplayName: in.DisplayName, Template: in.Template, Engine: model.EngineWorkflow, Source: in.Folder, Command: in.Task}
	for _, p := range in.Parameters {
		b.Parameters = append(b.Parameters, templates.JobParam{Name: p.Name, Type: p.Type, Default: p.Default})
	}
	if sc := in.Schedule; sc != nil {
		b.Schedule = &JobScheduleBody{Cron: sc.Cron, TimeZone: sc.TimeZone, Paused: true}
	}
	n, err := s.checkCreate(ctx, authn.User(ctx), b)
	if err != nil {
		return JobDetail{}, err
	}
	if model.DefaultAPIAccess(n.tpl) != model.APIAccessNone {
		return JobDetail{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowAPIToken, n.tpl.Name))
	}
	if err := place(); err != nil {
		return JobDetail{}, err
	}
	created, err := s.DB.Jobs().CreateWith(ctx, authn.Actor(ctx), n.job, store.JobExtras{Installed: &inst})
	if err := s.createError(err, b); err != nil {
		undo()
		return JobDetail{}, err
	}
	out, err := s.detail(ctx, &created)
	if err != nil {
		return JobDetail{}, err
	}
	return out.Body, nil
}

// MoveInstalled moves the caller's installed copy job to another version:
// it runs task in folder with params from the next run on, keeping its
// name, template, schedule, size, plain variables and notifications; its
// secrets and connector grant are taken off (store.InstallVersion). The
// moved spec gets the checks a job's spec gets on its template, which must
// still give runs no API token. place runs after every check, before the
// job is stored; when storing then fails, undo runs.
func (s *API) MoveInstalled(ctx context.Context, job model.Job, inst model.JobInstalled, folder, task string, params []model.JobParameter,
	place func() error, undo func()) (JobDetail, error) {
	tpl, err := templates.Usable(ctx, s.DB.Templates(), s.Roles, authn.User(ctx), job.Spec.Template)
	if err != nil {
		return JobDetail{}, err
	}
	if model.DefaultAPIAccess(tpl) != model.APIAccessNone {
		return JobDetail{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowAPIToken, tpl.Name))
	}
	next := job.Spec
	next.Engine, next.Source.Path, next.Command, next.Parameters = model.EngineWorkflow, folder, []string{task}, params
	if err := jobs.ValidateFor(tpl, &next); err != nil {
		return JobDetail{}, buildError(err, &next)
	}
	if err := place(); err != nil {
		return JobDetail{}, err
	}
	saved, err := s.DB.Jobs().InstallVersion(ctx, authn.Actor(ctx), job.ID, job.Version, inst, func(j *model.Job) error {
		j.Spec = next
		return nil
	})
	if err != nil {
		undo()
		if errors.Is(err, store.ErrConflict) {
			return JobDetail{}, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgJobChanged))
		}
		return JobDetail{}, s.saveError(err, &jobBody{})
	}
	out, err := s.detail(ctx, &saved)
	if err != nil {
		return JobDetail{}, err
	}
	return out.Body, nil
}

// installedInBrowser refuses any API token a change to an installed copy:
// what it runs and the secrets it gets are its owner's choice in the
// browser, as installing and moving it are, never a token's.
func installedInBrowser(ctx context.Context, job *model.Job) error {
	if job.Installed != nil && authn.NoTokens(ctx) != nil {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgWorkflowSessionOnly))
	}
	return nil
}
