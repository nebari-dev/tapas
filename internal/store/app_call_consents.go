package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// AppCallConsent is a person's yes to the calls an app makes as them: the
// app's row id, its display name and owner as they read them, and the plan
// its owner approved those calls in, which the person agreed to.
type AppCallConsent struct {
	Person   string
	App      string
	AppName  string
	AppOwner string
	Plan     string
	AgreedAt time.Time
}

// AppCallConsents is the app_call_consents table.
type AppCallConsents struct{ s *Store }

// AppCallConsents returns the app_call_consents table.
func (s *Store) AppCallConsents() *AppCallConsents { return &AppCallConsents{s} }

const appCallConsentKind = "app"

func appCallConsentOf(r sqlcgen.AppCallConsent) AppCallConsent {
	return AppCallConsent{Person: r.Person, App: r.AppID, AppName: r.AppName, AppOwner: r.AppOwner, Plan: r.Plan, AgreedAt: r.AgreedAt.Time()}
}

// Agree keeps yes, given now, replacing the person's earlier one for the
// app. It is audited.
func (c *AppCallConsents) Agree(ctx context.Context, actor model.Actor, yes AppCallConsent) error {
	return c.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		err := q.PutAppCallConsent(ctx, sqlcgen.PutAppCallConsentParams{
			Person: yes.Person, AppID: yes.App, AppName: yes.AppName, AppOwner: yes.AppOwner, Plan: yes.Plan, AgreedAt: dbtime.From(now()),
		})
		return effect{audit: &auditRow{action: "app.call_consent.agree", kind: appCallConsentKind, id: yes.App, owner: yes.Person,
			detail: map[string]string{"plan": yes.Plan}}}, err
	})
}

// Get is person's yes to app's calls, or ErrNotFound when they gave none.
func (c *AppCallConsents) Get(ctx context.Context, person, app string) (AppCallConsent, error) {
	r, err := c.s.q.GetAppCallConsent(ctx, sqlcgen.GetAppCallConsentParams{Person: person, AppID: app})
	if errors.Is(err, sql.ErrNoRows) {
		return AppCallConsent{}, ErrNotFound
	}
	if err != nil {
		return AppCallConsent{}, err
	}
	return appCallConsentOf(r), nil
}

// List is every yes person gave, the latest first.
func (c *AppCallConsents) List(ctx context.Context, person string) ([]AppCallConsent, error) {
	rows, err := c.s.q.ListAppCallConsents(ctx, person)
	if err != nil {
		return nil, err
	}
	out := make([]AppCallConsent, len(rows))
	for i, r := range rows {
		out[i] = appCallConsentOf(r)
	}
	return out, nil
}

// Withdraw removes person's yes to app's calls; false when there was none.
// It is audited when there was one.
func (c *AppCallConsents) Withdraw(ctx context.Context, actor model.Actor, person, app string) (bool, error) {
	var gone bool
	err := c.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.DeleteAppCallConsent(ctx, sqlcgen.DeleteAppCallConsentParams{Person: person, AppID: app})
		if err != nil || n == 0 {
			return effect{}, err
		}
		gone = true
		return effect{audit: &auditRow{action: "app.call_consent.withdraw", kind: appCallConsentKind, id: app, owner: person}}, nil
	})
	return gone, err
}

// DeleteFor removes every yes person gave and records how many on the audit
// log: for a person who is removed.
func (c *AppCallConsents) DeleteFor(ctx context.Context, actor model.Actor, person string) (int64, error) {
	var n int64
	err := c.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		var err error
		if n, err = q.DeleteAppCallConsentsFor(ctx, person); err != nil || n == 0 {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: "app.call_consent.withdraw", kind: appCallConsentKind, owner: person, detail: map[string]int64{"consents": n}}}, nil
	})
	return n, err
}
