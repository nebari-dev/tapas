package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// Workflows is the catalogue of shared workflows: the workflows and
// workflow_versions tables. It keeps each version's pull reference, never
// its files. A version is only ever added; Withdraw removes a workflow with
// all its versions.
type Workflows struct{ s *Store }

// Workflows returns the workflow catalogue.
func (s *Store) Workflows() *Workflows { return &Workflows{s} }

// Publish adds the next version of the publisher's workflow wf.Name,
// making the workflow at version 1 when there is none, and sets its
// description to wf's. A wf or v that fails its Validate is a
// *model.ValidationError, and a v with the latest version's tag (the same
// files) is ErrUnchanged; neither stores anything. Two publishes of one
// workflow at once: one of them is ErrConflict. It is audited as
// workflow.publish.
func (w *Workflows) Publish(ctx context.Context, actor model.Actor, wf model.Workflow, v model.WorkflowVersion) (model.WorkflowVersion, error) {
	if err := wf.Validate(); err != nil {
		return model.WorkflowVersion{}, err
	}
	if err := v.Validate(); err != nil {
		return model.WorkflowVersion{}, err
	}
	if err := wf.Source.ValidateRevision(v.SourceRevision); err != nil {
		return model.WorkflowVersion{}, err
	}
	at := now()
	err := w.s.mutatePerson(ctx, actor, wf.Publisher, func(q *sqlcgen.Queries) (effect, error) {
		if _, err := q.InsertWorkflow(ctx, sqlcgen.InsertWorkflowParams{
			ID: newID(), Publisher: wf.Publisher, Name: wf.Name, Description: wf.Description, CreatedAt: dbtime.From(at),
			SourceKind: wf.Source.Kind, SourceUrl: wf.Source.URL, SourcePath: wf.Source.Path,
		}); err != nil {
			return effect{}, err
		}
		cur, err := q.GetWorkflowByPublisherName(ctx, sqlcgen.GetWorkflowByPublisherNameParams{Publisher: wf.Publisher, Name: wf.Name})
		if err != nil {
			return effect{}, err
		}
		if workflowOf(cur).Source != wf.Source {
			return effect{}, ErrOtherSource
		}
		if cur.Latest > 0 {
			last, err := q.GetWorkflowVersion(ctx, sqlcgen.GetWorkflowVersionParams{WorkflowID: cur.ID, Version: cur.Latest})
			if err != nil {
				return effect{}, err
			}
			if last.Tag == v.Tag || v.SourceRevision != "" && last.SourceRevision == v.SourceRevision {
				return effect{}, ErrUnchanged
			}
		}
		v.WorkflowID, v.Version, v.PublishedAt = cur.ID, cur.Latest+1, dbtime.From(at).Time()
		n, err := q.AdvanceWorkflow(ctx, sqlcgen.AdvanceWorkflowParams{
			Latest: v.Version, Description: wf.Description, UpdatedAt: dbtime.From(at), ID: cur.ID, Latest_2: cur.Latest,
		})
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrConflict
		}
		if err := q.InsertWorkflowVersion(ctx, sqlcgen.InsertWorkflowVersionParams{
			WorkflowID: cur.ID, Version: v.Version, Repository: v.Repository, Digest: v.Digest, Tag: v.Tag,
			Changes: v.Changes, PublishedAt: dbtime.From(at), SourceRevision: v.SourceRevision,
		}); err != nil {
			return effect{}, err
		}
		action, detail := "workflow.publish", map[string]string{"version": strconv.FormatInt(v.Version, 10), "digest": v.Digest}
		if wf.Source.Kind != "" {
			action = "workflow.import"
			detail["source"], detail["revision"] = wf.Source.URL, v.SourceRevision
			if wf.Source.Path != "" {
				detail["path"] = wf.Source.Path
			}
		}
		return effect{audit: &auditRow{action: action, kind: "workflow", name: wf.Name, id: cur.ID, owner: wf.Publisher, detail: detail}}, nil
	})
	if err != nil {
		return model.WorkflowVersion{}, err
	}
	return v, nil
}

// Get returns the workflow, or ErrNotFound.
func (w *Workflows) Get(ctx context.Context, id string) (model.Workflow, error) {
	row, err := w.s.q.GetWorkflow(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Workflow{}, ErrNotFound
	}
	if err != nil {
		return model.Workflow{}, err
	}
	return workflowOf(row), nil
}

// ByName returns the publisher's workflow name, or ErrNotFound.
func (w *Workflows) ByName(ctx context.Context, publisher, name string) (model.Workflow, error) {
	row, err := w.s.q.GetWorkflowByPublisherName(ctx, sqlcgen.GetWorkflowByPublisherNameParams{Publisher: publisher, Name: name})
	if errors.Is(err, sql.ErrNoRows) {
		return model.Workflow{}, ErrNotFound
	}
	if err != nil {
		return model.Workflow{}, err
	}
	return workflowOf(row), nil
}

// List returns every published workflow, the most recently published first.
func (w *Workflows) List(ctx context.Context) ([]model.Workflow, error) {
	rows, err := w.s.q.ListWorkflows(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]model.Workflow, 0, len(rows))
	for _, r := range rows {
		out = append(out, workflowOf(r))
	}
	return out, nil
}

// Version returns one version of the workflow, or ErrNotFound.
func (w *Workflows) Version(ctx context.Context, id string, version int64) (model.WorkflowVersion, error) {
	row, err := w.s.q.GetWorkflowVersion(ctx, sqlcgen.GetWorkflowVersionParams{WorkflowID: id, Version: version})
	if errors.Is(err, sql.ErrNoRows) {
		return model.WorkflowVersion{}, ErrNotFound
	}
	if err != nil {
		return model.WorkflowVersion{}, err
	}
	return versionOf(row), nil
}

// Versions returns the workflow's versions, newest first; none for a
// workflow that does not exist.
func (w *Workflows) Versions(ctx context.Context, id string) ([]model.WorkflowVersion, error) {
	rows, err := w.s.q.ListWorkflowVersions(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]model.WorkflowVersion, 0, len(rows))
	for _, r := range rows {
		out = append(out, versionOf(r))
	}
	return out, nil
}

// Withdraw removes the workflow and all its versions from the catalogue,
// in one transaction, audited as workflow.withdraw; ErrNotFound when there
// is none. Who may withdraw is the caller's to check. It touches no job:
// copies already installed keep their files and keep running. The bundles
// stay in the registry; removing them is the registry's to do.
func (w *Workflows) Withdraw(ctx context.Context, actor model.Actor, id string) error {
	cur, err := w.Get(ctx, id)
	if err != nil {
		return err
	}
	return w.s.mutatePerson(ctx, actor, cur.Publisher, func(q *sqlcgen.Queries) (effect, error) {
		if err := q.DeleteWorkflowVersions(ctx, id); err != nil {
			return effect{}, err
		}
		n, err := q.DeleteWorkflow(ctx, id)
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrNotFound
		}
		return effect{audit: &auditRow{action: "workflow.withdraw", kind: "workflow", name: cur.Name, id: id, owner: cur.Publisher}}, nil
	})
}

// WithdrawFor withdraws every workflow publisher published, each as
// Withdraw does (its own transaction and workflow.withdraw audit row), and
// answers how many it withdrew. A workflow withdrawn meanwhile is skipped,
// so a rerun after a failure finishes the rest. Installed copies are
// untouched.
func (w *Workflows) WithdrawFor(ctx context.Context, actor model.Actor, publisher string) (int, error) {
	rows, err := w.s.q.ListWorkflowsByPublisher(ctx, publisher)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		switch err := w.Withdraw(ctx, actor, r.ID); {
		case errors.Is(err, ErrNotFound):
		case err != nil:
			return n, err
		default:
			n++
		}
	}
	return n, nil
}

func versionOf(r sqlcgen.WorkflowVersion) model.WorkflowVersion {
	return model.WorkflowVersion{
		WorkflowID: r.WorkflowID, Version: r.Version, Repository: r.Repository, Digest: r.Digest, Tag: r.Tag,
		Changes: r.Changes, PublishedAt: r.PublishedAt.Time(), SourceRevision: r.SourceRevision,
	}
}

func workflowOf(r sqlcgen.Workflow) model.Workflow {
	return model.Workflow{
		ID: r.ID, Publisher: r.Publisher, Name: r.Name, Description: r.Description,
		Latest: r.Latest, CreatedAt: r.CreatedAt.Time(), UpdatedAt: r.UpdatedAt.Time(),
		Source: model.WorkflowSource{Kind: r.SourceKind, URL: r.SourceUrl, Path: r.SourcePath},
	}
}
