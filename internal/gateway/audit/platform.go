package audit

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/nebari-dev/javo/internal/audit/lokiread"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
)

// appPattern is what app must match to be asked of the audit store: a DNS
// label, which lokiread asks too, but only after the broker was asked.
var appPattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// stop is why the platform's events could not be read: how it is counted,
// the notice beside Tapas's own events for an admin, and the error for
// anyone else.
type stop struct {
	outcome string // tapas.outcome of tapas.audit.read.refusals
	notice  string
	status  int
	code    reasons.MessageCode
	failed  bool // a failure an operator should hear of, not an answer about the person
}

var (
	stopForbidden   = stop{"forbidden", "not_auditor", http.StatusForbidden, reasons.MsgAuditNotAllowed, false}
	stopSignIn      = stop{"sign_in_again", "sign_in_again", http.StatusForbidden, reasons.MsgAuditSignInAgain, false}
	stopTimeout     = stop{"timeout", "route_timeout", http.StatusGatewayTimeout, reasons.MsgAuditRouteTimeout, true}
	stopUnavailable = stop{"unavailable", "route_unavailable", http.StatusBadGateway, reasons.MsgAuditRouteFailed, true}
)

// stopOf is the stop err means, and what a log line may say of its cause:
// the text of a known error, never err's own, which may hold more.
func stopOf(err error) (stop, string) {
	for _, known := range []struct {
		err  error
		stop stop
	}{
		{lokiread.ErrForbidden, stopForbidden},
		{agenttoken.ErrSignInAgain, stopSignIn},
		{lokiread.ErrTimeout, stopTimeout},
		{lokiread.ErrUnauthorized, stopUnavailable},
		{lokiread.ErrUnavailable, stopUnavailable},
		{agenttoken.ErrOff, stopUnavailable},
		{agenttoken.ErrServiceNotListed, stopUnavailable},
		{agenttoken.ErrBlocked, stopUnavailable},
		{agenttoken.ErrScopeTooLow, stopUnavailable},
		{agenttoken.ErrUnavailable, stopUnavailable},
	} {
		if errors.Is(err, known.err) {
			return known.stop, known.err.Error()
		}
	}
	return stopUnavailable, "the read failed"
}

func (s stop) problem() *problem.Details { return problem.New(s.status, reasons.Msg(s.code)) }

// log tells an operator of a failure and its cause, which stopOf gave.
func (s stop) log(cause string) {
	if s.failed {
		slog.Warn("audit.read_failed", "outcome", s.outcome, "err", cause)
	}
}

// platformEvents answers a page of every application's events, read as the
// caller. A stop that is not nil is why the route or the broker gave none;
// it is counted and logged here. err is any other problem.
func (a *API) platformEvents(ctx context.Context, in *eventsInput, q query) (*eventsOutput, *stop, error) {
	if in.App != "" && !appPattern.MatchString(in.App) {
		return nil, nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgAuditFilterInvalid, "app"))
	}
	subject, somebody, err := a.subjectOf(ctx, in)
	if err != nil {
		return nil, nil, internal(ctx, "look up the person of an audit filter", err)
	}
	var page lokiread.Page
	if somebody {
		page, err = a.Platform.Events(ctx, lokiread.Query{
			App: in.App, Action: in.Action, ActorSubject: subject, ObjectKind: in.ObjectKind, ObjectID: in.ObjectID, Result: in.Result,
			From: q.filter.From, To: q.filter.To, Before: q.place, Limit: in.Limit,
		})
	}
	now := a.now()
	if !somebody {
		// As for a person with no events, so that it does not say which.
		page.SearchedTo = lokiread.Oldest(lokiread.Query{From: q.filter.From}, now)
	}
	if err == nil && !page.Asked {
		// Nobody has the name, or the range is outside what the store keeps.
		// Only the route knows whether the caller may read, so it is asked
		// for one second. Platform.Admitted would not do: its answer can be
		// an old one.
		_, err = a.Platform.Events(ctx, lokiread.Query{From: now.Add(-time.Second), To: now, Limit: 1})
	}
	if err != nil {
		return a.stopped(ctx, err)
	}
	out := &eventsOutput{Body: AuditLogPage{Source: sourcePlatform, Items: platformItemsOf(ctx, a.Names, page.Items), SearchedTo: &page.SearchedTo}}
	if page.Next != nil {
		out.Body.Next = platformCursorOf(*page.Next)
	}
	a.exportFigures(ctx, &out.Body)
	return out, nil, nil
}

// stopped counts and logs what stopped a read, once. A caller who went away
// stopped it themselves, whatever the error says.
func (a *API) stopped(ctx context.Context, err error) (*eventsOutput, *stop, error) {
	if left(ctx) {
		return nil, nil, stopUnavailable.problem()
	}
	if errors.Is(err, authn.ErrNoSession) {
		return nil, nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAuditPlatformSessionOnly))
	}
	s, cause := stopOf(err)
	if a.Refused != nil {
		a.Refused(ctx, s.outcome)
	}
	s.log(cause)
	return nil, &s, nil
}

// subjectOf is the subject the person and subject filters ask for, "" for
// neither. ok is false when they can match nobody, which a subject the
// format refuses cannot either: it is exported as none.
func (a *API) subjectOf(ctx context.Context, in *eventsInput) (subject string, ok bool, err error) {
	switch {
	case in.Person == "":
		return in.Subject, true, nil
	case in.Subject == "":
		subject, ok, err = a.Names.FindSubject(ctx, in.Person)
		return subject, ok && idPattern.MatchString(subject), err
	}
	app := in.App
	if app == "" {
		app = App
	}
	name, ok, err := a.Names.Person(ctx, app, in.Subject)
	return in.Subject, ok && name == in.Person, err
}

// exportFigures sets how the export of Tapas's own events stands. The read
// answers without them when they cannot be had.
func (a *API) exportFigures(ctx context.Context, p *AuditLogPage) {
	if a.Waiting == nil {
		return
	}
	s, err := a.Waiting(ctx)
	if err != nil {
		if !left(ctx) {
			slog.Error("audit.export_figures_failed", "err", err)
		}
		return
	}
	p.Pending, p.SetAside = &s.Rows, &s.SetAside
	if !s.Oldest.IsZero() {
		p.OldestPending = &s.Oldest
	}
}

// left is whether the caller went away, after which nothing that fails is a
// failure.
func left(ctx context.Context) bool { return errors.Is(ctx.Err(), context.Canceled) }

// internal is problem.Internal, with nothing logged for a caller who left.
func internal(ctx context.Context, what string, err error) error {
	if left(ctx) {
		return problem.New(http.StatusInternalServerError, reasons.Msg(reasons.MsgServerError))
	}
	return problem.Internal(what, err)
}

func (a *API) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// platformItemsOf is events of the audit store as the API shows them, with
// the names Tapas knows: people of every app, objects of its own only.
func platformItemsOf(ctx context.Context, names Names, events []lokiread.Item) []AuditLogEvent {
	l := platformLookups{names: names, people: map[personKey]string{}, objects: map[[2]string]string{}}
	items := make([]AuditLogEvent, len(events))
	for i, e := range events {
		items[i] = AuditLogEvent{
			ID: e.ID, At: e.Time, App: e.App, Action: e.Action, Result: e.Result, Outcome: e.Outcome, Operation: e.Operation,
			Conflict: e.Conflict, Count: e.Count, Bytes: e.Bytes, SourceIP: e.SourceIP,
			Actor:  AuditActor{Kind: e.ActorKind, Subject: e.ActorSubject, Component: e.ActorComponent},
			Via:    AuditVia{Kind: e.ViaKind, TokenID: e.ViaTokenID},
			Object: AuditObject{Kind: e.ObjectKind, ID: e.ObjectID, OwnerSubject: e.ObjectOwner, OwnerName: l.person(ctx, e.App, e.ObjectOwner)},
		}
		it := &items[i]
		switch {
		case e.ActorKind == kindPerson:
			it.Actor.Name = l.person(ctx, e.App, e.ActorSubject)
		case e.ActorKind == kindApp && e.App == App:
			// Tapas's own events call a trusted agent by its app's id.
			it.Actor.Name = l.object(ctx, "app", e.ActorSubject)
		}
		if e.App == App && e.ObjectKind != kindFile {
			it.Object.Name = l.object(ctx, e.ObjectKind, e.ObjectID)
		}
	}
	return items
}

// personKey is a subject in Tapas's own events, where it can be a local
// account's row id, or in another app's, where it cannot.
type personKey struct {
	subject string
	own     bool
}

// platformLookups asks Names once for each person and object of a page,
// also when the answer is that there is none or the lookup failed.
type platformLookups struct {
	names   Names
	people  map[personKey]string
	objects map[[2]string]string // by kind and id
}

func (l platformLookups) person(ctx context.Context, app, subject string) string {
	if subject == "" {
		return ""
	}
	key := personKey{subject, app == App}
	name, asked := l.people[key]
	if !asked {
		var err error
		if name, _, err = l.names.Person(ctx, app, subject); err != nil && !left(ctx) {
			slog.Error("audit.name_lookup_failed", "what", "person", "err", err)
		}
		l.people[key] = name
	}
	return name
}

func (l platformLookups) object(ctx context.Context, kind, id string) string {
	return lookups{names: l.names, objects: l.objects}.object(ctx, kind, id)
}
