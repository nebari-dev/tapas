package jobs

import (
	"context"
	"net/http"
	"slices"

	"github.com/nebari-dev/javo/internal/authz"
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
