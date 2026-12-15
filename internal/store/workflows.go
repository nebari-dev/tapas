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

// Workflows is the workflows and workflow_versions tables: jobs their
// publishers shared. A version is only ever added: nothing here changes
// one, and only Delete, which withdraws the whole workflow, removes one.
type Workflows struct{ s *Store }

// Workflows returns the workflows tables.
func (s *Store) Workflows() *Workflows { return &Workflows{s} }

// Publish adds the next version of the publisher's workflow w.Name,
// making the workflow at version 1 when there is none, and sets its
// display name and description to w's. A w or v that fails its Validate
// is a *model.ValidationError and stores nothing. It is audited as
// workflow.publish.
func (w *Workflows) Publish(ctx context.Context, actor model.Actor, wf model.Workflow, v model.WorkflowVersion) (model.WorkflowVersion, error) {
	if err := wf.Validate(); err != nil {
		return model.WorkflowVersion{}, err
	}
	// Defaults on a copy, so the caller's spec is left as it was.
	job := model.Job{}
	if text, err := marshal(v.Spec, "{}"); err != nil {
		return model.WorkflowVersion{}, err
	} else if err := unmarshal(text, &job.Spec); err != nil {
		return model.WorkflowVersion{}, err
	}
	job.ApplyDefaults()
	v.Spec = job.Spec
	if err := v.Validate(); err != nil {
		return model.WorkflowVersion{}, err
	}
	spec, err := marshal(v.Spec, "{}")
	if err != nil {
		return model.WorkflowVersion{}, err
	}
	if v.Source == nil {
		v.Source = []byte{}
	}
	at := now()
	err = w.s.mutatePerson(ctx, actor, wf.Publisher, func(q *sqlcgen.Queries) (effect, error) {
		if _, err := q.InsertWorkflow(ctx, sqlcgen.InsertWorkflowParams{
			ID: newID(), Publisher: wf.Publisher, Name: wf.Name, DisplayName: wf.DisplayName,
			Description: wf.Description, CreatedAt: dbtime.From(at),
		}); err != nil {
			return effect{}, err
		}
		cur, err := q.GetWorkflowByPublisherName(ctx, sqlcgen.GetWorkflowByPublisherNameParams{Publisher: wf.Publisher, Name: wf.Name})
		if err != nil {
			return effect{}, err
		}
		v.WorkflowID, v.Version, v.PublishedAt = cur.ID, cur.Latest+1, dbtime.From(at).Time()
		n, err := q.AdvanceWorkflow(ctx, sqlcgen.AdvanceWorkflowParams{
			Latest: v.Version, DisplayName: wf.DisplayName, Description: wf.Description,
			UpdatedAt: dbtime.From(at), ID: cur.ID, Latest_2: cur.Latest,
		})
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrConflict
		}
		if err := q.InsertWorkflowVersion(ctx, sqlcgen.InsertWorkflowVersionParams{
			WorkflowID: cur.ID, Version: v.Version, Spec: spec, SourceName: v.SourceName, Source: v.Source,
			Notes: v.Notes, PublishedAt: dbtime.From(at),
		}); err != nil {
			return effect{}, err
		}
		return effect{audit: &auditRow{
			action: "workflow.publish", kind: "workflow", name: wf.Name, id: cur.ID, owner: wf.Publisher,
			detail: map[string]string{"version": strconv.FormatInt(v.Version, 10)},
		}}, nil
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

// Version returns one version with its source, or ErrNotFound.
func (w *Workflows) Version(ctx context.Context, id string, version int64) (model.WorkflowVersion, error) {
	row, err := w.s.q.GetWorkflowVersion(ctx, sqlcgen.GetWorkflowVersionParams{WorkflowID: id, Version: version})
	if errors.Is(err, sql.ErrNoRows) {
		return model.WorkflowVersion{}, ErrNotFound
	}
	if err != nil {
		return model.WorkflowVersion{}, err
	}
	out := model.WorkflowVersion{
		WorkflowID: row.WorkflowID, Version: row.Version, SourceName: row.SourceName, Source: row.Source,
		Notes: row.Notes, PublishedAt: row.PublishedAt.Time(),
	}
	return out, unmarshal(row.Spec, &out.Spec)
}

// Versions returns the workflow's versions, newest first, without their
// source.
func (w *Workflows) Versions(ctx context.Context, id string) ([]model.WorkflowVersion, error) {
	rows, err := w.s.q.ListWorkflowVersions(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]model.WorkflowVersion, 0, len(rows))
	for _, r := range rows {
		v := model.WorkflowVersion{
			WorkflowID: r.WorkflowID, Version: r.Version, SourceName: r.SourceName, Notes: r.Notes,
			PublishedAt: r.PublishedAt.Time(),
		}
		if err := unmarshal(r.Spec, &v.Spec); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func workflowOf(r sqlcgen.Workflow) model.Workflow {
	return model.Workflow{
		ID: r.ID, Publisher: r.Publisher, Name: r.Name, DisplayName: r.DisplayName, Description: r.Description,
		Latest: r.Latest, CreatedAt: r.CreatedAt.Time(), UpdatedAt: r.UpdatedAt.Time(),
	}
}

// Delete withdraws the workflow: it and every version go. Copies installed
// from it are jobs of their own and stay. A missing workflow is
// ErrNotFound. It is audited as workflow.delete.
func (w *Workflows) Delete(ctx context.Context, actor model.Actor, id string) error {
	return w.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		cur, err := q.GetWorkflow(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return effect{}, ErrNotFound
		}
		if err != nil {
			return effect{}, err
		}
		if err := q.DeleteWorkflowVersions(ctx, id); err != nil {
			return effect{}, err
		}
		if _, err := q.DeleteWorkflow(ctx, id); err != nil {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: "workflow.delete", kind: "workflow", name: cur.Name, id: id, owner: cur.Publisher}}, nil
	})
}
