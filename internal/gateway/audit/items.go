package audit

import (
	"context"
	"strings"

	format "github.com/nebari-dev/javo/internal/audit"
	"github.com/nebari-dev/javo/internal/store"
)

const (
	resultAllowed = "allowed"
	resultRefused = "refused"

	kindPerson = "person"
	kindSystem = "system"
	kindApp    = "app"
	// kindFile is the object kind of a file. A row can still name the file
	// when a gateway of 0.5.46 or earlier wrote it during an upgrade.
	kindFile = "file"

	viaSession = "session"
	viaToken   = "token"
	viaSystem  = "system"
	viaTrusted = "trusted"

	// What the actor of a system component and of a trusted agent starts
	// with (model.SystemController, store.ActorStrings).
	systemPrefix = "system:"
	appPrefix    = "app:"
)

// rowNames is what the items of Tapas's own rows ask of Names: a row has a
// person's name, and lacks their subject.
type rowNames interface {
	Subject(ctx context.Context, person string) (subject string, ok bool)
	Object(ctx context.Context, kind, id string) (name string, ok bool)
}

// itemsOf is rows as the API shows them.
func itemsOf(ctx context.Context, names rowNames, rows []store.AuditEvent) []AuditLogEvent {
	l := lookups{names: names, subjects: map[string]string{}, objects: map[[2]string]string{}}
	items := make([]AuditLogEvent, len(rows))
	for i, e := range rows {
		// What is exported and what is shown of a detail is one answer.
		sent := format.Translate(format.Row{Action: e.Action, Detail: e.Detail})
		items[i] = AuditLogEvent{
			ID: e.ID, At: e.At, App: App, Action: format.ActionName(e.Action), Result: resultRefused,
			Outcome: sent.Outcome, Operation: sent.Operation, Count: sent.Count, Bytes: sent.Bytes,
			Actor: actorOf(e.Actor, e.Via), Via: viaOf(e.Via), Object: AuditObject{Kind: format.KindName(e.ObjectKind), ID: e.ObjectID},
		}
		it := &items[i]
		if e.Allowed {
			it.Result = resultAllowed
		}
		if it.Actor.Kind == kindPerson {
			it.Actor.Subject = l.subject(ctx, it.Actor.Name)
		}
		// A trusted agent's file rows have the agent as owner: that is no
		// person, so no owner is shown.
		if !strings.HasPrefix(e.ObjectOwner, appPrefix) {
			it.Object.OwnerName, it.Object.OwnerSubject = e.ObjectOwner, l.subject(ctx, e.ObjectOwner)
		}
		switch {
		case e.ObjectKind == kindFile:
		case e.ObjectName != "":
			it.Object.Name = e.ObjectName
		default:
			it.Object.Name = l.object(ctx, e.ObjectKind, e.ObjectID)
		}
	}
	return items
}

// actorOf reads a row's actor and via as store.ActorStrings writes them. The
// person an API token acted for is the actor, whoever held the token.
func actorOf(actor, via string) AuditActor {
	switch {
	case via == viaSystem, strings.HasPrefix(actor, systemPrefix):
		return AuditActor{Kind: kindSystem, Component: strings.TrimPrefix(actor, systemPrefix)}
	case via == viaTrusted, strings.HasPrefix(actor, appPrefix):
		return AuditActor{Kind: kindApp, Name: strings.TrimPrefix(actor, appPrefix)}
	}
	return AuditActor{Kind: kindPerson, Name: actor}
}

// viaOf reads a row's via. Text no writer uses is not passed on.
func viaOf(via string) AuditVia {
	if id, ok := strings.CutPrefix(via, viaToken+":"); ok {
		return AuditVia{Kind: viaToken, TokenID: id}
	}
	switch via {
	case viaSession, viaSystem, viaTrusted:
		return AuditVia{Kind: via}
	}
	return AuditVia{}
}

// lookups asks Names once for each person and object of a page, also when
// the answer is that there is none.
type lookups struct {
	names    rowNames
	subjects map[string]string
	objects  map[[2]string]string // by kind and id
}

func (l lookups) subject(ctx context.Context, person string) string {
	if person == "" {
		return ""
	}
	s, asked := l.subjects[person]
	if !asked {
		s, _ = l.names.Subject(ctx, person)
		l.subjects[person] = s
	}
	return s
}

func (l lookups) object(ctx context.Context, kind, id string) string {
	if id == "" {
		return ""
	}
	key := [2]string{kind, id}
	n, asked := l.objects[key]
	if !asked {
		n, _ = l.names.Object(ctx, kind, id)
		l.objects[key] = n
	}
	return n
}
