package gateway

import (
	"context"
	"errors"
	"log/slog"

	"github.com/nebari-dev/javo/internal/gateway/audit"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// auditNames is audit.Names over the people and Tapas's own objects.
type auditNames struct {
	People authn.People
	DB     *store.Store
	// Issuer is auth.oidc.issuer; a subject is a person's there. Empty
	// without an identity provider, and then only local accounts are found.
	Issuer string
}

var _ audit.Names = auditNames{}

// Person finds a local account's person by their row id only, and only for
// Tapas's own events: the account's subject is its username, which is not a
// subject to anyone who reads an event.
func (n auditNames) Person(ctx context.Context, app, subject string) (string, bool, error) {
	if n.Issuer != "" {
		p, err := n.People.BySubject(ctx, n.Issuer, subject)
		if err == nil {
			return p.Name, true, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return "", false, err
		}
	}
	if app != audit.App {
		return "", false, nil
	}
	p, err := n.DB.People(store.IDRange{}).ByID(ctx, subject)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", false, err
	}
	if err != nil || !p.Local() {
		return "", false, nil
	}
	return p.Name, true, nil
}

func (n auditNames) Subject(ctx context.Context, person string) (string, bool) {
	subject, ok, err := n.FindSubject(ctx, person)
	return subject, found(ctx, "person", err) && ok
}

// FindSubject finds a local account's person by their row id, as Person does.
func (n auditNames) FindSubject(ctx context.Context, person string) (string, bool, error) {
	p, err := n.People.ByName(ctx, person)
	if errors.Is(err, store.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if p.Local() {
		return p.ID, true, nil
	}
	for _, s := range p.Subjects {
		if s.Issuer == n.Issuer {
			return s.Subject, true, nil
		}
	}
	return "", false, nil
}

// Object knows the kinds whose rows have an id of their own table.
func (n auditNames) Object(ctx context.Context, kind, id string) (string, bool) {
	var name string
	var err error
	switch kind {
	case "app":
		var a model.App
		a, err = n.DB.Apps().Get(ctx, id)
		name = a.Name
	case "job":
		var j model.Job
		j, err = n.DB.Jobs().Get(ctx, id)
		name = j.Name
	case "connector":
		var c store.Connector
		c, err = n.DB.Connectors().Get(ctx, id)
		name = c.Slug
	default:
		return "", false
	}
	return name, found(ctx, kind, err)
}

// found is whether a lookup of what found something; a failure that is not
// "no such row" is logged, without what was looked up, unless the caller went
// away.
func found(ctx context.Context, what string, err error) bool {
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(ctx.Err(), context.Canceled) {
		slog.Error("audit.name_lookup_failed", "what", what, "err", err)
	}
	return err == nil
}
