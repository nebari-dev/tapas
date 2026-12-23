package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// maxNotices bounds what one read of a person's notices returns.
const maxNotices = 100

// Notices is the workflow_notices table: what jobs' runs told people.
type Notices struct{ s *Store }

// Notices returns the workflow_notices table.
func (s *Store) Notices() *Notices { return &Notices{s} }

// Tell stores n, told by its job's run. Its job must exist, not be deleted
// and be n.Owner's (else ErrNotFound). It is audited as job.notice.tell on
// the job, naming the person told and whether they are the job's owner.
func (ns *Notices) Tell(ctx context.Context, actor model.Actor, n model.Notice) (model.Notice, error) {
	if err := n.Validate(); err != nil {
		return model.Notice{}, err
	}
	n.ID, n.CreatedAt = newID(), now()
	err := ns.s.mutate(ctx, actor, func(tx *sqlcgen.Queries) (effect, error) {
		job, err := readJob(ctx, tx, n.JobID)
		if err != nil {
			return effect{}, err
		}
		if !job.DeletedAt.IsZero() || job.Owner != n.Owner {
			return effect{}, ErrNotFound
		}
		err = tx.InsertNotice(ctx, sqlcgen.InsertNoticeParams{
			ID: n.ID, JobID: n.JobID, RunID: n.RunID, Owner: n.Owner, Person: n.Person, AskedAs: n.AskedAs,
			Text: n.Text, Link: n.Link, CreatedAt: dbtime.From(n.CreatedAt),
		})
		if err != nil {
			return effect{}, err
		}
		eff := jobKind.effect("job.notice.tell", job, Change{"workflow_notices", n.ID})
		eff.audit.detail = map[string]any{"notice": n.ID, "person": n.Person, "owner_told": n.Person == job.Owner, "run": n.RunID}
		return eff, nil
	})
	if err != nil {
		return model.Notice{}, err
	}
	row, err := ns.s.q.GetNotice(ctx, n.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Notice{}, ErrNotFound
	}
	if err != nil {
		return model.Notice{}, err
	}
	return noticeOf(row), nil
}

// Recent returns the notices told person since since, newest first, at
// most maxNotices.
func (ns *Notices) Recent(ctx context.Context, person string, since time.Time) ([]model.Notice, error) {
	rows, err := ns.s.q.ListRecentNotices(ctx, sqlcgen.ListRecentNoticesParams{Person: person, CreatedAt: dbtime.From(since), Limit: maxNotices})
	if err != nil {
		return nil, err
	}
	out := make([]model.Notice, len(rows))
	for i, r := range rows {
		out[i] = noticeOf(r)
	}
	return out, nil
}

func noticeOf(r sqlcgen.WorkflowNotice) model.Notice {
	return model.Notice{
		ID: r.ID, JobID: r.JobID, RunID: r.RunID, Owner: r.Owner, Person: r.Person, AskedAs: r.AskedAs,
		Text: r.Text, Link: r.Link, CreatedAt: r.CreatedAt.Time(),
	}
}
