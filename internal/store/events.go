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

// TriggerEvent is the trigger of a run an event started: an installed
// workflow copy with the event trigger runs when an event is delivered to
// it.
const TriggerEvent = "event"

// EventLimit is how many runs events may start of one copy: at most Runs
// in any Per.
type EventLimit struct {
	Runs int
	Per  time.Duration
}

// Delivered is what became of an event: the run it requested, or for an
// event the copy already had (Duplicate), the run that one requested.
type Delivered struct {
	Run       string
	Duplicate bool
}

// Events delivers events to installed copies. Every source of events calls
// Deliver, and nothing else starts a run for an event.
type Events struct{ s *Store }

// Events returns the delivery of events to installed copies.
func (s *Store) Events() *Events { return &Events{s} }

// Deliver requests a run of job for ev in one transaction, the way an
// answer wakes a copy: trigger TriggerEvent, the inputs ev fills
// (WorkflowEvent.Params, with the copy's EventInputs) and ev's source, id
// and time recorded on the run. The job must be an installed copy, not
// deleted, whose version has the event trigger (else ErrNotFound). An
// event of the same source and id the copy already had starts nothing and
// answers that run (Duplicate). Beyond limit the answer is ErrLimit, and a
// bad id or value a *model.ValidationError, and nothing is stored. The
// owner's write lock is held while it counts, so two deliveries at once
// cannot both pass the limit. It is audited as job.event by the gateway,
// with the event's source and id and the run.
func (e *Events) Deliver(ctx context.Context, jobID string, ev model.WorkflowEvent, limit EventLimit) (Delivered, error) {
	if err := ev.Validate(); err != nil {
		return Delivered{}, err
	}
	job, err := e.s.Jobs().Get(ctx, jobID)
	if err != nil {
		return Delivered{}, err
	}
	var out Delivered
	err = e.s.mutatePerson(ctx, model.Actor{System: model.SystemGateway}, job.Owner, func(tx *sqlcgen.Queries) (effect, error) {
		job, err := readJob(ctx, tx, jobID)
		if err != nil {
			return effect{}, err
		}
		if !job.DeletedAt.IsZero() || job.Installed == nil || !job.Installed.OnEvent {
			return effect{}, ErrNotFound
		}
		switch had, err := tx.GetRunByEvent(ctx, sqlcgen.GetRunByEventParams{JobID: job.ID, EventSource: ev.Source, EventID: ev.ID}); {
		case err == nil:
			out = Delivered{Run: had.ID, Duplicate: true}
			return effect{}, nil
		case !errors.Is(err, sql.ErrNoRows):
			return effect{}, err
		}
		n, err := tx.CountEventRunsSince(ctx, sqlcgen.CountEventRunsSinceParams{JobID: job.ID, CreatedAt: dbtime.From(now().Add(-limit.Per))})
		if err != nil {
			return effect{}, err
		}
		if n >= int64(limit.Runs) {
			return effect{}, ErrLimit
		}
		params, err := ev.Params(job.Spec.Parameters, job.Installed.EventInputs)
		if err != nil {
			return effect{}, err
		}
		run := model.Run{ID: newID(), JobID: job.ID, Trigger: TriggerEvent, RequestedAt: now(), Parameters: params,
			Event: &model.RunEvent{Source: ev.Source, ID: ev.ID, At: ev.At}}
		if err := insertRun(ctx, tx, run); err != nil {
			return effect{}, err
		}
		out = Delivered{Run: run.ID}
		eff := jobKind.effect("job.event", job, Change{"job_runs", run.ID})
		eff.audit.detail = map[string]any{"source": ev.Source, "event": ev.ID, "run": run.ID}
		return eff, nil
	})
	if err != nil {
		return Delivered{}, err
	}
	return out, nil
}
