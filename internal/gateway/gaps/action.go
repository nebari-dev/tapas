package gaps

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// ReportGap is the catalog action a coding agent proposes to report a gap
// for the person it works for (MCP tool report_gap, or POST /api/plans).
// Its target is always ReportTarget; its params are GapReport's fields, with
// chats as a JSON array of GapChatPick. Nothing is filed until the person
// approves the plan; then it is filed as theirs, through the same checks and
// daily limit as the browser's report.
const (
	ReportGap    = "report-gap"
	ReportTarget = "report"
)

// Action is ReportGap, filed through a.
func (a *API) Action() actions.Action { return reportAction{a: a} }

type reportAction struct{ a *API }

func (reportAction) Info() actions.Info {
	return actions.Info{
		ID:      ReportGap,
		Summary: "Report a bug or ask for a feature, for the person to approve before it is sent",
		Params: []actions.Param{
			{Name: "kind", Doc: "bug or feature"},
			{Name: "title", Doc: "One line, at most 200 characters"},
			{Name: "happened", Doc: "Bug: what happened (required)"},
			{Name: "expected", Doc: "Bug: what the person expected (required)"},
			{Name: "steps", Doc: "Bug: the steps that make it happen"},
			{Name: "problem", Doc: "Feature: the problem it solves (required)"},
			{Name: "solution", Doc: "Feature: the solution proposed"},
			{Name: "context", Doc: "Feature: anything else that helps"},
			{Name: "chats", Doc: `JSON array of the person's conversations to attach: [{"conversation": "<id>", "title": "...", "messages": ["<id>", ...]}]`},
		},
		Hidden: true,
	}
}

// PlanAudit names a report plan in the audit log.
func (reportAction) PlanAudit(p actions.Proposal) plans.Audit {
	return plans.Audit{Kind: "gap_report", Name: p.Params["title"]}
}

// Plan checks the report as the form's route would, and files nothing.
func (r reportAction) Plan(_ context.Context, p actions.Proposal) (actions.Planned, error) {
	if r.a.Off {
		return actions.Planned{}, off()
	}
	if p.Target != ReportTarget {
		return actions.Planned{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgActionNotAllowed))
	}
	rep, err := reportOf(p.Params)
	if err != nil {
		return actions.Planned{}, err
	}
	if rep, err = check(rep); err != nil {
		return actions.Planned{}, err
	}
	what := "Report a bug: "
	if rep.Kind == "feature" {
		what = "Ask for a feature: "
	}
	out := actions.Planned{Proposal: p, Summary: what + rep.Title}
	for _, c := range []struct{ field, value string }{
		{"Title", rep.Title}, {"What happened", rep.Happened}, {"What you expected", rep.Expected}, {"Steps", rep.Steps},
		{"Problem", rep.Problem}, {"Proposed solution", rep.Solution}, {"Context", rep.Context},
	} {
		if c.value != "" {
			out.Changes = append(out.Changes, actions.Change{Field: c.field, To: c.value})
		}
	}
	for _, c := range rep.Chats {
		out.Changes = append(out.Changes, actions.Change{Field: "Attached chat", To: c.Title})
	}
	return out, nil
}

// Apply files the report as the person approving it.
func (r reportAction) Apply(ctx context.Context, p actions.Proposal) error {
	rep, err := reportOf(p.Params)
	if err != nil {
		return err
	}
	_, err = r.a.file(ctx, rep)
	return err
}

// reportOf is the report a plan's params describe.
func reportOf(params map[string]string) (GapReport, error) {
	r := GapReport{
		Kind: params["kind"], Title: params["title"],
		Happened: params["happened"], Expected: params["expected"], Steps: params["steps"],
		Problem: params["problem"], Solution: params["solution"], Context: params["context"],
	}
	if s := params["chats"]; s != "" {
		if err := json.Unmarshal([]byte(s), &r.Chats); err != nil {
			return GapReport{}, problem.FieldError("params.chats", reasons.MsgGapChatsNotJSON)
		}
	}
	return r, nil
}
