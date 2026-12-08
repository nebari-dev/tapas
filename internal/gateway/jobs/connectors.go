package jobs

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/envvars"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// A job's grant is the connector tools its runs may call as its owner.
// Only the owner sets it: with PUT /api/jobs/{name}/connectors, on create,
// or by approving the plan action grant-job-connectors a coding agent
// proposes. All three run the same checks (gwconnectors.API.CheckGrant).

type jobConnectorsInput struct {
	Name  string `path:"name" maxLength:"63"`
	Owner string `query:"owner" maxLength:"253" doc:"Identity name of the job's owner; default the caller"`
	Body  struct {
		Connectors []ConnectorGrant `json:"connectors" maxItems:"8" doc:"Every connector the job's runs may call, with its tools; the list replaces the one before"`
	}
}

func (s *API) setConnectors(ctx context.Context, in *jobConnectorsInput) (*jobOutput, error) {
	job, err := s.authorized(ctx, in.Owner, in.Name)
	if err != nil {
		return nil, err
	}
	if err := grantAsker(ctx, s.Roles, job, false); err != nil {
		return nil, err
	}
	if job, err = s.setGrant(ctx, job, grantOf(in.Body.Connectors)); err != nil {
		return nil, err
	}
	return s.detail(ctx, job)
}

// grantAsker lets only job's owner set its grant: in the browser or with a
// personal token, never with an app's or job's own token, and never a
// platform admin. proposing lets the owner's coding agent through too: it
// only asks, and the owner approves in the browser.
func grantAsker(ctx context.Context, roles config.Roles, job *model.Job, proposing bool) error {
	u := authn.User(ctx)
	rs := authz.RolesOf(u, roles)
	if !proposing && authn.ViaAppToken(ctx) {
		// A Trusted coding agent too: the grant outlives any trust.
		return errAgentProposes()
	}
	var err error
	if proposing {
		err = envvars.MayChange(ctx, u, rs, authz.Object{Job: job}, job.Owner)
	} else {
		err = envvars.OwnerOnly(ctx, u, rs, authz.Object{Job: job})
	}
	if err != nil {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgJobGrantOwnerOnly))
	}
	return nil
}

// errAgentProposes refuses an app's token a grant it would set itself: a
// coding agent proposes it (grant-job-connectors) for the owner to approve.
func errAgentProposes() error {
	return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgJobGrantAgentProposes))
}

// setGrant checks want as the grant of job for the person in ctx and
// stores it, on the version of job read.
func (s *API) setGrant(ctx context.Context, job *model.Job, want []model.JobConnectorGrant) (*model.Job, error) {
	grant, err := s.Connectors.CheckGrant(ctx, authn.User(ctx), want)
	if err != nil {
		return nil, err
	}
	if sameGrant(job.Spec.Connectors, grant) {
		return job, nil
	}
	saved, err := s.DB.Jobs().UpdateSpec(ctx, authn.Actor(ctx), job.ID, job.Version, func(j *model.Job) error {
		j.Spec.Connectors = grant
		return nil
	})
	if err != nil {
		return nil, s.saveError(err, &jobBody{})
	}
	return &saved, nil
}

func sameGrant(a, b []model.JobConnectorGrant) bool {
	return slices.EqualFunc(a, b, func(x, y model.JobConnectorGrant) bool {
		return x.Connector == y.Connector && slices.Equal(x.Tools, y.Tools)
	})
}

// Actions are the catalog actions on jobs: grant-job-connectors.
func (s *API) Actions() []actions.Action { return []actions.Action{grantAction{s}} }

// grantAction is grant-job-connectors: a coding agent asks for a job's
// grant, and its owner approves it for the job as it was when asked.
type grantAction struct{ s *API }

func (grantAction) Info() actions.Info {
	return actions.Info{ID: actions.GrantJobConnectors, Summary: reasons.Msg(reasons.MsgActionGrantJobInfo),
		Params: []actions.Param{{Name: "connectors", Doc: `a JSON list of {"connector": short name, "tools": [tool names]}, each tool one the admin set to read; [] takes the grant away`}}}
}

// PlanAudit names the job for the audit row of the plan's decision.
func (grantAction) PlanAudit(p actions.Proposal) plans.Audit {
	return plans.Audit{Kind: "job", Name: p.Target, Owner: p.Owner}
}

// target is the job p names and the grant it asks for, checked as the
// person in ctx would set it.
func (a grantAction) target(ctx context.Context, p actions.Proposal, proposing bool) (*model.Job, []model.JobConnectorGrant, error) {
	job, err := a.s.managed(ctx, p.Owner, p.Target)
	if err != nil {
		return nil, nil, err
	}
	if err := grantAsker(ctx, a.s.Roles, job, proposing); err != nil {
		return nil, nil, err
	}
	var in []ConnectorGrant
	if err := json.Unmarshal([]byte(p.Params["connectors"]), &in); err != nil || in == nil {
		return nil, nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgJobGrantInvalid))
	}
	grant, err := a.s.Connectors.CheckGrant(ctx, authn.User(ctx), grantOf(in))
	if err != nil {
		return nil, nil, err
	}
	return job, grant, nil
}

// Plan shows what the job runs next to the tools, and pins the job's
// version in the proposal: the owner approves the grant for that job.
func (a grantAction) Plan(ctx context.Context, p actions.Proposal) (actions.Planned, error) {
	job, grant, err := a.target(ctx, p, true)
	if err != nil {
		return actions.Planned{}, err
	}
	name := cmp.Or(job.Spec.DisplayName, job.Name)
	if sameGrant(job.Spec.Connectors, grant) {
		return actions.Planned{}, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgActionNotNeeded, name))
	}
	runs, schedule := runsWords(job), scheduleWords(job.Spec.Schedule)
	summary := reasons.Msg(reasons.MsgActionClearJobConnectors, name, runs, job.Spec.Template, schedule)
	if len(grant) > 0 {
		summary = reasons.Msg(reasons.MsgActionGrantJobConnectors, name, runs, job.Spec.Template, schedule, grantWords(grant))
	}
	pl := actions.Planned{Summary: summary, Changes: []actions.Change{
		{Field: "runs", From: runs, To: runs},
		{Field: "template", From: job.Spec.Template, To: job.Spec.Template},
		{Field: "schedule", From: schedule, To: schedule},
	}}
	pl.Changes = append(pl.Changes, grantChanges(job.Spec.Connectors, grant)...)
	pl.Proposal = p
	pl.Params = maps.Clone(p.Params)
	// The job's id too: a job deleted and made again under its name starts
	// its versions over.
	pl.Params["version"] = strconv.FormatInt(job.Version, 10)
	pl.Params["job"] = job.ID
	pl.Owner, pl.TargetName = job.Owner, name
	return pl, nil
}

// Apply sets the grant, unless the job changed since the plan was made.
func (a grantAction) Apply(ctx context.Context, p actions.Proposal) error {
	job, grant, err := a.target(ctx, p, false)
	if err != nil {
		return err
	}
	if p.Params["job"] != job.ID || p.Params["version"] != strconv.FormatInt(job.Version, 10) {
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgJobChangedSinceAsked))
	}
	_, err = a.s.setGrant(ctx, job, grant)
	return err
}

// runsWords is what job runs: its command line or its file.
func runsWords(job *model.Job) string {
	if v := jobView(job, nil); v.Command != "" {
		return v.Command
	}
	return job.Spec.Source.Path
}

func scheduleWords(sc *model.JobSchedule) string {
	if sc == nil {
		return reasons.Msg(reasons.MsgJobOnDemand)
	}
	return sc.Cron + " (" + sc.TimeZone + ")"
}

// grantWords is "fake: list, search; other: x".
func grantWords(grant []model.JobConnectorGrant) string {
	parts := make([]string, 0, len(grant))
	for _, g := range grant {
		parts = append(parts, g.Connector+": "+strings.Join(g.Tools, ", "))
	}
	return strings.Join(parts, "; ")
}

// grantChanges is one change per connector in either grant, by its short
// name: the tools before and after.
func grantChanges(from, to []model.JobConnectorGrant) []actions.Change {
	tools := func(gs []model.JobConnectorGrant, slug string) string {
		for _, g := range gs {
			if g.Connector == slug {
				return strings.Join(g.Tools, ", ")
			}
		}
		return ""
	}
	var slugs []string
	for _, g := range slices.Concat(from, to) {
		slugs = append(slugs, g.Connector)
	}
	slices.Sort(slugs)
	out := []actions.Change{}
	for _, slug := range slices.Compact(slugs) {
		out = append(out, actions.Change{Field: slug, From: tools(from, slug), To: tools(to, slug)})
	}
	return out
}
