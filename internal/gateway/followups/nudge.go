package followups

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// DoneAction is the plan action that nudges a person about an overdue
// follow-up: approving it marks the item done; declining keeps it open,
// and it comes back after NudgeEvery.
const DoneAction = "follow-up-done"

// NudgeEvery is how long after one nudge an item still open may be nudged
// again. A nudge still waiting for a decision is never doubled.
const NudgeEvery = 72 * time.Hour

// KeepDone is how long an item marked done stays on the list.
const KeepDone = 30 * 24 * time.Hour

// sweepBatch is the most items one sweep nudges about.
const sweepBatch = 100

// Nudger puts a plan in the person's approval queue for each open item past
// its due date (overdue from the day after it, in UTC).
type Nudger struct {
	DB    *store.Store
	Plans *plans.Service
	Now   func() time.Time
}

func (n *Nudger) now() time.Time {
	if n.Now != nil {
		return n.Now()
	}
	return time.Now()
}

// Sweep nudges about the overdue items not looked at for NudgeEvery, at most
// sweepBatch of them, and prunes items done more than KeepDone ago. An item
// is claimed before its plan is made, so two replicas never both nudge; an
// item whose plan cannot be made (the person's queue is full) is looked at
// again after NudgeEvery.
func (n *Nudger) Sweep(ctx context.Context) error {
	now := n.now()
	since := now.Add(-NudgeEvery)
	items, err := n.DB.FollowUps().ListOverdue(ctx, now.UTC().Format(dateLayout), since, sweepBatch)
	if err != nil {
		return err
	}
	for _, it := range items {
		ok, err := n.DB.FollowUps().ClaimNudge(ctx, it.ID, now, since)
		if err != nil {
			return err
		}
		if !ok || n.waiting(ctx, it) {
			continue
		}
		p, err := n.Plans.Create(ctx, it.Person, plans.SourceFollowUps, plans.Requester{}, planned(it))
		if err != nil {
			slog.Warn("follow_up.nudge_failed", "user", it.Person, "err", err)
			continue
		}
		if err := n.DB.FollowUps().SetNudgePlan(ctx, it.ID, plans.StoredID(p.ID)); err != nil {
			return err
		}
	}
	_, err = n.DB.FollowUps().PruneDone(ctx, now.Add(-KeepDone))
	return err
}

// waiting reports whether the item's last nudge still waits for a decision.
func (n *Nudger) waiting(ctx context.Context, it store.FollowUp) bool {
	if it.NudgePlan == "" {
		return false
	}
	p, err := n.Plans.Get(ctx, it.Person, it.NudgePlan)
	return err == nil && p.State == plans.Pending
}

// Run sweeps every interval until ctx ends.
func (n *Nudger) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := n.Sweep(ctx); err != nil {
				slog.Error("sweep follow-ups", "err", err)
			}
		}
	}
}

// planned is the nudge about it, as the approval page shows it.
func planned(it store.FollowUp) actions.Planned {
	from := ""
	if it.Meeting != "" {
		from = fmt.Sprintf(" from %s", it.Meeting)
	}
	return actions.Planned{
		Proposal:   actions.Proposal{Action: DoneAction, Target: it.ID},
		TargetName: it.Title,
		Summary:    fmt.Sprintf("%s's follow-up%s was due %s.", it.Owner, from, it.Due),
		Changes:    []actions.Change{{Field: "state", From: store.FollowUpOpen, To: store.FollowUpDone}},
	}
}

// Action is DoneAction. Only the Nudger makes its plans: a proposal through
// the plans route is refused. Applying it marks the approving person's item
// done.
type Action struct{ DB *store.Store }

// Info implements actions.Action. Hidden: no agent or model is offered it.
func (Action) Info() actions.Info {
	return actions.Info{ID: DoneAction, Summary: "Mark an overdue follow-up done", Hidden: true}
}

// Plan implements actions.Action: refused, since Tapas makes these itself.
func (Action) Plan(context.Context, actions.Proposal) (actions.Planned, error) {
	return actions.Planned{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgActionNotAllowed))
}

// Apply implements actions.Action: the person approving marks their item
// done. One already done stays done.
func (a Action) Apply(ctx context.Context, p actions.Proposal) error {
	err := a.DB.FollowUps().Done(ctx, authn.User(ctx).ID, p.Target, time.Now())
	if errors.Is(err, store.ErrNotFound) {
		return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgFollowUpNotFound))
	}
	return err
}

// PlanAudit names the item a decided nudge acts on.
func (Action) PlanAudit(p actions.Proposal) plans.Audit {
	return plans.Audit{Kind: "follow-up", Name: p.Target}
}
