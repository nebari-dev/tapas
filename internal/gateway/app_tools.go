//go:build !local

package gateway

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/appmcp"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/proxy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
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
		Identity: &appmcp.Identity{Issuer: issuerOf(cfg), Keys: cfg.Store, Seal: cfg.IdentityKey, Now: cfg.Now},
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

type appKeysOutput struct {
	Body struct {
		Keys []appmcp.JWK `json:"keys"`
	}
}

// mountAppIdentity serves the key apps check their callers' identities
// with; 404 while app tools are off.
func mountAppIdentity(api huma.API, a appTools) {
	huma.Register(api, huma.Operation{
		OperationID: "getAppIdentityKeys", Method: http.MethodGet, Path: appmcp.KeysRoute,
		Summary: "The public key apps check their tools' callers with",
		Description: "A JSON Web Key Set (RFC 7517). Each call of an app's tool carries Authorization: Bearer <JWT>, signed " +
			"with this key (EdDSA), whose aud is the app's own address, sub the caller's id (as X-Tapas-Id), and which lasts " +
			"60 seconds. Public: it proves nothing to anyone else.",
		Tags: []string{"apps"}, Security: authn.NoSession,
		Errors: []int{http.StatusNotFound, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*appKeysOutput, error) {
		if a == nil {
			return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgAppToolsOff))
		}
		keys, err := a.Identity().PublicKeys(ctx)
		if err != nil {
			return nil, problem.Internal("read the app identity key", err)
		}
		out := &appKeysOutput{}
		out.Body.Keys = keys
		return out, nil
	})
}
