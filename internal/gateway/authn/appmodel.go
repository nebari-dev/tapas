package authn

import (
	"context"
	"log/slog"
	"sync"

	"github.com/nebari-dev/javo/internal/auth/token"
)

// appModelKey holds the *appModelCheck of a request that came with an app's
// token while Authenticator.AppModels is set.
type appModelKey struct{}

// appModelCheck asks Authenticator.AppModels about one request's app the
// first time the request needs to know, and remembers the answer.
type appModelCheck struct {
	once sync.Once
	ask  func() bool
	ok   bool
}

func (c *appModelCheck) allowed() bool {
	c.once.Do(func() { c.ok = c.ask() })
	return c.ok
}

// withAppModel adds to ctx the check whether the app tok is bound to may
// call the model (Authenticator.AppModels), asked only when
// ViaAppModelToken is: a request that never calls the model never reads
// it, and a read that fails refuses the model call alone.
func (a *Authenticator) withAppModel(ctx context.Context, tok token.Token) context.Context {
	if tok.App == nil || a.AppModels == nil {
		return ctx
	}
	app := *tok.App
	check := &appModelCheck{ask: func() bool {
		ok, err := a.AppModels(ctx, app)
		if err != nil {
			slog.Error("app model check", "err", err)
			return false
		}
		return ok
	}}
	return context.WithValue(ctx, appModelKey{}, check)
}

// ViaAppModelToken reports whether the request came with the token of an
// app that may call the gateway's model as its owner: a regular app whose
// template allows model access and whose owner turned it on, as
// Authenticator.AppModels says, asked once per request; false when that
// could not be read. Unlike AgentCaps.Model it gives nothing else: no agent
// tokens, no coding agent's rights.
func ViaAppModelToken(ctx context.Context) bool {
	check, _ := ctx.Value(appModelKey{}).(*appModelCheck)
	return check != nil && viaAppToken(ctx) && check.allowed()
}
