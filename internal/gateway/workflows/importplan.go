package workflows

import (
	"context"
	"maps"
	"net/http"
	"strconv"
	"strings"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// ImportAction is the catalog action import-workflow: an agent proposes
// importing a workflow from a URL, and the person approves it in the
// browser, where it is imported as POST /api/workflows/import would. The
// plan pins what it shows: the commit (a ref is resolved when it is
// planned) and the files (the plan of their digests).
func (a *API) ImportAction() actions.Action { return importAction{a} }

type importAction struct{ a *API }

// The params of an import-workflow proposal.
const (
	importURL  = "url"
	importRef  = "ref"
	importPath = "path"
	importOCI  = "oci"
	importTask = "task"
	importPlan = "plan"
)

func (i importAction) Info() actions.Info {
	return actions.Info{
		ID:      actions.ImportWorkflow,
		Summary: "Import a workflow from a folder of a Git repository, or a bundle in an OCI registry, into your shared workflows",
		Params: []actions.Param{
			{Name: importURL, Doc: "The Git repository's https address, such as https://github.com/example/flows"},
			{Name: importRef, Doc: "A branch, a tag or a full commit SHA; default the default branch. The plan pins the commit."},
			{Name: importPath, Doc: "The workflow's folder in the repository; default its root"},
			{Name: importOCI, Doc: "Instead of url: an OCI bundle as registry/repository@sha256:<digest>"},
			{Name: importTask, Doc: "For a folder without workflow.yaml and several pixi tasks: the task a run starts"},
		},
		Hidden: true,
	}
}

// source is the import p names.
func source(p actions.Proposal) ImportSource {
	var s ImportSource
	if p.Params[importURL] != "" {
		s.Git = &GitSource{URL: p.Params[importURL], Ref: p.Params[importRef], Path: p.Params[importPath]}
	}
	if p.Params[importOCI] != "" {
		s.OCI = &OCISource{Ref: p.Params[importOCI]}
	}
	return s
}

// Plan reads the source as the person who proposes it and checks it as an
// import would, changing nothing. The plan it answers names the workflow
// as its target and pins the commit, the files and the task.
func (i importAction) Plan(ctx context.Context, p actions.Proposal) (actions.Planned, error) {
	a := i.a
	if err := a.on(); err != nil {
		return actions.Planned{}, err
	}
	if err := a.member(ctx); err != nil {
		return actions.Planned{}, err
	}
	if a.Bundles == nil {
		return actions.Planned{}, problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgWorkflowNoRegistry))
	}
	if a.Sources == nil {
		return actions.Planned{}, problem.Unavailable()
	}
	got, err := a.fetchSource(ctx, source(p))
	if err != nil {
		return actions.Planned{}, err
	}
	pr, err := a.prepare(got, p.Params[importTask])
	if err != nil {
		return actions.Planned{}, err
	}
	if pr.taskNeeded {
		return actions.Planned{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowImportTask, strings.Join(pr.Tasks, ", ")))
	}
	pinned := p
	pinned.Params = maps.Clone(p.Params)
	if pinned.Params == nil {
		pinned.Params = map[string]string{}
	}
	pinned.Target, pinned.Owner = pr.Name, authn.User(ctx).ID
	pinned.Params[importPlan] = pr.plan.ID
	if pr.Written {
		pinned.Params[importTask] = pr.Spec.Task
	}
	where := got.source.URL
	revision := "digest"
	if got.source.Kind == model.WorkflowSourceGit {
		pinned.Params[importRef] = got.revision
		revision = "commit"
		if got.source.Path != "" {
			where += " (" + got.source.Path + ")"
		}
	}
	paths := make([]string, 0, len(pr.plan.Files))
	for _, f := range pr.plan.Files {
		paths = append(paths, f.Path)
	}
	calls := strings.Join(pr.Spec.Access.Calls, ", ")
	if calls == "" {
		calls = "none"
	}
	changes := []actions.Change{
		{Field: "workflow", To: pr.Name},
		{Field: "source", To: where},
		{Field: revision, To: got.revision},
		{Field: "runs", To: pr.Spec.Task},
		{Field: "files", To: strconv.Itoa(len(paths)) + ": " + strings.Join(paths, ", ")},
		{Field: "connector calls", To: calls},
	}
	if cur, err := a.DB.Workflows().ByName(ctx, pinned.Owner, pr.Name); err == nil {
		changes = append(changes, actions.Change{Field: "version", From: strconv.FormatInt(cur.Latest, 10), To: strconv.FormatInt(cur.Latest+1, 10)})
	}
	return actions.Planned{
		Proposal: pinned, TargetName: pr.Name, Changes: changes,
		Summary: reasons.Msg(reasons.MsgActionImportWorkflow, where),
	}, nil
}

// Apply imports the approved plan in the person's browser session: the
// pinned commit, and only the files the plan named.
func (i importAction) Apply(ctx context.Context, p actions.Proposal) error {
	if err := i.a.importer(ctx); err != nil {
		return err
	}
	_, err := i.a.importFrom(ctx, source(p), p.Params[importTask], p.Params[importPlan], "")
	return err
}

// PlanAudit names the workflow a plan imports in the audit log.
func (i importAction) PlanAudit(p actions.Proposal) plans.Audit {
	return plans.Audit{Kind: "workflow", Name: p.Target, Owner: p.Owner}
}
