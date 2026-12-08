package jobs

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// A job's grant is the connector tools its runs may call as its owner, one
// of the things it holds (held.go). All three ways of setting it run the
// same checks (gwconnectors.API.CheckGrant).

type jobConnectorsInput struct {
	Name  string `path:"name" maxLength:"63"`
	Owner string `query:"owner" maxLength:"253" doc:"Identity name of the job's owner; default the caller"`
	Body  struct {
		Connectors []ConnectorGrant `json:"connectors" maxItems:"8" doc:"Every connector the job's runs may call, with its tools; the list replaces the one before"`
	}
}

func (s *API) setConnectors(ctx context.Context, in *jobConnectorsInput) (*jobOutput, error) {
	return s.setHeldRoute(ctx, in.Owner, in.Name, grantRule, func(*model.Job) (heldChange, error) {
		grant, err := s.Connectors.CheckGrant(ctx, authn.User(ctx), grantOf(in.Body.Connectors))
		if err != nil {
			return heldChange{}, err
		}
		return heldChange{apply: func(sp *model.JobSpec) { sp.Connectors = grant }}, nil
	})
}

// grantInfo describes grant-job-connectors: a coding agent asks for a job's
// grant, and its owner approves it for the job as it was when asked.
var grantInfo = actions.Info{ID: actions.GrantJobConnectors, Summary: reasons.Msg(reasons.MsgActionGrantJobInfo),
	Params: []actions.Param{{Name: "connectors", Doc: `a JSON list of {"connector": short name, "tools": [tool names]}, each tool one the admin set to read; [] takes the grant away`}}}

// paramGrant is the grant in param connectors, checked as the person in ctx
// would set it.
func (s *API) paramGrant(ctx context.Context, raw string, invalid reasons.MessageCode) ([]model.JobConnectorGrant, error) {
	var in []ConnectorGrant
	if err := json.Unmarshal([]byte(raw), &in); err != nil || in == nil {
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(invalid))
	}
	return s.Connectors.CheckGrant(ctx, authn.User(ctx), grantOf(in))
}

// grantChange is the change grant-job-connectors asks for: the summary
// shows what the job runs next to the tools.
func (s *API) grantChange(ctx context.Context, job *model.Job, params map[string]string) (heldChange, error) {
	grant, err := s.paramGrant(ctx, params["connectors"], reasons.MsgJobGrantInvalid)
	if err != nil {
		return heldChange{}, err
	}
	name := cmp.Or(job.Spec.DisplayName, job.Name)
	runs, schedule := runsWords(job), scheduleWords(job.Spec.Schedule)
	summary := reasons.Msg(reasons.MsgActionClearJobConnectors, name, runs, job.Spec.Template, schedule)
	if len(grant) > 0 {
		summary = reasons.Msg(reasons.MsgActionGrantJobConnectors, name, runs, job.Spec.Template, schedule, grantWords(grant))
	}
	return heldChange{apply: func(sp *model.JobSpec) { sp.Connectors = grant }, summary: summary,
		changes: grantChanges(job.Spec.Connectors, grant)}, nil
}

// runsWords is what job runs: its command line, its file, or its agent's
// prompt.
func runsWords(job *model.Job) string {
	if a := job.Spec.Agent; a != nil {
		return a.Prompt
	}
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
