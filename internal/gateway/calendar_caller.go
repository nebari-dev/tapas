package gateway

import (
	"context"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/gateway/authn"
)

// pageCaller is who a page of Tapas's own reads a connector as: the person
// in their browser, with no token and no agent. The calendar route admits
// only a browser session, so the request carries no token.
func pageCaller(roles config.Roles) func(context.Context) connectors.Caller {
	return func(ctx context.Context) connectors.Caller {
		p := authn.User(ctx)
		return connectors.Caller{Principal: p, Roles: authz.RolesOf(p, roles)}
	}
}
