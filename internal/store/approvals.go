package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// Approval request states (internal/approvals).
const (
	ApprovalPending   = "pending"
	ApprovalApproved  = "approved"
	ApprovalDeclined  = "declined"
	ApprovalExpired   = "expired"
	ApprovalCancelled = "cancelled"
)

// ApprovalRequest is one row of approval_requests: a business decision an
// app asked people to make. Steps is internal/approvals' JSON; Step is the
// index of the step waiting for a decision.
type ApprovalRequest struct {
	ID                                        string
	AppNamespace, AppName, AppShort, AppOwner string
	// AppDisplay, AppOwnerName and RequesterName are the names shown when
	// it was made.
	AppDisplay, AppOwnerName, RequesterName string
	Requester, Title, Details               string
	ExternalRef, CallbackPath               string
	State                                   string
	Step                                    int
	Steps                                   json.RawMessage
	CreatedAt, ExpiresAt                    time.Time
	// DecidedAt is when it left pending; zero before.
	DecidedAt time.Time
	// CallbackDue is when a callback to the app is next due; zero when none
	// is owed. CallbackAttempts counts the sends of the one owed.
	CallbackDue      time.Time
	CallbackAttempts int
}

// ApprovalApprover names who may decide step Step: Kind "person" with a
// person's name, or "group" with a provider group.
type ApprovalApprover struct {
	Step       int
	Kind, Name string
}

// ApprovalAudit is the audit row of a change: Action (empty writes none)
// and its detail. The object is the request, under its app's namespace
// and owner.
type ApprovalAudit struct {
	Action string
	Detail map[string]string
}

// ApprovalMove is where a request goes from its pending step: its new
// state, step and steps, at At (its decision time once it leaves pending,
// and when the callback it owes the app is due). DecidedBy is the person
// whose decision moved it, empty for a cancel or expiry; their inbox leaves
// the request out from then on.
type ApprovalMove struct {
	State     string
	Step      int
	Steps     json.RawMessage
	At        time.Time
	DecidedBy string
}

// Approvals is the approval_requests table and its approvers.
type Approvals struct{ s *Store }

// Approvals returns the approval requests table.
func (s *Store) Approvals() *Approvals { return &Approvals{s} }

// ApprovalCaps are the most requests that may be pending at once for one
// app and for all the apps of one owner.
type ApprovalCaps struct{ PerApp, PerOwner int64 }

// Create stores r with its approvers, audited as actor with a.Detail under
// "approval.create". At either cap the answer is ErrLimit; the counts and
// insert hold the owner's lock row, so two creates cannot both pass a cap.
func (a *Approvals) Create(ctx context.Context, actor model.Actor, r ApprovalRequest, approvers []ApprovalApprover, caps ApprovalCaps, au ApprovalAudit) error {
	return a.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		if err := q.LockOwner(ctx, "approval-requests:"+r.AppOwner); err != nil {
			return effect{}, err
		}
		n, err := q.CountPendingApprovalRequests(ctx, sqlcgen.CountPendingApprovalRequestsParams{
			AppNamespace: r.AppNamespace, AppName: r.AppName, State: ApprovalPending,
		})
		if err != nil {
			return effect{}, err
		}
		all, err := q.CountPendingApprovalRequestsByOwner(ctx, sqlcgen.CountPendingApprovalRequestsByOwnerParams{
			AppOwner: r.AppOwner, State: ApprovalPending,
		})
		if err != nil {
			return effect{}, err
		}
		if n >= caps.PerApp || all >= caps.PerOwner {
			return effect{}, ErrLimit
		}
		err = q.InsertApprovalRequest(ctx, sqlcgen.InsertApprovalRequestParams{
			ID: r.ID, AppNamespace: r.AppNamespace, AppName: r.AppName, AppShort: r.AppShort, AppOwner: r.AppOwner,
			AppDisplay: r.AppDisplay, AppOwnerName: r.AppOwnerName, Requester: r.Requester, RequesterName: r.RequesterName, Title: r.Title, Details: r.Details, ExternalRef: r.ExternalRef,
			CallbackPath: r.CallbackPath, State: r.State, Step: int64(r.Step), Steps: string(r.Steps),
			CreatedAt: dbtime.From(r.CreatedAt), ExpiresAt: dbtime.From(r.ExpiresAt),
		})
		if err != nil {
			return effect{}, err
		}
		for _, ap := range approvers {
			if err := q.InsertApprovalApprover(ctx, sqlcgen.InsertApprovalApproverParams{
				RequestID: r.ID, Step: int64(ap.Step), Kind: ap.Kind, Name: ap.Name,
			}); err != nil {
				return effect{}, err
			}
		}
		au.Action = "approval.create"
		return effect{audit: approvalAuditRow(r, au)}, nil
	})
}

func approvalAuditRow(r ApprovalRequest, au ApprovalAudit) *auditRow {
	if au.Action == "" {
		return nil
	}
	detail := map[string]string{"app": r.AppShort}
	for k, v := range au.Detail {
		detail[k] = v
	}
	return &auditRow{action: au.Action, kind: "approval", name: r.ID, namespace: r.AppNamespace, owner: r.AppOwner, detail: detail}
}

// Get returns the request with this id, or ErrNotFound.
func (a *Approvals) Get(ctx context.Context, id string) (ApprovalRequest, error) {
	r, err := a.s.q.GetApprovalRequest(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ApprovalRequest{}, ErrNotFound
	}
	if err != nil {
		return ApprovalRequest{}, err
	}
	return approvalOf(r), nil
}

func approvalOf(r sqlcgen.ApprovalRequest) ApprovalRequest {
	return ApprovalRequest{
		ID: r.ID, AppNamespace: r.AppNamespace, AppName: r.AppName, AppShort: r.AppShort, AppOwner: r.AppOwner,
		AppDisplay: r.AppDisplay, AppOwnerName: r.AppOwnerName, Requester: r.Requester, RequesterName: r.RequesterName, Title: r.Title, Details: r.Details, ExternalRef: r.ExternalRef, CallbackPath: r.CallbackPath,
		State: r.State, Step: int(r.Step), Steps: json.RawMessage(r.Steps),
		CreatedAt: r.CreatedAt.Time(), ExpiresAt: r.ExpiresAt.Time(), DecidedAt: timeOf(r.DecidedAt),
		CallbackDue: timeOf(r.CallbackDue), CallbackAttempts: int(r.CallbackAttempts),
	}
}

func approvalsOf(rows []sqlcgen.ApprovalRequest) []ApprovalRequest {
	out := make([]ApprovalRequest, 0, len(rows))
	for _, r := range rows {
		out = append(out, approvalOf(r))
	}
	return out
}

// ApprovalInbox is whose inbox Waiting reads, and how much of it: up to
// Limit requests, at most PerOwner of them from one app owner's apps.
type ApprovalInbox struct {
	Person          string
	Limit, PerOwner int
}

// Waiting returns the pending requests whose current step names the
// approver (kind, name), oldest first, leaving out those in.Person asked
// for or decided a step of, within in's limits. Expiry is not checked here.
func (a *Approvals) Waiting(ctx context.Context, kind, name string, in ApprovalInbox) ([]ApprovalRequest, error) {
	rows, err := a.s.q.ListWaitingApprovalRequests(ctx, sqlcgen.ListWaitingApprovalRequestsParams{
		State: ApprovalPending, Kind: kind, Name: name, Requester: in.Person, Person: in.Person,
		Column6: int64(in.PerOwner), Column7: int64(in.Limit),
	})
	if err != nil {
		return nil, err
	}
	return approvalsOf(rows), nil
}

// Move takes pending request id from step from to m, once: when another
// change moved it first (or it is not pending), the answer is ErrConflict.
// A request with a callback path owes its app a callback, due at m.At. The
// change is audited as actor under au.Action, unless that is empty.
func (a *Approvals) Move(ctx context.Context, actor model.Actor, id string, from int, m ApprovalMove, au ApprovalAudit) (ApprovalRequest, error) {
	err := a.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		cur, err := q.GetApprovalRequest(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return effect{}, ErrNotFound
		}
		if err != nil {
			return effect{}, err
		}
		var decided, due dbtime.NullTime
		if m.State != ApprovalPending {
			decided = nullTime(m.At)
		}
		if cur.CallbackPath != "" {
			due = nullTime(m.At)
		}
		n, err := q.MoveApprovalRequest(ctx, sqlcgen.MoveApprovalRequestParams{
			State: m.State, Step: int64(m.Step), Steps: string(m.Steps), DecidedAt: decided, CallbackDue: due,
			ID: id, FromState: ApprovalPending, FromStep: int64(from),
		})
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrConflict
		}
		if m.DecidedBy != "" {
			if err := q.InsertApprovalDecider(ctx, sqlcgen.InsertApprovalDeciderParams{RequestID: id, Person: m.DecidedBy}); err != nil {
				return effect{}, err
			}
		}
		return effect{audit: approvalAuditRow(approvalOf(cur), au)}, nil
	})
	if err != nil {
		return ApprovalRequest{}, err
	}
	return a.Get(ctx, id)
}

// PastExpiry returns up to limit pending requests that expired by now,
// the longest expired first.
func (a *Approvals) PastExpiry(ctx context.Context, now time.Time, limit int) ([]ApprovalRequest, error) {
	rows, err := a.s.q.ListApprovalRequestsPastExpiry(ctx, sqlcgen.ListApprovalRequestsPastExpiryParams{
		State: ApprovalPending, ExpiresAt: dbtime.From(now), Limit: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	return approvalsOf(rows), nil
}

// DueCallbacks returns the requests that owe their app a callback due by
// now: for up to apps apps, the longest waiting first, up to perApp each,
// so one app with many cannot keep the others waiting.
func (a *Approvals) DueCallbacks(ctx context.Context, now time.Time, apps, perApp int) ([]ApprovalRequest, error) {
	due, err := a.s.q.ListAppsDueApprovalCallbacks(ctx, sqlcgen.ListAppsDueApprovalCallbacksParams{
		CallbackDue: nullTime(now), Limit: int32(apps),
	})
	if err != nil {
		return nil, err
	}
	var out []ApprovalRequest
	for _, app := range due {
		rows, err := a.s.q.ListDueApprovalCallbacksOfApp(ctx, sqlcgen.ListDueApprovalCallbacksOfAppParams{
			CallbackDue: nullTime(now), AppNamespace: app.AppNamespace, AppName: app.AppName, Limit: int32(perApp),
		})
		if err != nil {
			return nil, err
		}
		out = append(out, approvalsOf(rows)...)
	}
	return out, nil
}

// ClaimCallback takes the callback of request id that was due at due for
// this sender: it is next due at next (a retry, should the send fail) and
// its attempts count one more. False when another sender took it first or
// a newer change replaced it.
func (a *Approvals) ClaimCallback(ctx context.Context, id string, due, next time.Time) (bool, error) {
	var n int64
	err := a.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		n, err = q.ClaimApprovalCallback(ctx, sqlcgen.ClaimApprovalCallbackParams{
			CallbackDue: nullTime(next), ID: id, CallbackDue_2: nullTime(due),
		})
		return err
	})
	return n == 1, err
}

// CallbackSent clears the callback of request id claimed with next, unless
// a newer change made a callback due again since.
func (a *Approvals) CallbackSent(ctx context.Context, id string, next time.Time) error {
	return a.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		return q.ClearApprovalCallback(ctx, sqlcgen.ClearApprovalCallbackParams{ID: id, CallbackDue: nullTime(next)})
	})
}

// Sweep deletes requests that ended before before, with their approvers,
// and returns how many. A pending request is never deleted.
func (a *Approvals) Sweep(ctx context.Context, before time.Time) (int64, error) {
	var n int64
	err := a.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.DeleteApprovalDecidersEndedBefore(ctx, nullTime(before)); err != nil {
			return err
		}
		if err := q.DeleteApprovalApproversEndedBefore(ctx, nullTime(before)); err != nil {
			return err
		}
		var err error
		n, err = q.DeleteApprovalRequestsEndedBefore(ctx, nullTime(before))
		return err
	})
	return n, err
}
