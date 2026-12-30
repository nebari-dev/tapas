package apps

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

type planCreateInput struct {
	Body struct {
		Proposal actions.Proposal `json:"proposal"`
		Source   string           `json:"source" pattern:"^(rules|ai-diagnosis|palette|mcp:[A-Za-z0-9 ._-]{1,64})$" doc:"What proposed the change: rules, ai-diagnosis, palette, or mcp:<agent name>"`
	}
}

type planIDInput struct {
	ID string `path:"id" maxLength:"64"`
}

type planOutput struct{ Body plans.Plan }

type planFileInput struct {
	ID   string `path:"id" maxLength:"64"`
	Path string `query:"path" maxLength:"4096" doc:"The file's path in the app's folder, as the plan's fileList names it"`
}

type planFileOutput struct {
	ContentType string `header:"Content-Type"`
	Options     string `header:"X-Content-Type-Options"`
	Body        []byte
}

type planListInput struct {
	State string `query:"state" enum:"pending,decided" default:"pending" doc:"pending: those waiting for you; decided: those you decided in the last 30 days"`
}

type plansAPI struct {
	ws    *Workspaces
	plans *plans.Service
}

func (a *plansAPI) register(api huma.API) {
	tag := []string{"plans"}
	huma.Register(api, huma.Operation{
		OperationID: "createPlan", Method: http.MethodPost, Path: authn.PlansRoute,
		Summary: "Propose a change for review; what the person's own coding agent may do at once is made, the rest waits", Tags: tag, DefaultStatus: http.StatusCreated,
		Description: "The person's own coding agent creates an app, updates, starts, restarts or resizes one, and stops one nobody else can " +
			"open, at once: the answer's state is applied. Any other change, and one anyone else asks for, waits: its state is pending. A create-app proposal may bring the new app's files, as much as a folder upload may write " +
			"(api.limits.uploadBytes); any other proposal is at most 1 MiB.",
		// A create-app plan's files may be as large as a folder upload.
		MaxBodyBytes: a.ws.proposalBytes(),
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusRequestEntityTooLarge,
			http.StatusUnprocessableEntity, http.StatusTooManyRequests},
	}, func(ctx context.Context, in *planCreateInput) (*planOutput, error) {
		if in.Body.Proposal.Action != actions.CreateApp && paramBytes(in.Body.Proposal) > otherProposalBytes {
			return nil, problem.New(http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgRequestTooLarge, reasons.Bytes(otherProposalBytes)))
		}
		p, err := a.propose(ctx, in.Body.Source, in.Body.Proposal)
		if err != nil {
			return nil, err
		}
		p.ApproveURL = a.approveURL(p.ID)
		return &planOutput{Body: p}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listPlans", Method: http.MethodGet, Path: authn.PlansRoute,
		Summary:     "Your proposed changes waiting for your decision, oldest first; not for an app's or job's own token",
		Description: "With state=decided, those you decided in the last 30 days instead, the newest decision first, at most 200.",
		Tags:        tag,
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden},
	}, func(ctx context.Context, in *planListInput) (*struct{ Body []plans.Plan }, error) {
		// An agent proposes and prints its own link; the list is the person's.
		if authn.NoAppTokens(ctx) != nil {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgPlansListPersonOnly))
		}
		list := a.plans.Pending
		if in.State == "decided" {
			list = a.plans.Decided
		}
		got, err := list(ctx, authn.User(ctx).ID)
		if err != nil {
			return nil, problem.Internal("list plans", err)
		}
		return &struct{ Body []plans.Plan }{Body: got}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getPlan", Method: http.MethodGet, Path: authn.PlansRoute + "/{id}",
		Summary: "A proposed change and its state", Tags: tag,
		Errors: []int{http.StatusUnauthorized, http.StatusNotFound},
	}, func(ctx context.Context, in *planIDInput) (*planOutput, error) {
		p, err := a.plans.Get(ctx, authn.User(ctx).ID, in.ID)
		if err != nil {
			return nil, planError(p, err)
		}
		return &planOutput{Body: p}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getPlanFile", Method: http.MethodGet, Path: authn.PlansRoute + "/{id}/file",
		Summary:     "The text of one file a create-app plan writes, for the person to read before approving",
		Description: "Plain text, never a page. Only a text file of the plan's fileList; a binary file or another path is 404.",
		Tags:        tag,
		Errors:      []int{http.StatusUnauthorized, http.StatusNotFound},
	}, func(ctx context.Context, in *planFileInput) (*planFileOutput, error) {
		p, err := a.plans.Get(ctx, authn.User(ctx).ID, in.ID)
		if err != nil {
			return nil, planError(p, err)
		}
		text, ok, err := a.ws.planFileText(ctx, p.StoredID(), p.Planned.Proposal, in.Path)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgFileNotFound))
		}
		return &planFileOutput{ContentType: "text/plain; charset=utf-8", Options: "nosniff", Body: []byte(text)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "approvePlan", Method: http.MethodPost, Path: authn.PlansRoute + "/{id}/approve",
		Summary: "Approve and make a proposed change (browser session only)", Tags: tag, Security: authn.SessionOnly,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, in *planIDInput) (*planOutput, error) {
		return a.decided(ctx, in.ID, true)
	})

	huma.Register(api, huma.Operation{
		OperationID: "rejectPlan", Method: http.MethodPost, Path: authn.PlansRoute + "/{id}/reject",
		Summary: "Turn down a proposed change (browser session only)", Tags: tag, Security: authn.SessionOnly,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict},
	}, func(ctx context.Context, in *planIDInput) (*planOutput, error) {
		return a.decided(ctx, in.ID, false)
	})
}

// decided answers a decision of plan id made in the browser.
func (a *plansAPI) decided(ctx context.Context, id string, approve bool) (*planOutput, error) {
	p, err := a.decide(ctx, id, approve, "")
	if err != nil {
		return nil, err
	}
	return &planOutput{Body: p}, nil
}

// decide approves, and so makes, or turns down the plan id of the person in
// ctx, who is never a token's. from names where they decided when that was
// not the browser, and goes on the audit row as decided_in.
func (a *plansAPI) decide(ctx context.Context, id string, approve bool, from string) (plans.Plan, error) {
	if err := authn.NoTokens(ctx); err != nil {
		return plans.Plan{}, err
	}
	u := authn.User(ctx)
	p, err := a.plans.Get(ctx, u.ID, id)
	if err != nil {
		return p, planError(p, err)
	}
	au := a.audit(ctx, p.Planned.Proposal)
	if from != "" {
		au.Detail = maps.Clone(au.Detail)
		if au.Detail == nil {
			au.Detail = map[string]string{}
		}
		au.Detail["decided_in"] = from
	}
	if approve {
		act, ok := a.ws.actions.Get(p.Planned.Action)
		if !ok {
			return p, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgActionNotAllowed))
		}
		p, err = a.plans.Approve(ctx, authn.Actor(ctx), u.ID, id, au, act.Apply)
	} else {
		p, err = a.plans.Reject(ctx, authn.Actor(ctx), u.ID, id, au)
	}
	if err != nil {
		return p, planError(p, err)
	}
	return p, nil
}

// Plan is the plan id of the person in ctx, for the Slack app's cards.
func (s *Workspaces) Plan(ctx context.Context, id string) (plans.Plan, error) {
	p, err := s.plans.plans.Get(ctx, authn.User(ctx).ID, id)
	if err != nil {
		return p, planError(p, err)
	}
	return p, nil
}

// PendingPlans are the plans of the person in ctx that wait for them, for
// the Slack app's cards.
func (s *Workspaces) PendingPlans(ctx context.Context) ([]plans.Plan, error) {
	return s.plans.plans.Pending(ctx, authn.User(ctx).ID)
}

// WithdrawPlan ends the plan id of the person in ctx, who wrote to the agent
// instead of deciding it; false when it no longer waited.
func (s *Workspaces) WithdrawPlan(ctx context.Context, id string) (bool, error) {
	return s.plans.plans.WithdrawPending(ctx, authn.User(ctx).ID, id, reasons.Msg(reasons.MsgPlanAnsweredInstead))
}

// DecidePlan decides the plan id of the person in ctx as the plans routes
// do, for a decision made in from, such as slack. The plan it answers with
// an error is the plan as it is now, when there is one.
func (s *Workspaces) DecidePlan(ctx context.Context, id string, approve bool, from string) (plans.Plan, error) {
	return s.plans.decide(ctx, id, approve, from)
}

// otherProposalBytes bounds the params of any proposal but create-app: the
// limit every request had before (huma's default body).
const otherProposalBytes = 1 << 20

// paramBytes is how many bytes p's params hold, names and values.
func paramBytes(p actions.Proposal) int {
	n := 0
	for k, v := range p.Params {
		n += len(k) + len(v)
	}
	return n
}

// proposalBytes is the most a proposal may be: as much as a create-app
// plan's files may need, by the folder upload limits.
func (s *Workspaces) proposalBytes() int64 {
	if s.cfg.Folders == nil {
		return otherProposalBytes
	}
	return s.cfg.Folders.Upload.ProposalBytes()
}

// propose checks p as the person in ctx (the same checks as the change's own
// route) and stores it as a plan from source, which waits for the person
// unless internal/consent has it made at once.
func (a *plansAPI) propose(ctx context.Context, source string, p actions.Proposal) (plans.Plan, error) {
	ctx = plans.Proposing(ctx)
	pl, err := a.ws.actions.Plan(ctx, p)
	if errors.Is(err, actions.ErrUnknownAction) {
		return plans.Plan{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgActionNotAllowed))
	}
	if err != nil {
		return plans.Plan{}, err
	}
	var by plans.Requester
	if tok, ok := authn.APIToken(ctx); ok {
		switch {
		case tok.App != nil:
			by.App = tok.App.Short
			by.AppName, by.AppKind = a.appOf(ctx, tok.App.Name)
		case tok.Job != "":
			by.Job = true
		default:
			by.Token = tok.Name
		}
	}
	pl.AtOnce = a.runsAtOnce(ctx, pl)
	out, err := a.plans.Create(ctx, authn.User(ctx).ID, source, by, pl)
	if err != nil {
		return plans.Plan{}, problem.Internal("store plan", err)
	}
	if pl.AtOnce {
		return a.applyAtOnce(ctx, out)
	}
	return out, nil
}

// appOf is the display name of the app with object name obj and its
// template's kind; empty when either is gone.
func (a *plansAPI) appOf(ctx context.Context, obj string) (name, kind string) {
	app, err := a.ws.db.Apps().GetByObjectName(ctx, obj)
	if err != nil {
		return "", ""
	}
	if t, err := a.ws.db.Templates().Get(ctx, app.Template); err == nil {
		kind = t.Spec.Kind
	}
	return shownName(app.DisplayName, kind), kind
}

// approveURL is the page where the owner decides plan id: absolute when the
// platform knows its UI host, else the path alone.
func (a *plansAPI) approveURL(id string) string {
	u := url.URL{Path: "/approvals/" + id}
	if h := a.ws.urls.UIHost; h != "" {
		u.Scheme, u.Host = a.ws.urls.URLScheme(), h
	}
	return u.String()
}

// PlanAuditor is an action that names, for the audit log, what a plan of
// it acts on (a connector call names its connector and tool). The plans
// route names the app for any other action.
type PlanAuditor interface {
	PlanAudit(p actions.Proposal) plans.Audit
}

// audit names what a plan acts on: the action's own naming when it has one
// (PlanAuditor), else the app, when it still exists.
func (a *plansAPI) audit(ctx context.Context, p actions.Proposal) plans.Audit {
	if act, ok := a.ws.actions.Get(p.Action); ok {
		if pa, ok := act.(PlanAuditor); ok {
			return pa.PlanAudit(p)
		}
	}
	out := plans.Audit{Kind: "app", Name: p.Target}
	if app, err := a.ws.allowed(ctx, &nameInput{Name: p.Target, Owner: p.Owner}, authz.ActManageApp); err == nil {
		out.ID, out.Namespace, out.Owner = app.ID, app.Namespace, app.Owner
	}
	return out
}

// planError maps the plans errors to catalog answers; any other error (such
// as the change's own refusal) passes through.
func planError(p plans.Plan, err error) error {
	switch {
	case errors.Is(err, plans.ErrNotFound):
		return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgPlanNotFound))
	case errors.Is(err, plans.ErrDone):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgPlanDone, stateWords(p.State)))
	}
	var se huma.StatusError
	if errors.As(err, &se) {
		return err
	}
	return problem.Internal("plan", err)
}

func stateWords(state string) string {
	switch state {
	case plans.Applied, plans.Applying:
		return reasons.Msg(reasons.MsgPlanStateApplied)
	case plans.Rejected:
		return reasons.Msg(reasons.MsgPlanStateReject)
	}
	return reasons.Msg(reasons.MsgPlanStateFailed)
}
