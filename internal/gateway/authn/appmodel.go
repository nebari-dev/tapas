package authn

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
)

// appModelKey is set (true) when Authenticator.AppModels said, on this
// request, that the app the token is bound to may call the model as its
// owner.
type appModelKey struct{}

// withAppModel adds to ctx whether the app tok is bound to may call the
// model (Authenticator.AppModels), or answers 500 itself and reports false
// when that could not be read. It asks only for an app's token and only
// while AppModels is set.
func (a *Authenticator) withAppModel(ctx context.Context, w http.ResponseWriter, tok token.Token) (context.Context, bool) {
	if tok.App == nil || a.AppModels == nil {
		return ctx, true
	}
	ok, err := a.AppModels(ctx, *tok.App)
	if err != nil {
		slog.Error("app model check", "err", err)
		problem.Write(w, http.StatusInternalServerError, reasons.Msg(reasons.MsgServerError))
		return ctx, false
	}
	return context.WithValue(ctx, appModelKey{}, ok), true
}

// ViaAppModelToken reports whether the request came with the token of an
// app that may call the gateway's model as its owner: a regular app whose
// template allows model access and whose owner turned it on, as
// Authenticator.AppModels said on this request. Unlike AgentCaps.Model it
// gives nothing else: no agent tokens, no coding agent's rights.
func ViaAppModelToken(ctx context.Context) bool {
	ok, _ := ctx.Value(appModelKey{}).(bool)
	return ok && viaAppToken(ctx)
}
