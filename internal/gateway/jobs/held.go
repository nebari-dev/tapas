package jobs

import (
	"cmp"
	"context"
	"maps"
	"net/http"
	"strconv"

	"k8s.io/apimachinery/pkg/api/equality"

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

// What a job holds as its owner's credentials beyond secrets: its connector
// grant and its agent block (model.JobSpec.CallsAsOwner). Only the owner
// sets them: with a route of their own (setHeldRoute), on create, or by
// approving a catalog action a coding agent proposes (heldAction), which
// pins the job's version so the owner approves what the job runs.

// heldRule is the refusals of a change of one thing a job holds: ownerOnly
// for someone else who manages the job, proposes for an app's token, which
// may only propose it.
type heldRule struct{ ownerOnly, proposes reasons.MessageCode }

var (
	grantRule = heldRule{ownerOnly: reasons.MsgJobGrantOwnerOnly, proposes: reasons.MsgJobGrantAgentProposes}
	agentRule = heldRule{ownerOnly: reasons.MsgJobAgentOwnerOnly, proposes: reasons.MsgJobAgentAgentProposes}
)

// proposeIt refuses an app's token a change it would make itself.
func (r heldRule) proposeIt() error {
	return problem.New(http.StatusForbidden, reasons.Msg(r.proposes))
}

// heldAsker lets only job's owner change what it holds: in the browser or
// with a personal token, never with an app's or job's own token (a Trusted
// coding agent's included: what the job holds outlives any trust), and
// never a platform admin. proposing lets the owner's coding agent through
// too: it only asks, and the owner approves in the browser.
func heldAsker(ctx context.Context, roles config.Roles, job *model.Job, proposing bool, rule heldRule) error {
	u := authn.User(ctx)
	rs := authz.RolesOf(u, roles)
	if !proposing && authn.ViaAppToken(ctx) {
		return rule.proposeIt()
	}
	var err error
	if proposing {
		err = envvars.MayChange(ctx, u, rs, authz.Object{Job: job}, job.Owner)
	} else {
		err = envvars.OwnerOnly(ctx, u, rs, authz.Object{Job: job})
	}
	if err != nil {
		return problem.New(http.StatusForbidden, reasons.Msg(rule.ownerOnly))
	}
	return nil
}

// heldOnCreate refuses an app's token a job made holding a grant or an
// agent block: it proposes them once the job is made.
func heldOnCreate(ctx context.Context, b *jobBody) error {
	switch {
	case !authn.ViaAppToken(ctx):
		return nil
	case len(b.Connectors) > 0:
		return grantRule.proposeIt()
	case b.Agent != nil:
		return agentRule.proposeIt()
	}
	return nil
}

// setHeldRoute serves an owner-only route that changes what the named job
// holds: change, checked as the owner, is made and the job's detail
// answered.
func (s *API) setHeldRoute(ctx context.Context, owner, name string, rule heldRule, change func(*model.Job) (heldChange, error)) (*jobOutput, error) {
	job, err := s.authorized(ctx, owner, name)
	if err != nil {
		return nil, err
	}
	if err := heldAsker(ctx, s.Roles, job, false, rule); err != nil {
		return nil, err
	}
	c, err := change(job)
	if err != nil {
		return nil, err
	}
	if job, err = s.setHeld(ctx, job, c.apply); err != nil {
		return nil, err
	}
	return s.detail(ctx, job)
}

// heldChange is a checked change of what a job holds: apply makes it on a
// spec, and summary and changes word it for a plan.
type heldChange struct {
	apply   func(*model.JobSpec)
	summary string
	changes []actions.Change
}

// heldOf is what spec holds, to tell whether a change changes it.
func heldOf(spec model.JobSpec) model.JobSpec {
	return model.JobSpec{Connectors: spec.Connectors, Agent: spec.Agent}
}

// next is job with apply made, checked as a save would check it, and
// whether it holds anything else than job does.
func (s *API) next(job *model.Job, apply func(*model.JobSpec)) (model.Job, bool, error) {
	// A shallow copy: apply sets fields, never changes what they point at.
	n := *job
	apply(&n.Spec)
	if err := n.Validate(); err != nil {
		return n, false, s.saveError(err, &jobBody{})
	}
	return n, !equality.Semantic.DeepEqual(heldOf(job.Spec), heldOf(n.Spec)), nil
}

// setHeld makes apply on job, on the version of job read.
func (s *API) setHeld(ctx context.Context, job *model.Job, apply func(*model.JobSpec)) (*model.Job, error) {
	if _, changed, err := s.next(job, apply); err != nil || !changed {
		return job, err
	}
	saved, err := s.DB.Jobs().UpdateSpec(ctx, authn.Actor(ctx), job.ID, job.Version, func(j *model.Job) error {
		apply(&j.Spec)
		return nil
	})
	if err != nil {
		return nil, s.saveError(err, &jobBody{})
	}
	return &saved, nil
}

// heldAction is a catalog action that changes what a job holds: a coding
// agent asks, and the owner approves it for the job as it was when asked.
type heldAction struct {
	s    *API
	info actions.Info
	rule heldRule
	// change reads the proposal's params as the person in ctx would set
	// them on job.
	change func(ctx context.Context, job *model.Job, params map[string]string) (heldChange, error)
}

func (a heldAction) Info() actions.Info { return a.info }

// PlanAudit names the job for the audit row of the plan's decision.
func (heldAction) PlanAudit(p actions.Proposal) plans.Audit {
	return plans.Audit{Kind: "job", Name: p.Target, Owner: p.Owner}
}

// target is the job p names and the change it asks for, checked as the
// person in ctx would make it.
func (a heldAction) target(ctx context.Context, p actions.Proposal, proposing bool) (*model.Job, heldChange, error) {
	job, err := a.s.managed(ctx, p.Owner, p.Target)
	if err != nil {
		return nil, heldChange{}, err
	}
	if err := heldAsker(ctx, a.s.Roles, job, proposing, a.rule); err != nil {
		return nil, heldChange{}, err
	}
	c, err := a.change(ctx, job, p.Params)
	return job, c, err
}

// Plan shows what the job runs next to the change, and pins the job's id
// and version in the proposal: the owner approves the change for that job
// as it is now. The id too: a job deleted and made again under its name
// starts its versions over.
func (a heldAction) Plan(ctx context.Context, p actions.Proposal) (actions.Planned, error) {
	job, c, err := a.target(ctx, p, true)
	if err != nil {
		return actions.Planned{}, err
	}
	name := cmp.Or(job.Spec.DisplayName, job.Name)
	switch _, changed, err := a.s.next(job, c.apply); {
	case err != nil:
		return actions.Planned{}, err
	case !changed:
		return actions.Planned{}, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgActionNotNeeded, name))
	}
	runs, schedule := runsWords(job), scheduleWords(job.Spec.Schedule)
	pl := actions.Planned{Summary: c.summary, Changes: append([]actions.Change{
		{Field: "runs", From: runs, To: runs},
		{Field: "template", From: job.Spec.Template, To: job.Spec.Template},
		{Field: "schedule", From: schedule, To: schedule},
	}, c.changes...)}
	pl.Proposal = p
	pl.Params = maps.Clone(p.Params)
	pl.Params["version"] = strconv.FormatInt(job.Version, 10)
	pl.Params["job"] = job.ID
	pl.Owner, pl.TargetName = job.Owner, name
	return pl, nil
}

// Apply makes the change, unless the job changed since the plan was made.
func (a heldAction) Apply(ctx context.Context, p actions.Proposal) error {
	job, c, err := a.target(ctx, p, false)
	if err != nil {
		return err
	}
	if p.Params["job"] != job.ID || p.Params["version"] != strconv.FormatInt(job.Version, 10) {
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgJobChangedSinceAsked))
	}
	_, err = a.s.setHeld(ctx, job, c.apply)
	return err
}

// Actions are the catalog actions on jobs: grant-job-connectors and
// set-job-agent.
func (s *API) Actions() []actions.Action {
	return []actions.Action{
		heldAction{s: s, info: grantInfo, rule: grantRule, change: s.grantChange},
		heldAction{s: s, info: agentInfo, rule: agentRule, change: s.agentChange},
	}
}
