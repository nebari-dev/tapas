// Package audit serves the audit events to the people who may read them
// (nebari-dev/tapas#350): today Tapas's own, from the audit_events table, to
// platform admins. It answers in the fields of the Nebari audit event
// format, so a row's detail, which can hold free text, is never shown: only
// what the format's own translation takes from it is.
package audit

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/danielgtaylor/huma/v2"

	format "github.com/nebari-dev/javo/internal/audit"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

const eventsRoute = "/api/audit/events"

// App is the app of Tapas's own events.
const App = "tapas"

// The values of scope and source.
const (
	scopePlatform = "platform"
	sourceTapas   = "tapas"
)

// The patterns a text filter must match: the audit event format's, so no
// filter can hold more than a value of its field can. A person is an
// identity name, not a field of the format; it has no colon, which keeps a
// system component or an app (system:cli, app:x) from being asked for as one.
var (
	wordPattern   = regexp.MustCompile(`^[a-z0-9_.]{1,64}$`)
	idPattern     = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,128}$`)
	personPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,128}$`)
)

// Rows is Tapas's own audit log; *store.Audit in production.
type Rows interface {
	Page(ctx context.Context, f store.AuditFilter, after store.AuditCursor, limit int) ([]store.AuditEvent, error)
}

// Names turns identifiers into the names people know, and back. ok is false
// when there is none. Subject and Object are for display only, so for them
// ok is also false when the lookup failed; Person is asked for a filter,
// where a failure must not read as "nobody", so it answers the failure.
type Names interface {
	// Person is the identity name of the person app's events call subject.
	// For App that is also a local account's person, by their row id.
	Person(ctx context.Context, app, subject string) (name string, ok bool, err error)
	// Subject is what Tapas's events call the person with this identity
	// name: their subject at the identity provider, or their row id for a
	// local account, whose own subject is its username. A subject at
	// another provider than the configured one is none: Person would not
	// find it, and there it could be somebody else's.
	Subject(ctx context.Context, person string) (subject string, ok bool)
	// Object is the name of Tapas's object of kind with this id.
	Object(ctx context.Context, kind, id string) (name string, ok bool)
}

// API is the audit routes.
type API struct {
	// Enabled is audit.page.enabled: off, the routes answer that they are off.
	Enabled bool
	Roles   config.Roles
	Rows    Rows
	Names   Names
	// Now is the clock; nil means time.Now. Reading the local table needs
	// none.
	Now func() time.Time
}

// AuditLogEvent is one audit event. (It is not named AuditEvent: types of
// one name share one schema in the API document, and the admin package has
// that name.)
type AuditLogEvent struct {
	ID        string      `json:"id"`
	At        time.Time   `json:"at"`
	App       string      `json:"app" doc:"The application it happened in"`
	Action    string      `json:"action" doc:"Its name in the audit event format: plan.applied, plan.rejected or plan.failed for a decided plan"`
	Result    string      `json:"result" enum:"allowed,refused"`
	Outcome   string      `json:"outcome,omitempty" doc:"How it ended, as a fixed word such as ok"`
	Operation string      `json:"operation,omitempty" doc:"For a connector call, the tool that was called; absent when the connector does not offer it, and for calls recorded before Tapas noted that"`
	Count     *int64      `json:"count,omitempty" doc:"How many things it was about"`
	Bytes     *int64      `json:"bytes,omitempty" doc:"How many bytes it was about"`
	Actor     AuditActor  `json:"actor"`
	Via       AuditVia    `json:"via"`
	Object    AuditObject `json:"object"`
}

// AuditActor is who did it.
type AuditActor struct {
	Kind      string `json:"kind" enum:"person,system,app" doc:"app: a coding agent its owner let act without asking"`
	Subject   string `json:"subject,omitempty" doc:"The person's subject at the configured identity provider, or their id in Tapas for a local account; absent when Tapas knows none, or could not look it up"`
	Name      string `json:"name,omitempty" doc:"The person's identity name, or the app's object name"`
	Component string `json:"component,omitempty" doc:"The system component, for kind system"`
}

// AuditVia is how they did it.
type AuditVia struct {
	Kind    string `json:"kind,omitempty" enum:"session,token,system,trusted" doc:"Absent when the event does not say it in a way Tapas knows"`
	TokenID string `json:"tokenId,omitempty" doc:"The API token used, for kind token"`
}

// AuditObject is what it was done to.
type AuditObject struct {
	Kind         string `json:"kind"`
	ID           string `json:"id,omitempty"`
	Name         string `json:"name,omitempty" doc:"Never given for kind file; also absent when Tapas knows none, or could not look it up"`
	OwnerSubject string `json:"ownerSubject,omitempty" doc:"The owner's subject, as actor.subject; absent when Tapas knows none, or could not look it up"`
	OwnerName    string `json:"ownerName,omitempty" doc:"The owner's identity name"`
}

// AuditLogPage is one page of events, newest first.
type AuditLogPage struct {
	Items  []AuditLogEvent `json:"items"`
	Next   string          `json:"next,omitempty" doc:"Give it as cursor, with the same filters, for the next older events; absent when there are none"`
	Source string          `json:"source" enum:"tapas" doc:"Where the events were read: tapas is Tapas's own audit log"`
}

type eventsInput struct {
	Scope      string `query:"scope" enum:"tapas,platform" doc:"tapas, or left out: Tapas's own events, for platform admins. platform: every application's; nobody may read them here yet"`
	App        string `query:"app" doc:"Only this application's events"`
	Action     string `query:"action" doc:"Only this action, such as app.create"`
	Person     string `query:"person" doc:"Only what the person with this identity name did"`
	Subject    string `query:"subject" doc:"Only what the person with this subject did"`
	ObjectKind string `query:"objectKind" doc:"Only what was done to this kind of object"`
	ObjectID   string `query:"objectId" doc:"Only what was done to the object with this id"`
	Result     string `query:"result" enum:"allowed,refused"`
	From       string `query:"from" format:"date-time" doc:"Only events at this time or later, RFC 3339"`
	To         string `query:"to" format:"date-time" doc:"Only events before this time, RFC 3339; not before from"`
	Cursor     string `query:"cursor" doc:"next of the page before; left out, the newest events"`
	Limit      int    `query:"limit" minimum:"1" maximum:"200" default:"50" doc:"The most events to answer"`
}

type eventsOutput struct{ Body AuditLogPage }

// Register adds the audit routes.
func (a *API) Register(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listAuditEvents", Method: http.MethodGet, Path: eventsRoute,
		Summary: "Audit events, newest first (platform admins)",
		Description: "Who did what in Tapas, with filters, and paging back to the oldest event. An API token may be used " +
			"as on the admin routes: only an admin token reads them. 404 while audit.page.enabled is off.",
		Tags:        []string{"audit"},
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity},
		Middlewares: huma.Middlewares{a.gate(api)},
	}, a.events)
}

// gate refuses a request the operation must not answer. It runs before the
// query is read, as authn.RegisterAdmin's check does: with the page off the
// answer is the same whatever the query, and someone who may not read the
// events learns nothing from how a query is refused.
func (a *API) gate(api huma.API) func(huma.Context, func(huma.Context)) {
	return func(hctx huma.Context, next func(huma.Context)) {
		refused := a.refusal(hctx.Context(), hctx.Query("scope"))
		if refused == nil && !readWhole(hctx) {
			refused = problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgAuditQueryInvalid))
		}
		if refused == nil {
			next(hctx)
			return
		}
		hctx.SetHeader("Content-Type", "application/problem+json")
		hctx.SetStatus(refused.Status)
		_ = api.Marshal(hctx.BodyWriter(), "application/problem+json", refused)
	}
}

// readWhole is whether huma reads the query as it was meant. huma takes a
// value with a broken escape for an empty one, and the first of a repeated
// parameter, so without this a filter could be left out with no word of it
// and everyone's events be answered.
func readWhole(hctx huma.Context) bool {
	u := hctx.URL()
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	for _, p := range hctx.Operation().Parameters {
		if p.In == "query" && (len(q[p.Name]) > 1 || q.Get(p.Name) != hctx.Query(p.Name)) {
			return false
		}
	}
	return true
}

// refusal is why the caller gets no events of scope; nil when they do. The
// page being off comes first. The route is not under /api/admin/, so it
// asks authz itself: nobody reads the platform's events here yet, and
// Tapas's own are for whoever may use the admin console. Roles are the
// caller's as the request has them, so an API token not made for admin work
// has none (authn's MemberOnly).
func (a *API) refusal(ctx context.Context, scope string) *problem.Details {
	if !a.Enabled {
		return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgAuditPageOff))
	}
	p := authn.User(ctx)
	if scope == scopePlatform || !authz.Decide(p, authz.RolesOf(p, a.Roles), authz.ActAdminConsole, authz.Object{}).Allowed {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAuditNotAllowed))
	}
	return nil
}

func (a *API) events(ctx context.Context, in *eventsInput) (*eventsOutput, error) {
	q, refused := in.parse()
	if refused != nil {
		return nil, refused
	}
	out := &eventsOutput{Body: AuditLogPage{Items: []AuditLogEvent{}, Source: sourceTapas}}
	if in.App != "" && in.App != App {
		return out, nil
	}
	if in.Subject != "" {
		person, ok, err := a.Names.Person(ctx, App, in.Subject)
		if err != nil {
			return nil, problem.Internal("look up the person of an audit filter", err)
		}
		if !ok || in.Person != "" && in.Person != person {
			return out, nil
		}
		q.filter.Actor = person
	}
	// One more than asked for says whether there is a next page.
	rows, err := a.Rows.Page(ctx, q.filter, q.after, in.Limit+1)
	if err != nil {
		return nil, problem.Internal("read the audit log", err)
	}
	if len(rows) > in.Limit {
		rows = rows[:in.Limit]
		last := rows[in.Limit-1]
		out.Body.Next = cursorOf(store.AuditCursor{At: last.At, ID: last.ID})
	}
	out.Body.Items = itemsOf(ctx, a.Names, rows)
	return out, nil
}

// query is a checked eventsInput, but for what needs a lookup.
type query struct {
	filter store.AuditFilter
	after  store.AuditCursor
}

// parse checks every part of in, whatever the others say. A refusal names
// the filter and never its value.
func (in *eventsInput) parse() (query, *problem.Details) {
	refuse := func(code reasons.MessageCode, args ...any) (query, *problem.Details) {
		return query{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(code, args...))
	}
	for _, f := range []struct {
		name, value string
		pattern     *regexp.Regexp
	}{
		{"app", in.App, idPattern},
		{"action", in.Action, wordPattern},
		{"person", in.Person, personPattern},
		{"subject", in.Subject, idPattern},
		{"objectKind", in.ObjectKind, wordPattern},
		{"objectId", in.ObjectID, idPattern},
	} {
		if f.value != "" && !f.pattern.MatchString(f.value) {
			return refuse(reasons.MsgAuditFilterInvalid, f.name)
		}
	}
	q := query{filter: store.AuditFilter{Action: format.StoredAction(in.Action), Actor: in.Person, ObjectKind: in.ObjectKind, ObjectID: in.ObjectID}}
	if in.Result != "" {
		allowed := in.Result == resultAllowed
		q.filter.Allowed = &allowed
	}
	from, err := timeOf(in.From)
	if err != nil {
		return refuse(reasons.MsgAuditRangeInvalid)
	}
	to, err := timeOf(in.To)
	if err != nil || in.From != "" && in.To != "" && from.After(to) {
		return refuse(reasons.MsgAuditRangeInvalid)
	}
	if in.From != "" {
		q.filter.From = since1970(from)
	}
	if in.To != "" {
		q.filter.To = since1970(to)
	}
	if in.Cursor != "" {
		var ok bool
		if q.after, ok = parseCursor(in.Cursor); !ok {
			return refuse(reasons.MsgAuditCursorInvalid)
		}
	}
	return q, nil
}

// timeOf reads an RFC 3339 time; empty is the zero time.
func timeOf(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339, s)
}

// since1970 is t, or 1970 when t is before it, where no event is earlier:
// to the store the zero time is no filter, and given as to it must leave
// every event out.
func since1970(t time.Time) time.Time {
	if epoch := time.Unix(0, 0); t.Before(epoch) {
		return epoch
	}
	return t
}
