package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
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

// MaxWaitingEvents is how many runs events requested of one copy may wait to
// start, for room under the run caps or for the copy to be able to run.
const MaxWaitingEvents = 100

// ErrPaused is an event for a copy its owner paused, and ErrEventsWaiting
// one for a copy with MaxWaitingEvents waiting. Nothing is stored of it, so
// the same event is taken when it is sent again later.
var (
	ErrPaused        = errors.New("store: the job is paused")
	ErrEventsWaiting = errors.New("store: as many events wait as may")
)

// RememberEvents is how long a copy remembers an event it took (longer when
// its limit's time is longer): the same source and id again within it
// starts nothing, even once the run is pruned. Senders that follow Standard
// Webhooks try again for a little over three days.
const RememberEvents = 4 * 24 * time.Hour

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
// and time and the copy's version recorded on the run, which starts at no
// other version (Jobs.InstallVersion, the controller). The job must be an installed copy, not
// deleted, whose version has the event trigger (else ErrNotFound). An
// event of the same source and id the copy took within RememberEvents
// starts nothing and answers that run (Duplicate), whatever else holds. Any
// other event to a paused copy is ErrPaused, one beyond limit, counted over
// the events the copy took (pruning its runs does not reset it), ErrLimit,
// one more than may wait to start ErrEventsWaiting, and a bad id or value a
// *model.ValidationError, and nothing is stored. The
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
		job, err := eventJob(ctx, tx, jobID)
		if err != nil {
			return effect{}, err
		}
		at := now()
		forget := sqlcgen.DeleteEventDeliveriesBeforeParams{JobID: job.ID, CreatedAt: dbtime.From(at.Add(-max(RememberEvents, limit.Per)))}
		if err := tx.DeleteEventDeliveriesBefore(ctx, forget); err != nil {
			return effect{}, err
		}
		switch had, err := tx.GetEventDelivery(ctx, sqlcgen.GetEventDeliveryParams{JobID: job.ID, Source: ev.Source, EventID: ev.ID}); {
		case err == nil:
			out = Delivered{Run: had.RunID, Duplicate: true}
			return effect{}, nil
		case !errors.Is(err, sql.ErrNoRows):
			return effect{}, err
		}
		if job.Spec.IsPaused() {
			return effect{}, ErrPaused
		}
		n, err := tx.CountEventDeliveriesSince(ctx, sqlcgen.CountEventDeliveriesSinceParams{JobID: job.ID, CreatedAt: dbtime.From(at.Add(-limit.Per))})
		if err != nil {
			return effect{}, err
		}
		if n >= int64(limit.Runs) {
			return effect{}, ErrLimit
		}
		waiting, err := tx.CountWaitingEventRuns(ctx, job.ID)
		if err != nil {
			return effect{}, err
		}
		if waiting >= MaxWaitingEvents {
			return effect{}, ErrEventsWaiting
		}
		params, err := ev.Params(job.Spec.Parameters, job.Installed.EventInputs)
		if err != nil {
			return effect{}, err
		}
		run := model.Run{ID: newID(), JobID: job.ID, Trigger: TriggerEvent, RequestedAt: at, Parameters: params,
			Event: &model.RunEvent{Source: ev.Source, ID: ev.ID, At: ev.At, Version: job.Installed.Version}}
		if err := insertRun(ctx, tx, run); err != nil {
			return effect{}, err
		}
		err = tx.InsertEventDelivery(ctx, sqlcgen.InsertEventDeliveryParams{
			JobID: job.ID, Source: ev.Source, EventID: ev.ID, RunID: run.ID, CreatedAt: dbtime.From(at),
		})
		if err != nil {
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

// EventHook is an installed copy's signed web address as its owner sees it:
// its random id, whether it works yet, when it was made and until when each
// secret before the current one works, the last first. Never a secret.
type EventHook struct {
	ID              string
	Approved        bool
	CreatedAt       time.Time
	OldSecretsUntil []time.Time
}

// KeepOldEventSecret is how long an address takes a secret after a new one
// was made, so a sender can change over without losing events, and
// MaxOldEventSecrets how many such old secrets work at once.
const (
	KeepOldEventSecret = 24 * time.Hour
	MaxOldEventSecrets = 5
)

// ErrOldSecrets refuses a new secret while MaxOldEventSecrets old ones work:
// dropping one before its time would cut off a sender that uses it.
var ErrOldSecrets = errors.New("store: as many old secrets work as may")

// ErrHookLive refuses to change or remove an address that works already to
// anyone but its owner in the browser.
var ErrHookLive = errors.New("store: the event address works already")

// EventSecretPrefix starts an address's secret, before its base64
// (Standard Webhooks' form of a shared secret).
const EventSecretPrefix = "whsec_"

// SetHook makes job a secret, shown once. Where its address works already
// the address stays, its secret so far works for keepOld more, and the ones
// before that until their own time is over; with MaxOldEventSecrets of them
// it is ErrOldSecrets, and nothing changes. Otherwise it gets a new address, replacing
// one that waits, whose id stops resolving at once. byOwner is whether the
// copy's owner asks, in the browser: their address works at once, and one
// anybody else made waits for them (ApproveHook); anybody else gets
// ErrHookLive for an address that works. The secret is stored sealed
// (SetHookKey), as a preview's. The job must be an installed copy, not
// deleted, whose version takes events (else ErrNotFound). It is audited as
// job.event_address.set with approved, or job.event_address.rotate, never
// with an address or a secret.
func (e *Events) SetHook(ctx context.Context, actor model.Actor, jobID string, byOwner bool, keepOld time.Duration) (EventHook, string, error) {
	hookID, _, err := NewHook()
	if err != nil {
		return EventHook{}, "", err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return EventHook{}, "", err
	}
	secret := EventSecretPrefix + base64.StdEncoding.EncodeToString(key)
	var h EventHook
	err = e.mutateHook(ctx, actor, jobID, func(tx *sqlcgen.Queries) (effect, error) {
		job, err := eventJob(ctx, tx, jobID)
		if err != nil {
			return effect{}, err
		}
		had, err := tx.GetEventHook(ctx, job.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return effect{}, err
		}
		live := err == nil && had.Approved != 0
		change := Change{"workflow_event_hooks", job.ID}
		if live && !byOwner {
			return effect{}, ErrHookLive
		}
		at := now()
		if live {
			sealed, err := e.s.sealHook(had.HookID, secret)
			if err != nil {
				return effect{}, err
			}
			old, err := oldSecrets(ctx, tx, had.HookID, at)
			if err != nil {
				return effect{}, err
			}
			if len(old) >= MaxOldEventSecrets {
				return effect{}, ErrOldSecrets
			}
			if err := tx.DeleteOldEventSecretsBefore(ctx, sqlcgen.DeleteOldEventSecretsBeforeParams{HookID: had.HookID, WorksUntil: dbtime.From(at)}); err != nil {
				return effect{}, err
			}
			keep := sqlcgen.InsertOldEventSecretParams{HookID: had.HookID, Secret: had.Secret, WorksUntil: dbtime.From(at.Add(keepOld))}
			if err := tx.InsertOldEventSecret(ctx, keep); err != nil {
				return effect{}, err
			}
			if err := tx.SetEventSecret(ctx, sqlcgen.SetEventSecretParams{Secret: sealed, HookID: had.HookID}); err != nil {
				return effect{}, err
			}
			h = EventHook{ID: had.HookID, Approved: true, CreatedAt: had.CreatedAt.Time()}
			h.OldSecretsUntil, err = oldSecrets(ctx, tx, had.HookID, at)
			return jobKind.effect("job.event_address.rotate", job, change), err
		}
		sealed, err := e.s.sealHook(hookID, secret)
		if err != nil {
			return effect{}, err
		}
		h = EventHook{ID: hookID, Approved: byOwner, CreatedAt: at}
		n, err := tx.UpsertEventHook(ctx, sqlcgen.UpsertEventHookParams{
			JobID: job.ID, HookID: hookID, Secret: sealed, Approved: boolInt(byOwner), CreatedAt: dbtime.From(at),
		})
		if err == nil && n == 0 {
			err = ErrHookLive
		}
		eff := jobKind.effect("job.event_address.set", job, change)
		eff.audit.detail = map[string]any{"approved": byOwner}
		return eff, err
	})
	if err != nil {
		return EventHook{}, "", err
	}
	return h, secret, nil
}

// ApproveHook turns on job's address hookID, made waiting: the owner names
// the address they saw, so one replaced meanwhile is not turned on. No such
// waiting address is ErrNotFound. Audited as job.event_address.approve.
func (e *Events) ApproveHook(ctx context.Context, actor model.Actor, jobID, hookID string) error {
	return e.mutateHook(ctx, actor, jobID, func(tx *sqlcgen.Queries) (effect, error) {
		job, err := eventJob(ctx, tx, jobID)
		if err != nil {
			return effect{}, err
		}
		n, err := tx.ApproveEventHook(ctx, sqlcgen.ApproveEventHookParams{JobID: job.ID, HookID: hookID})
		if err == nil && n == 0 {
			err = ErrNotFound
		}
		return jobKind.effect("job.event_address.approve", job, Change{"workflow_event_hooks", job.ID}), err
	})
}

// RemoveHook ends job's address; none is ErrNotFound. Anybody but the
// copy's owner in the browser (byOwner) removes only one that waits:
// ErrHookLive for an address that works. Audited as
// job.event_address.remove. A deleted job's address goes with it.
func (e *Events) RemoveHook(ctx context.Context, actor model.Actor, jobID string, byOwner bool) error {
	return e.mutateHook(ctx, actor, jobID, func(tx *sqlcgen.Queries) (effect, error) {
		job, err := readJob(ctx, tx, jobID)
		if err != nil {
			return effect{}, err
		}
		remove := tx.DeleteWaitingEventHook
		if byOwner {
			remove = tx.DeleteEventHook
		}
		n, err := remove(ctx, job.ID)
		if err == nil && n == 0 {
			switch _, err = tx.GetEventHook(ctx, job.ID); {
			case err == nil:
				err = ErrHookLive
			case errors.Is(err, sql.ErrNoRows):
				err = ErrNotFound
			}
		}
		return jobKind.effect("job.event_address.remove", job, Change{"workflow_event_hooks", job.ID}), err
	})
}

// EndOldSecrets ends every secret job's address had before its current one,
// at once; with none left it does nothing. No address is ErrNotFound.
// Audited as job.event_address.end_old_secrets.
func (e *Events) EndOldSecrets(ctx context.Context, actor model.Actor, jobID string) error {
	return e.mutateHook(ctx, actor, jobID, func(tx *sqlcgen.Queries) (effect, error) {
		job, err := readJob(ctx, tx, jobID)
		if err != nil {
			return effect{}, err
		}
		h, err := tx.GetEventHook(ctx, job.ID)
		if errors.Is(err, sql.ErrNoRows) {
			err = ErrNotFound
		}
		if err != nil {
			return effect{}, err
		}
		n, err := tx.DeleteOldEventSecrets(ctx, h.HookID)
		if err != nil || n == 0 {
			return effect{}, err
		}
		return jobKind.effect("job.event_address.end_old_secrets", job, Change{"workflow_event_hooks", job.ID}), nil
	})
}

// mutateHook is a write to job jobID's address under its owner's write lock,
// so two changes of one address never interleave: each new secret keeps the
// one before it.
func (e *Events) mutateHook(ctx context.Context, actor model.Actor, jobID string, fn func(*sqlcgen.Queries) (effect, error)) error {
	job, err := e.s.Jobs().Get(ctx, jobID)
	if err != nil {
		return err
	}
	return e.s.mutatePerson(ctx, actor, job.Owner, fn)
}

// oldSecrets is until when each old secret of the address hookID works that
// does at time at, the last first.
func oldSecrets(ctx context.Context, q *sqlcgen.Queries, hookID string, at time.Time) ([]time.Time, error) {
	rows, err := q.ListOldEventSecretTimes(ctx, sqlcgen.ListOldEventSecretTimesParams{HookID: hookID, WorksUntil: dbtime.From(at)})
	var out []time.Time
	for _, t := range rows {
		out = append(out, t.Time())
	}
	return out, err
}

// Hook is job's address; none is ErrNotFound.
func (e *Events) Hook(ctx context.Context, jobID string) (EventHook, error) {
	row, err := e.s.q.GetEventHook(ctx, jobID)
	if errors.Is(err, sql.ErrNoRows) {
		return EventHook{}, ErrNotFound
	}
	if err != nil {
		return EventHook{}, err
	}
	h := EventHook{ID: row.HookID, Approved: row.Approved != 0, CreatedAt: row.CreatedAt.Time()}
	h.OldSecretsUntil, err = oldSecrets(ctx, e.s.q, row.HookID, now())
	return h, err
}

// ByHook is the job and the secrets of the address hookID while it works:
// made or approved by the owner, of a copy not deleted. The secrets are the
// current one and each old one whose time is not over. Any other id is
// ErrNotFound, after the same query and a failed opening of a sealed
// secret, so it costs about what a working one does.
func (e *Events) ByHook(ctx context.Context, hookID string) (jobID string, secrets []string, err error) {
	rows, err := e.s.q.ListLiveEventSecrets(ctx, sqlcgen.ListLiveEventSecretsParams{HookID: hookID, WorksUntil: dbtime.From(now())})
	if err != nil {
		return "", nil, err
	}
	if len(rows) == 0 {
		e.s.openMiss(hookID)
		return "", nil, ErrNotFound
	}
	for _, row := range rows {
		secret, clear, err := e.s.openHook(hookID, row.Secret)
		if err != nil {
			return "", nil, err
		}
		if clear {
			return "", nil, errors.New("store: an event address secret is not sealed")
		}
		secrets = append(secrets, string(secret))
	}
	return rows[0].JobID, secrets, nil
}

// eventJob is job jobID for an address: an installed copy, not deleted,
// whose version takes events, else ErrNotFound.
func eventJob(ctx context.Context, tx *sqlcgen.Queries, jobID string) (model.Job, error) {
	job, err := readJob(ctx, tx, jobID)
	if err == nil && (!job.DeletedAt.IsZero() || job.Installed == nil || !job.Installed.OnEvent) {
		err = ErrNotFound
	}
	return job, err
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
