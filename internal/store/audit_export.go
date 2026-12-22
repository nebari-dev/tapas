package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/audit"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// AuditExport is the export state of the audit rows and the lease that
// lets one gateway replica send them. A row waits from the moment it is
// written, whoever writes it, by the default of export_state; nothing here
// deletes a row. Lease, Sent and SetAside are not audited; an operator's
// Retry, Discard and DiscardWaitingBefore are. The queries
// (queries/audit_export.sql) write export_state as a literal (0 waiting, 1
// set aside, 2 sent, 3 not for export), so both engines use the partial
// indexes.
type AuditExport struct{ s *Store }

// AuditExport returns the audit rows' export state.
func (s *Store) AuditExport() *AuditExport { return &AuditExport{s} }

// leaseName is the one row of audit_export_lease.
const leaseName = "export"

// Lease takes the export lease for holder, or renews it when holder already
// has it: one conditional statement that sets the lease's end to the
// database's now plus leaseFor, where there is no lease, it has run out by
// the database's now, or it is holder's. The database reads now inside the
// statement, so replicas whose clocks differ judge a lease alike. False when
// another holds a lease that has not run out.
//
// A by-hand statement, as OfflineTokens.Lease's is: the clock expression is
// the engine's own (nowMillisSQL), so sqlc cannot write it for both.
func (x *AuditExport) Lease(ctx context.Context, holder string, leaseFor time.Duration) (bool, error) {
	query := "INSERT INTO audit_export_lease (name, holder, until, refused) VALUES ('" + leaseName + "', $1, " + x.s.nowMillisSQL + " + $2, 0)" +
		" ON CONFLICT (name) DO UPDATE SET holder = excluded.holder, until = excluded.until" +
		" WHERE audit_export_lease.holder = excluded.holder OR audit_export_lease.until < " + x.s.nowMillisSQL
	var taken bool
	err := x.s.inTxFirst(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, query, holder, leaseFor.Milliseconds())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		taken = n > 0
		return err
	}, func(*sqlcgen.Queries) ([]Change, error) { return nil, nil })
	if err != nil {
		return false, fmt.Errorf("audit export lease: %w", err)
	}
	return taken, nil
}

// Pending answers the oldest waiting rows by (at, id), at most limit, with
// their people resolved now (resolvedRow).
func (x *AuditExport) Pending(ctx context.Context, limit int) ([]audit.Row, error) {
	rows, err := x.s.q.AuditExportPending(ctx, sqlcgen.AuditExportPendingParams{Issuer: model.LocalIssuer, Limit: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("audit export pending: %w", err)
	}
	out := make([]audit.Row, len(rows))
	for i, r := range rows {
		out[i] = resolvedRow(r)
	}
	return out, nil
}

// Newest answers the newest waiting row, resolved as Pending's are; false
// when none waits.
func (x *AuditExport) Newest(ctx context.Context) (audit.Row, bool, error) {
	rows, err := x.s.q.AuditExportNewest(ctx, model.LocalIssuer)
	if err != nil {
		return audit.Row{}, false, fmt.Errorf("audit export newest: %w", err)
	}
	if len(rows) == 0 {
		return audit.Row{}, false, nil
	}
	return resolvedRow(sqlcgen.AuditExportPendingRow(rows[0])), true, nil
}

// resolvedRow is a row as Translate takes it. The query resolved each
// person by people.name: to their subject at their issuer, or to people.id
// for a local account's person, whose subject is a username; a person not
// found is empty. A trusted agent is the app ID written with the row, a
// system actor its component. A person's or an account's name is not
// passed on.
func resolvedRow(r sqlcgen.AuditExportPendingRow) audit.Row {
	out := audit.Row{
		ID: r.ID, Action: r.Action, At: r.At.Time(), Allowed: r.Allowed, Via: r.Via,
		ObjectKind: r.ObjectKind, ObjectID: r.ObjectID, ObjectName: r.ObjectName,
		OwnerSubject: r.OwnerSubject, Detail: json.RawMessage(r.Detail),
	}
	switch r.Via {
	case "system":
		out.System = strings.TrimPrefix(r.Actor, "system:")
	case "trusted":
		out.ActorSubject = r.ActorAppID
	default:
		out.ActorSubject = r.ActorSubject
	}
	switch r.ObjectKind {
	case "person":
		out.ObjectName, out.ObjectSubject = "", r.PersonSubject
	case "account":
		out.ObjectName, out.ObjectSubject = "", r.AccountPersonID
	}
	return out
}

// Sent marks sent the rows of ids that are still waiting, in one
// statement; a row an operator discarded or another replica set aside in
// the meantime keeps its state. When it changed a row it returns the
// refusals in a row to 0. Calling it again changes nothing.
func (x *AuditExport) Sent(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	err := x.s.inTxFirst(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, sentQuery(len(ids)), args...)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		return sqlcgen.New(tx).ResetAuditExportRefused(ctx)
	}, func(*sqlcgen.Queries) ([]Change, error) { return nil, nil })
	if err != nil {
		return fmt.Errorf("audit export sent: %w", err)
	}
	return nil
}

// sentQuery marks n rows sent. By hand: sqlc's postgresql engine has no
// list parameter both engines read.
func sentQuery(n int) string {
	var b strings.Builder
	b.WriteString("UPDATE audit_events SET export_state = 2 WHERE export_state = 0 AND id IN (")
	for i := 1; i <= n; i++ {
		if i > 1 {
			b.WriteString(", ")
		}
		b.WriteString("$" + strconv.Itoa(i))
	}
	b.WriteString(")")
	return b.String()
}

// SetAside sets the row id aside with failure (the status or the rule's
// name, never a response body), when it is still waiting, and when refused
// is true (the pipeline refused it) adds 1 to the refusals in a row, in one
// transaction. A row that is no longer waiting is left as it is and is not
// counted.
func (x *AuditExport) SetAside(ctx context.Context, id, failure string, refused bool) error {
	err := x.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.SetAsideAuditEvent(ctx, sqlcgen.SetAsideAuditEventParams{ExportFailedAt: dbtime.From(now()), ExportFailure: failure, ID: id})
		if err != nil || n == 0 || !refused {
			return err
		}
		return q.AddAuditExportRefused(ctx)
	})
	if err != nil {
		return fmt.Errorf("audit export set aside: %w", err)
	}
	return nil
}

// Stats answers how many rows wait and the oldest one's time, how many are
// set aside, and the refusals in a row.
func (x *AuditExport) Stats(ctx context.Context) (audit.Stats, error) {
	// Three reads outside a transaction: a write transaction would take
	// SQLite's write lock (_txlock=immediate) for every replica's report.
	w, err := x.s.q.AuditExportWaitingStats(ctx)
	if err != nil {
		return audit.Stats{}, fmt.Errorf("audit export stats: %w", err)
	}
	st := audit.Stats{Rows: w.Waiting}
	if w.Waiting > 0 {
		st.Oldest = time.UnixMilli(w.Oldest).UTC()
	}
	if st.SetAside, err = x.s.q.AuditExportSetAsideCount(ctx); err != nil {
		return audit.Stats{}, fmt.Errorf("audit export stats: %w", err)
	}
	refused, err := x.s.q.AuditExportRefused(ctx)
	if err != nil {
		return audit.Stats{}, fmt.Errorf("audit export stats: %w", err)
	}
	st.Refused = int(refused)
	return st, nil
}

// SetAside is a row export set aside, as an operator sees it before
// retrying or discarding it.
type SetAside struct {
	ID       string
	At       time.Time
	Action   string
	FailedAt time.Time
	Failure  string // the status or the rule's name, never a response body
}

// SetAsideList answers at most limit set-aside rows, the first set aside
// first.
func (x *AuditExport) SetAsideList(ctx context.Context, limit int) ([]SetAside, error) {
	rows, err := x.s.q.AuditExportSetAsideList(ctx, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("audit export set-aside list: %w", err)
	}
	out := make([]SetAside, len(rows))
	for i, r := range rows {
		out[i] = SetAside{ID: r.ID, At: r.At.Time(), Action: r.Action, FailedAt: r.ExportFailedAt.Time(), Failure: r.ExportFailure}
	}
	return out, nil
}

// The actions of an operator's answer to rows export set aside or left
// waiting, and the object kind they are about.
const (
	actionSetAsideRetry   = "audit.set_aside.retry"
	actionSetAsideDiscard = "audit.set_aside.discard"
	actionWaitingDiscard  = "audit.waiting.discard"
	auditEventKind        = "audit_event"
)

// Retry makes the set-aside row id wait again and clears its failure, so
// export sends it in its place by its own time. It returns the refusals in
// a row to 0 and writes the audit row audit.set_aside.retry about the
// event, in one transaction. ErrNotFound when id is not set aside: one
// waiting, sent, not for export or unknown is left as it is.
func (x *AuditExport) Retry(ctx context.Context, actor model.Actor, id string) error {
	if err := x.answer(ctx, actor, id, actionSetAsideRetry, func(q *sqlcgen.Queries) (int64, error) { return q.RetryAuditEvent(ctx, id) }); err != nil {
		return fmt.Errorf("audit export retry: %w", err)
	}
	return nil
}

// Discard marks the set-aside row id not for export and keeps its failure;
// the row stays in audit_events. Otherwise as Retry, with the audit row
// audit.set_aside.discard.
func (x *AuditExport) Discard(ctx context.Context, actor model.Actor, id string) error {
	if err := x.answer(ctx, actor, id, actionSetAsideDiscard, func(q *sqlcgen.Queries) (int64, error) { return q.DiscardAuditEvent(ctx, id) }); err != nil {
		return fmt.Errorf("audit export discard: %w", err)
	}
	return nil
}

// answer is Retry's and Discard's transaction: change, which changes only
// a set-aside row and answers how many it changed, then the refusals in a
// row back to 0 and the audit row action about the event id.
func (x *AuditExport) answer(ctx context.Context, actor model.Actor, id, action string, change func(*sqlcgen.Queries) (int64, error)) error {
	return x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		n, err := change(q)
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrNotFound
		}
		if err := q.ResetAuditExportRefused(ctx); err != nil {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: action, kind: auditEventKind, id: id}}, nil
	})
}

// WaitingBefore answers how many rows wait with a time earlier than before:
// the rows DiscardWaitingBefore would mark now. It changes nothing.
func (x *AuditExport) WaitingBefore(ctx context.Context, before time.Time) (int64, error) {
	n, err := x.s.q.CountWaitingAuditEventsBefore(ctx, dbtime.From(before))
	if err != nil {
		return 0, fmt.Errorf("audit export count waiting: %w", err)
	}
	return n, nil
}

// DiscardWaitingBefore marks not for export every waiting row whose time is
// earlier than the given time, for a backlog the pipeline will no longer take, and answers how
// many. It returns the refusals in a row to 0 and writes one audit row,
// audit.waiting.discard, with the number as its count, in one transaction,
// also when the number is 0. That row is written after the mark, so it
// waits and is exported like any other. The rows stay in audit_events.
func (x *AuditExport) DiscardWaitingBefore(ctx context.Context, actor model.Actor, before time.Time) (int64, error) {
	var n int64
	err := x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		var err error
		if n, err = q.DiscardWaitingAuditEvents(ctx, dbtime.From(before)); err != nil {
			return effect{}, err
		}
		if err := q.ResetAuditExportRefused(ctx); err != nil {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: actionWaitingDiscard, kind: auditEventKind, detail: map[string]int64{"count": n}}}, nil
	})
	if err != nil {
		return 0, fmt.Errorf("audit export discard waiting: %w", err)
	}
	return n, nil
}

// The actions of the switch, and the setting they name.
const (
	actionExportEnabled  = "audit.export.enabled"
	actionExportDisabled = "audit.export.disabled"
	exportSetting        = "audit.export"
)

// Switch records that export is on or off, as on says, when that is not
// what the newest row of the switch says; none says off. It reads that row
// first outside any transaction and returns when nothing changed, so a
// restart, and a default install that never turns export on, take no lock
// and write nothing. Only a change takes the lock (lockSwitch) and reads
// again inside the transaction before it writes, so of replicas that start
// at once one writes the row. The row is the gateway's, about the setting
// audit.export. It changes no other row: rows written while export was off
// wait on their own and are sent once it is on.
func (x *AuditExport) Switch(ctx context.Context, on bool) error {
	switched, err := switchedOn(ctx, x.s.q)
	if err != nil {
		return fmt.Errorf("audit export switch: %w", err)
	}
	if switched == on {
		return nil
	}
	action := actionExportDisabled
	if on {
		action = actionExportEnabled
	}
	err = x.s.mutateFirst(ctx, model.Actor{System: model.SystemGateway}, func(tx *sql.Tx) error { return x.lockSwitch(ctx, tx) }, func(q *sqlcgen.Queries) (effect, error) {
		switched, err := switchedOn(ctx, q)
		if err != nil || switched == on {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: action, kind: "settings", name: exportSetting}}, nil
	})
	if err != nil {
		return fmt.Errorf("audit export switch: %w", err)
	}
	return nil
}

// switchedOn answers whether the newest row of the switch says export is
// on; false when there is none.
func switchedOn(ctx context.Context, q *sqlcgen.Queries) (bool, error) {
	newest, err := q.AuditExportSwitchNewest(ctx)
	if err != nil {
		return false, err
	}
	return len(newest) > 0 && newest[0] == actionExportEnabled, nil
}

// lockSwitch takes the lease row's lock on tx until it commits or rolls
// back, so two replicas changing the switch cannot both read its old state. On Postgres it
// is an upsert that sets nothing anew: it creates the row as a refusal
// would (an empty holder and until 0, which Lease takes as free) when it is
// absent, and otherwise locks it without changing its holder, its end or
// its refusals; a replica that inserts it at the same moment waits for the
// other's commit, then locks the row. On SQLite it is no statement: the
// write transaction took the database's write lock when it began
// (_txlock=immediate, open.go).
func (x *AuditExport) lockSwitch(ctx context.Context, tx *sql.Tx) error {
	if x.s.personLockSQL == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO audit_export_lease (name, holder, until, refused) VALUES ('"+leaseName+"', '', 0, 0)"+
		" ON CONFLICT (name) DO UPDATE SET refused = audit_export_lease.refused")
	if err != nil {
		return fmt.Errorf("lock audit export switch: %w", err)
	}
	return nil
}
