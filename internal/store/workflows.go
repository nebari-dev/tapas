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
// or deletes one.
type Workflows struct{ s *Store }

// Workflows returns the workflows tables.
func (s *Store) Workflows() *Workflows { return &Workflows{s} }

// Publish adds the next version of the publisher's workflow w.Name,
// making the workflow at version 1 when there is none, and sets its
// display name and description to w's. A w or v that fails its Validate
// is a *model.ValidationError, and a v with the same files as the latest
// version (Content.ContentDigest) is ErrUnchanged; neither stores
// anything. It is audited as workflow.publish.
func (w *Workflows) Publish(ctx context.Context, actor model.Actor, wf model.Workflow, v model.WorkflowVersion) (model.WorkflowVersion, error) {
	if err := wf.Validate(); err != nil {
		return model.WorkflowVersion{}, err
	}
	if err := v.Validate(); err != nil {
		return model.WorkflowVersion{}, err
	}
	content, err := marshal(v.Content, "{}")
	if err != nil {
		return model.WorkflowVersion{}, err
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
		if cur.Latest > 0 {
			last, err := q.GetWorkflowVersion(ctx, sqlcgen.GetWorkflowVersionParams{WorkflowID: cur.ID, Version: cur.Latest})
			if err != nil {
				return effect{}, err
			}
			if last.ContentDigest == v.Content.ContentDigest {
				return effect{}, ErrUnchanged
			}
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
			WorkflowID: cur.ID, Version: v.Version, Repository: v.Repository, Digest: v.Digest, Template: v.Template,
			Content: content, ContentDigest: v.Content.ContentDigest, Notes: v.Notes, PublishedAt: dbtime.From(at),
		}); err != nil {
			return effect{}, err
		}
		return effect{audit: &auditRow{
			action: "workflow.publish", kind: "workflow", name: wf.Name, id: cur.ID, owner: wf.Publisher,
			detail: map[string]string{"version": strconv.FormatInt(v.Version, 10), "digest": v.Digest},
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

// Version returns one version, or ErrNotFound.
func (w *Workflows) Version(ctx context.Context, id string, version int64) (model.WorkflowVersion, error) {
	row, err := w.s.q.GetWorkflowVersion(ctx, sqlcgen.GetWorkflowVersionParams{WorkflowID: id, Version: version})
	if errors.Is(err, sql.ErrNoRows) {
		return model.WorkflowVersion{}, ErrNotFound
	}
	if err != nil {
		return model.WorkflowVersion{}, err
	}
	return versionOf(row)
}

// Latest returns the newest version of the publisher's workflow name, or
// ErrNotFound when they have published none.
func (w *Workflows) Latest(ctx context.Context, publisher, name string) (model.WorkflowVersion, error) {
	wf, err := w.s.q.GetWorkflowByPublisherName(ctx, sqlcgen.GetWorkflowByPublisherNameParams{Publisher: publisher, Name: name})
	if errors.Is(err, sql.ErrNoRows) {
		return model.WorkflowVersion{}, ErrNotFound
	}
	if err != nil {
		return model.WorkflowVersion{}, err
	}
	return w.Version(ctx, wf.ID, wf.Latest)
}

// Versions returns the workflow's versions, newest first.
func (w *Workflows) Versions(ctx context.Context, id string) ([]model.WorkflowVersion, error) {
	rows, err := w.s.q.ListWorkflowVersions(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]model.WorkflowVersion, 0, len(rows))
	for _, r := range rows {
		v, err := versionOf(r)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func versionOf(r sqlcgen.WorkflowVersion) (model.WorkflowVersion, error) {
	v := model.WorkflowVersion{
		WorkflowID: r.WorkflowID, Version: r.Version, Repository: r.Repository, Digest: r.Digest,
		Template: r.Template, Notes: r.Notes, PublishedAt: r.PublishedAt.Time(),
	}
	return v, unmarshal(r.Content, &v.Content)
}

func workflowOf(r sqlcgen.Workflow) model.Workflow {
	return model.Workflow{
		ID: r.ID, Publisher: r.Publisher, Name: r.Name, DisplayName: r.DisplayName, Description: r.Description,
		Latest: r.Latest, CreatedAt: r.CreatedAt.Time(), UpdatedAt: r.UpdatedAt.Time(),
	}
}
