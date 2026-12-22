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

// framesPageCaller is pageCaller with the person's own Frames token, as
// Knowledge reads Frames for them (authn.PageRequest, scope read). With
// agent tokens off it is pageCaller: the Frames connector then refuses the
// caller, and Knowledge says Frames is off.
func framesPageCaller(roles config.Roles, tokens serviceTokens) func(context.Context) connectors.Caller {
	base := pageCaller(roles)
	return func(ctx context.Context) connectors.Caller {
		c := base(ctx)
		if tokens == nil {
			return c
		}
		reqCtx := ctx
		c.ServiceToken = func(ctx context.Context, service string) (string, error) {
			req, err := authn.PageRequest(reqCtx, service)
			if err != nil {
				return "", err
			}
			iss, err := tokens.Token(ctx, req)
			return iss.Token, err
		}
		return c
	}
}
