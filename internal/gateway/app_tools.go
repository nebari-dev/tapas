//go:build !local

package gateway

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/nebari-dev/javo/internal/appidentity"
	"github.com/nebari-dev/javo/internal/appmcp"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/proxy"
	"github.com/nebari-dev/javo/internal/model"
)

// appTools is the app connectors (connectors.apps.enabled); nil while off.
type appTools = *appmcp.Source

// newAppTools is the app connectors over cfg: apps reached as the app proxy
// reaches them, each told who calls by an identity signed with a key every
// replica shares (sealed with cfg.IdentityKey in the database). nil unless
// connectors and connectors.apps are on.
func newAppTools(cfg Config) appTools {
	if !cfg.AppTools || cfg.Connectors == nil || cfg.Store == nil || cfg.Exposure == nil {
		return nil
	}
	addr := cfg.AppAddr
	if addr == nil && cfg.Executor != nil {
		addr = cfg.Executor.Addr
	}
	return appmcp.New(appmcp.Config{
		Apps: cfg.Store.Apps(), Templates: cfg.Store.Templates(),
		Resolve: func(ctx context.Context, app *model.App, tpl *model.Template) (appmcp.Backend, error) {
			if addr == nil {
				return appmcp.Backend{}, errors.New("no executor tells where apps listen")
			}
			be, err := proxy.ResolveAt(cfg.Exposure, addr)(ctx, app, tpl)
			return appmcp.Backend{URL: be.URL, Prefix: be.Prefix, StripPrefix: be.StripPrefix, Headers: be.Headers}, err
		},
		AppURL:   appAddress(cfg),
		Identity: &appidentity.Identity{Issuer: issuerOf(cfg), Keys: cfg.Store, Seal: cfg.IdentityKey, Now: cfg.Now},
	})
}

// appAddress is the absolute address people open an app at, as the app API
// gives it to a client with a token: the UI's host in front of an app on
// that host.
func appAddress(cfg Config) func(*model.App) string {
	return func(app *model.App) string {
		u := cfg.Exposure.URLFor(app.Owner, app.Name, app.ObjectName())
		if u.Host == "" {
			if host := cmp.Or(cfg.URLs.UIHost, cfg.PublicHost); host != "" {
				u.Scheme, u.Host = cfg.URLs.URLScheme(), host
			} else if pub, err := url.Parse(cfg.MCP.PublicURL); err == nil && pub.Host != "" {
				u.Scheme, u.Host = pub.Scheme, pub.Host
			}
		}
		return u.String()
	}
}

// issuerOf is who signs apps' identities: the platform's public address.
func issuerOf(cfg Config) string {
	if cfg.MCP.PublicURL != "" {
		return strings.TrimRight(cfg.MCP.PublicURL, "/")
	}
	if host := cmp.Or(cfg.URLs.UIHost, cfg.PublicHost); host != "" {
		return cfg.URLs.URLScheme() + "://" + host
	}
	return ""
}

// appToolLister is a as the apps' routes take it: nil while off, never a
// typed nil.
func appToolLister(a appTools) apps.ToolLister {
	if a == nil {
		return nil
	}
	return a
}

// appIdentityOf is what signs a's identities, for the keys route; nil
// while app tools are off.
func appIdentityOf(a appTools) *appidentity.Identity {
	if a == nil {
		return nil
	}
	return a.Identity()
}
