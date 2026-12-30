package appmcp

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
)

// appTokens gives an app connector's call the identity of its caller,
// signed for that app (Identity.Mint), and every other connector its bearer
// from base. It is where the broker asks, on each listing and each call,
// whether the caller may use an app's tools now:
//   - connectors.ErrNotForCaller, answered as an unknown tool: the app no
//     longer offers these tools at this address, or the caller may not open
//     it (its sharing as it is now);
//   - connectors.ErrNotConnected, answered with the connector's
//     NotConnected text (MsgAppToolsStopped): the app is not running, so the
//     caller is told at once instead of waiting on it;
//   - connectors.ErrUnavailable, joined to ErrNotConnected so the broker
//     does not log it: the caller or the app made too many calls for now.
type appTokens struct {
	base connectors.TokenSource
	s    *Source
}

var _ broker.CallerTokens = appTokens{}

func (t appTokens) Token(ctx context.Context, c connectors.Connector, subject string) (string, error) {
	if isApp(c) {
		return "", connectors.ErrNotForCaller // needs the caller (TokenFor)
	}
	if t.base == nil {
		return "", connectors.ErrNotConnected
	}
	return t.base.Token(ctx, c, subject)
}

func (t appTokens) TokenFor(ctx context.Context, c connectors.Connector, caller connectors.Caller) (string, error) {
	if !isApp(c) {
		if ct, ok := t.base.(broker.CallerTokens); ok {
			return ct.TokenFor(ctx, c, caller)
		}
		return t.Token(ctx, c, caller.Principal.ID)
	}
	app, tpl, err := t.s.live(ctx, c)
	switch {
	case errors.Is(err, errGone):
		return "", connectors.ErrNotForCaller
	case err != nil:
		return "", err
	}
	if !mayOpen(caller, app, tpl) {
		return "", connectors.ErrNotForCaller
	}
	now := time.Now()
	if !running(app, now) {
		return "", connectors.ErrNotConnected
	}
	if _, ok := t.s.buckets.Take(
		ratelimit.Bucket{Key: "app-tools:" + app.ID + "\x00" + caller.Principal.ID, Spec: t.s.c.Limit},
		ratelimit.Bucket{Key: "app-tools:" + app.ID, Spec: t.s.c.AppLimit},
	); !ok {
		slog.Info("app_tools.rate_limited", "app_id", app.ID)
		return "", errors.Join(connectors.ErrNotConnected, connectors.ErrUnavailable)
	}
	return t.s.c.Identity.Mint(ctx, t.s.c.AppURL(app), caller.Principal)
}

// Invalidate passes a refused token of an admin's connector to base, so the
// vault can replace it. An app's identity is not replaced: a fresh one is
// signed for every call.
func (t appTokens) Invalidate(ctx context.Context, c connectors.Connector, subject, refused string) error {
	inv, ok := t.base.(interface {
		Invalidate(context.Context, connectors.Connector, string, string) error
	})
	if isApp(c) || !ok {
		return errors.New("appmcp: the token cannot be replaced")
	}
	return inv.Invalidate(ctx, c, subject, refused)
}
