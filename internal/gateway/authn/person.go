package authn

import (
	"context"

	"github.com/nebari-dev/javo/internal/identity"
)

// PersonContext is ctx acting as the person named name, for a request of
// theirs that came without a browser or a token (a direct message to the
// Slack app, whose sender the caller verified). They are who a personal
// API token of theirs is: the groups and provider roles from their last
// sign-in, and never an admin's roles. ErrSignInAgain when that sign-in is
// older than GroupsMaxAge; store.ErrNotFound when there is no such person.
func (a *Authenticator) PersonContext(ctx context.Context, name string) (context.Context, error) {
	person, err := a.People.ByName(ctx, name)
	if err != nil {
		return nil, err
	}
	if identity.GroupsStale(person, a.now(), a.GroupsMaxAge) {
		return nil, ErrSignInAgain
	}
	p := identity.PrincipalOf(person)
	p.MemberOnly = true
	return context.WithValue(ctx, userKey{}, p), nil
}
