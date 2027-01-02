package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// Plan states.
const (
	PlanPending  = "pending"
	PlanApplied  = "applied"
	PlanRejected = "rejected"
	PlanFailed   = "failed"
)

// ErrLimit is a reservation that would go over its limit.
var ErrLimit = errors.New("store: over the limit")

// Plan is one row of the plans table: a proposed change waiting for its
// owner's approval. ID is the hash of the id handed out (internal/plans).
type Plan struct {
	ID, Owner, Source, State string
	// App is the row id of the app that asked as the person using it, which
	// may have MaxPendingPerApp waiting for them; "" for any other plan.
	App       string
	Body      json.RawMessage
	Error     string
	CreatedAt time.Time
	// DecidedAt is when it left pending; zero before.
	DecidedAt time.Time
}

// PlanAudit names the object a decided plan acts on, for its audit row.
type PlanAudit struct {
	Kind, Name, ID, Namespace, Owner string
	Detail                           map[string]string
	// Error is what the audit row says went wrong when the plan itself
	// keeps more, for its owner alone; "" audits the plan's own error.
	Error string
}

// Plans is the plans table.
type Plans struct{ s *Store }

// Plans returns the plans table.
func (s *Store) Plans() *Plans { return &Plans{s} }

// Create stores p. Proposing is not audited: nothing changes until a person
// approves, and that decision is.
func (p *Plans) Create(ctx context.Context, in Plan) error {
	return p.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		if err := within(ctx, q, in.Owner, p.s.planCap(ctx, q, in.Owner), p.s.appPlanCap(ctx, q, in.Owner, in.App)); err != nil {
			return err
		}
		return q.InsertPlan(ctx, sqlcgen.InsertPlanParams{
			ID: in.ID, Owner: in.Owner, Source: in.Source, State: in.State, Body: string(in.Body),
			CreatedAt: dbtime.From(in.CreatedAt), AppID: in.App,
		})
	})
}

// Get returns the plan with this id, or ErrNotFound.
func (p *Plans) Get(ctx context.Context, id string) (Plan, error) {
	r, err := p.s.q.GetPlan(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Plan{}, ErrNotFound
	}
	if err != nil {
		return Plan{}, err
	}
	return planOf(r), nil
}

func planOf(r sqlcgen.Plan) Plan {
	return Plan{
		ID: r.ID, Owner: r.Owner, App: r.AppID, Source: r.Source, State: r.State, Body: json.RawMessage(r.Body), Error: r.Error,
		CreatedAt: r.CreatedAt.Time(), DecidedAt: timeOf(r.DecidedAt),
	}
}

// Pending returns owner's plans still waiting for a decision, oldest first.
func (p *Plans) Pending(ctx context.Context, owner string) ([]Plan, error) {
	rows, err := p.s.q.ListPendingPlans(ctx, sqlcgen.ListPendingPlansParams{Owner: owner, State: PlanPending})
	if err != nil {
		return nil, err
	}
	out := make([]Plan, 0, len(rows))
	for _, r := range rows {
		out = append(out, planOf(r))
	}
	return out, nil
}

// Decided returns owner's plans decided at or after since, the newest
// decision first, at most limit of them.
func (p *Plans) Decided(ctx context.Context, owner string, since time.Time, limit int32) ([]Plan, error) {
	rows, err := p.s.q.ListDecidedPlans(ctx, sqlcgen.ListDecidedPlansParams{Owner: owner, DecidedAt: nullTime(since), Limit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]Plan, 0, len(rows))
	for _, r := range rows {
		out = append(out, planOf(r))
	}
	return out, nil
}

// Withdraw ends pending plan id as failed with errText and marks it
// withdrawn: whoever asked no longer waits, or it could never be approved.
// It is not audited, since nobody decided it, and Decided leaves it out.
// When it was no longer pending the answer is ErrConflict.
func (p *Plans) Withdraw(ctx context.Context, actor model.Actor, id, errText string) (Plan, error) {
	err := p.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.WithdrawPlan(ctx, sqlcgen.WithdrawPlanParams{State: PlanFailed, Error: errText, DecidedAt: nullTime(now()), ID: id, State_2: PlanPending})
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrConflict
		}
		return effect{}, nil
	})
	if err != nil {
		return Plan{}, err
	}
	return p.Get(ctx, id)
}

// Transition moves plan id from state from to state to, once: when another
// request moved it first, the answer is ErrConflict. The decision is audited
// as "ActionApplied", "ActionRejected" or "ActionFailed" on the object a, with
// the plan's source in the detail; with a zero a it is not audited (a
// step on the way, such as claiming the plan). errText is kept on the plan,
// and audited unless a.Error says what the audit row keeps instead.
func (p *Plans) Transition(ctx context.Context, actor model.Actor, id, from, to, errText string, a PlanAudit) (Plan, error) {
	err := p.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		cur, err := q.GetPlan(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return effect{}, ErrNotFound
		}
		if err != nil {
			return effect{}, err
		}
		n, err := q.TransitionPlan(ctx, sqlcgen.TransitionPlanParams{
			State: to, Error: errText, DecidedAt: nullTime(now()), ID: id, State_2: from,
		})
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrConflict
		}
		if a.Kind == "" {
			return effect{}, nil
		}
		detail := map[string]string{"plan": id, "source": cur.Source}
		for k, v := range a.Detail {
			detail[k] = v
		}
		if said := cmp.Or(a.Error, errText); said != "" {
			detail["error"] = said
		}
		return effect{audit: &auditRow{action: auditAction(to), kind: a.Kind, name: a.Name, id: a.ID,
			namespace: a.Namespace, owner: a.Owner, detail: detail}}, nil
	})
	if err != nil {
		return Plan{}, err
	}
	return p.Get(ctx, id)
}

func auditAction(state string) string {
	switch state {
	case PlanApplied:
		return "ActionApplied"
	case PlanRejected:
		return "ActionRejected"
	}
	return "ActionFailed"
}

// Sweep deletes plans decided before before and returns how many. A plan
// still pending is never deleted: it waits for its owner.
func (p *Plans) Sweep(ctx context.Context, before time.Time) (int64, error) {
	var n int64
	err := p.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		if n, err = q.DeleteDecidedPlans(ctx, nullTime(before)); err != nil {
			return err
		}
		return q.DeleteOrphanPlanFiles(ctx)
	})
	return n, err
}

// PutFiles keeps the files of plan id (a JSON object) with their digest,
// apart from the plan's body.
func (p *Plans) PutFiles(ctx context.Context, id, digest, files string) error {
	return p.s.q.InsertPlanFiles(ctx, sqlcgen.InsertPlanFilesParams{PlanID: id, Digest: digest, Files: files})
}

// Files returns the files PutFiles kept for plan id and their digest, or
// ErrNotFound.
func (p *Plans) Files(ctx context.Context, id string) (digest, files string, err error) {
	r, err := p.s.q.GetPlanFiles(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return r.Digest, r.Files, err
}

// AIUsage counts the model tokens each person used per day.
type AIUsage struct{ s *Store }

// AIUsage returns the ai_usage table.
func (s *Store) AIUsage() *AIUsage { return &AIUsage{s} }

// Reserve adds tokens to person's count for day if the count stays within
// limit, in one statement, so concurrent callers on any replica cannot pass
// it together. Otherwise it returns ErrLimit and counts nothing.
func (u *AIUsage) Reserve(ctx context.Context, person, day string, tokens, limit int64) error {
	if tokens > limit {
		return ErrLimit
	}
	return u.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.ReserveAIUsage(ctx, sqlcgen.ReserveAIUsageParams{Person: person, Day: day, Tokens: tokens, MaxTokens: limit})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLimit
		}
		return err
	})
}

// Release takes back tokens reserved but not used.
func (u *AIUsage) Release(ctx context.Context, person, day string, tokens int64) error {
	return u.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		return q.ReleaseAIUsage(ctx, sqlcgen.ReleaseAIUsageParams{Tokens: tokens, Person: person, Day: day})
	})
}

// Charge adds tokens used above a reservation, whatever the limit: they
// were spent, so they count.
func (u *AIUsage) Charge(ctx context.Context, person, day string, tokens int64) error {
	return u.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		return q.ChargeAIUsage(ctx, sqlcgen.ChargeAIUsageParams{Person: person, Day: day, Tokens: tokens})
	})
}

// Used is person's count for day.
func (u *AIUsage) Used(ctx context.Context, person, day string) (int64, error) {
	n, err := u.s.q.GetAIUsage(ctx, sqlcgen.GetAIUsageParams{Person: person, Day: day})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}
