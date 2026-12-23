package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"hash/fnv"

	"github.com/google/uuid"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// newID returns a UUID v7: ids sort by creation time.
var newID = func() string { return uuid.Must(uuid.NewV7()).String() }

// effect is what a write did: the audit row to record with it, if any, and
// the changes to announce once it commits.
type effect struct {
	audit   *auditRow
	changes []Change
}

// auditRow names the object acted on. Apps and jobs repeat short names
// across owners, so their rows also carry id, namespace and owner.
type auditRow struct {
	action, kind, name   string
	id, namespace, owner string
	detail               any
}

// Writes that take no actor and write no audit row, by design: app session
// and ticket create and delete, session update, redeem and sweep
// (per-request plumbing and expiry), app and job status, preview webhook pokes
// and sync results, repository token hand-offs, Nebi token renewals, RecordRun,
// MarkRunNotified, API token last-use times and the expiry sweep, device login starts, polls,
// spends and sweep, usage intervals and cluster facts (the controller's own
// bookkeeping at high volume), offline token collection at sign-in
// (OfflineTokens.Put, including a collection a block refused and the waiting
// row it adds), rotation (OfflineTokens.Rotate), deletion of a token
// Keycloak refused (OfflineTokens.DeleteRev), the refresh lease
// (OfflineTokens.Lease and Release), adding a token a mint rotated
// after a revoke (OfflineTokens.AddRevoking) and deletion of a waiting row
// once Keycloak answered for a revoke already audited when it was marked
// (OfflineTokens.DeleteRevoking), a run's refused connector calls
// (Jobs.RefuseRun; the call's connector.call row is the record) and its
// forwarded call counts (Jobs.AddRunCall), and a person's model list
// (PersonModels.Put and Delete), and the export of audit rows: its lease, the
// rows it marks sent or sets aside (AuditExport.Lease, Sent and SetAside),
// the lease row the switch locks, and creates if absent, on Postgres,
// and migration 00047's mark of every row from before it as not for export.
// Sign-in and sign-out (ui session create and
// delete), sign-out everywhere (Sessions.DeleteFor), gid allocation
// (Groups.Ensure), token creation and revocation and run history deletion (Jobs.PruneRuns) are audited.
// Some audit rows stand for no store write and are appended with Audit.Append:
// among them each connector tool call (connector.call, written by the
// connectors' broker once the call's outcome is known; a call whose row
// cannot be written fails).
// Connector connections: refresh claims, refreshed tokens, status changes
// and OAuth sign-in states (start, take and sweep) are plumbing and not
// audited; connecting and disconnecting are.
// Approval requests: callback claims and clears (Approvals.ClaimCallback,
// CallbackSent) and the sweep of ended requests are plumbing and not
// audited; creating a request and every change of its state are.

// mutate runs fn in one transaction. The audit row fn asks for is written in
// the same transaction, so the write and its audit row commit together or
// not at all; the changes are announced after the commit.
func (s *Store) mutate(ctx context.Context, actor model.Actor, fn func(*sqlcgen.Queries) (effect, error)) error {
	return s.mutateFirst(ctx, actor, nil, fn)
}

// mutatePerson is mutate for a write that names a person: it takes that
// person's write lock as the transaction's first statement, so no two writes
// for one person interleave on either engine (lockPerson).
func (s *Store) mutatePerson(ctx context.Context, actor model.Actor, person string, fn func(*sqlcgen.Queries) (effect, error)) error {
	return s.mutateFirst(ctx, actor, func(tx *sql.Tx) error { return s.lockPerson(ctx, tx, person) }, fn)
}

// personLockPrefix keeps the person lock's keys apart from any other user of
// Postgres advisory locks.
const personLockPrefix = "javo person offline tokens"

// personLockKey is the advisory lock key of a person's writes: FNV-1a over
// personLockPrefix and the name. Two names whose keys collide only wait for
// each other.
func personLockKey(person string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(personLockPrefix))
	_, _ = h.Write([]byte(person))
	return int64(h.Sum64())
}

// lockPerson takes person's write lock on tx until it commits or rolls back.
// On Postgres it is pg_advisory_xact_lock on the person's key, run by hand
// as pg_notify is (notify_postgres.go). On SQLite it is no statement: the
// write transaction took the database's write lock when it began
// (_txlock=immediate, open.go).
func (s *Store) lockPerson(ctx context.Context, tx *sql.Tx, person string) error {
	if s.personLockSQL == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, s.personLockSQL, personLockKey(person)); err != nil {
		return fmt.Errorf("lock person: %w", err)
	}
	return nil
}

// mutateFirst is mutate that runs first on the transaction before fn, when
// it is not nil.
func (s *Store) mutateFirst(ctx context.Context, actor model.Actor, first func(*sql.Tx) error, fn func(*sqlcgen.Queries) (effect, error)) error {
	return s.inTxFirst(ctx, first, func(q *sqlcgen.Queries) ([]Change, error) {
		eff, err := fn(q)
		if err != nil {
			return nil, err
		}
		if eff.audit != nil {
			if err := recordAudit(ctx, q, actor, *eff.audit); err != nil {
				return nil, err
			}
		}
		return eff.changes, nil
	})
}

// ActorStrings is how an Actor reads on an audit row: the name, and how they
// acted (a token, a browser session, or a system component).
func ActorStrings(a model.Actor) (actor, via string) {
	switch {
	case a.System != "":
		return a.System, "system"
	case a.App != "":
		return "app:" + a.App, "trusted"
	case a.Token != "":
		return a.Person, "token:" + a.Token
	}
	return a.Person, "session"
}

func recordAudit(ctx context.Context, q *sqlcgen.Queries, actor model.Actor, r auditRow) error {
	who, via := ActorStrings(actor)
	detail, err := marshal(r.detail, "{}")
	if err != nil {
		return err
	}
	id := newID()
	if err := q.InsertAudit(ctx, sqlcgen.InsertAuditParams{
		ID: id, At: dbtime.From(now()), Actor: who, Via: via, Action: r.action,
		ObjectKind: r.kind, ObjectName: r.name, ObjectID: r.id, ObjectNamespace: r.namespace,
		ObjectOwner: r.owner, Allowed: true, Detail: detail,
	}); err != nil {
		return err
	}
	return setActorApp(ctx, q, id, actor.App)
}

// setActorApp records on the row id the ID of the app whose object name is
// app, for a trusted agent's row; nothing for any other.
func setActorApp(ctx context.Context, q *sqlcgen.Queries, id, app string) error {
	if app == "" {
		return nil
	}
	return q.SetAuditActorApp(ctx, sqlcgen.SetAuditActorAppParams{ObjectName: app, ID: id})
}

// marshal encodes v as JSON text; nil is empty.
func marshal(v any, empty string) (string, error) {
	if v == nil {
		return empty, nil
	}
	b, err := json.Marshal(v)
	return string(b), err
}

// unmarshal decodes JSON text written by marshal; empty text leaves v alone.
func unmarshal(text string, v any) error {
	if text == "" {
		return nil
	}
	return json.Unmarshal([]byte(text), v)
}
