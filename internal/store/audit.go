package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// AuditEvent is one row of the audit log. Writes made through the store
// record theirs in the same transaction; Append is for the rest, such as a
// refused request.
type AuditEvent struct {
	ID         string
	At         time.Time
	Actor      string
	Via        string
	Action     string
	ObjectKind string
	ObjectName string
	// ObjectID, ObjectNamespace and ObjectOwner tell apart objects whose
	// short names repeat (apps, jobs); empty for kinds keyed by name alone.
	ObjectID        string
	ObjectNamespace string
	ObjectOwner     string
	Allowed         bool
	Detail          json.RawMessage
}

// Audit reads and appends the audit log.
type Audit struct{ s *Store }

// Audit returns the audit log.
func (s *Store) Audit() *Audit { return &Audit{s} }

// Append records an event. A zero ID and At are filled in. A trusted agent's
// row records its app's ID, as recordAudit does.
func (a *Audit) Append(ctx context.Context, e AuditEvent) error {
	if e.ID == "" {
		e.ID = newID()
	}
	if e.At.IsZero() {
		e.At = now()
	}
	detail := string(e.Detail)
	if detail == "" {
		detail = "{}"
	}
	// A trusted agent's row names its app as ActorStrings writes it; an actor
	// without the prefix names no app.
	var app string
	if e.Via == "trusted" {
		if a, ok := strings.CutPrefix(e.Actor, "app:"); ok {
			app = a
		}
	}
	return a.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.InsertAudit(ctx, sqlcgen.InsertAuditParams{
			ID: e.ID, At: dbtime.From(e.At), Actor: e.Actor, Via: e.Via, Action: e.Action,
			ObjectKind: e.ObjectKind, ObjectName: e.ObjectName, ObjectID: e.ObjectID, ObjectNamespace: e.ObjectNamespace,
			ObjectOwner: e.ObjectOwner, Allowed: e.Allowed, Detail: detail,
		}); err != nil {
			return err
		}
		return setActorApp(ctx, q, e.ID, app)
	})
}

// List returns the newest events first, at most limit.
func (a *Audit) List(ctx context.Context, limit int) ([]AuditEvent, error) {
	return auditEventsOf(a.s.q.ListAudit(ctx, int32(limit)))
}

// AuditFilter picks audit events: those that match every field that is set. A
// zero field is not set.
type AuditFilter struct {
	Action, Actor, ObjectKind, ObjectID string
	Allowed                             *bool
	// From is inclusive and To exclusive.
	From, To time.Time
}

// AuditCursor is a place in the audit log: the At and ID of the last event
// already read. The zero cursor is before the newest event.
type AuditCursor struct {
	At time.Time
	ID string
}

// Page returns the events that match f, newest first by (At, ID), starting
// after the cursor, at most limit. The next page starts after the last event
// of this one. The caller bounds limit: it must be positive.
func (a *Audit) Page(ctx context.Context, f AuditFilter, after AuditCursor, limit int) ([]AuditEvent, error) {
	// To and the cursor are both upper bounds, so the query gets only the
	// lower of the two: with both, a planner may start at To and read past
	// every earlier page. No id sorts before "", so (To, "") excludes all of To.
	beforeAt, beforeID := int64(math.MaxInt64), ""
	if !f.To.IsZero() {
		beforeAt = ceilMilli(f.To)
	}
	if after.ID != "" || !after.At.IsZero() {
		// Rounded down, as Append stores it: the cursor names a row.
		if at := after.At.UnixMilli(); at < beforeAt {
			beforeAt, beforeID = at, after.ID
		}
	}
	var allowed sql.NullBool
	if f.Allowed != nil {
		allowed = sql.NullBool{Bool: *f.Allowed, Valid: true}
	}
	return auditEventsOf(a.s.q.AuditPage(ctx, sqlcgen.AuditPageParams{
		FromAt:   dbtime.From(time.UnixMilli(ceilMilli(f.From))), // a zero From is before every row
		BeforeAt: beforeAt, BeforeID: beforeID,
		Action: f.Action, Actor: f.Actor, ObjectKind: f.ObjectKind, ObjectID: f.ObjectID, Allowed: allowed,
		MaxRows: int32(limit),
	}))
}

// ceilMilli is the first whole Unix millisecond at or after t. Rows hold whole
// milliseconds, so a row is before t exactly when it is before ceilMilli(t).
func ceilMilli(t time.Time) int64 {
	ms := t.UnixMilli()
	if time.UnixMilli(ms).Before(t) {
		ms++
	}
	return ms
}

func auditEventsOf(rows []sqlcgen.AuditEvent, err error) ([]AuditEvent, error) {
	if err != nil {
		return nil, err
	}
	out := make([]AuditEvent, len(rows))
	for i, r := range rows {
		out[i] = AuditEvent{
			ID: r.ID, At: r.At.Time(), Actor: r.Actor, Via: r.Via, Action: r.Action,
			ObjectKind: r.ObjectKind, ObjectName: r.ObjectName, ObjectID: r.ObjectID, ObjectNamespace: r.ObjectNamespace,
			ObjectOwner: r.ObjectOwner, Allowed: r.Allowed, Detail: json.RawMessage(r.Detail),
		}
	}
	return out, nil
}
