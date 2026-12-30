package appmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/model"
)

// appForwarder sends an app connector's listings and calls to that app's
// own backend (toApp) and cleans what comes back (clean.go); every other
// connector's go to base, which reaches public addresses only.
type appForwarder struct {
	base client.Forwarder
	s    *Source
}

func forApp(t client.Target) bool { return strings.HasPrefix(t.URL, targetScheme+"://") }

func (f appForwarder) ListTools(ctx context.Context, t client.Target, bearer string) ([]*sdk.Tool, error) {
	if !forApp(t) {
		return f.base.ListTools(ctx, t, bearer)
	}
	tools, err := f.s.apps.ListTools(context.WithValue(ctx, listingKey{}, true), t, bearer)
	if err != nil {
		return nil, err
	}
	return cleanTools(tools), nil
}

// listingKey marks a listing's requests, which tell the app nobody's name:
// an app shared with everyone signed in would otherwise learn who uses
// agents, and when, from listings alone. The caller's identity is still
// checked; it is not sent.
type listingKey struct{}

func (f appForwarder) CallTool(ctx context.Context, t client.Target, bearer, name string, args json.RawMessage) (*sdk.CallToolResult, error) {
	if !forApp(t) {
		return f.base.CallTool(ctx, t, bearer, name, args)
	}
	res, err := f.s.apps.CallTool(ctx, t, bearer, name, args)
	if err != nil {
		return nil, err
	}
	return cleanResult(res)
}

// CallTools is client.SessionForwarder's, so an admin's connector's many
// calls of one tool still share a session behind this forwarder. An app's
// are made one session per call, each cleaned.
func (f appForwarder) CallTools(ctx context.Context, t client.Target, bearer, name string, do func(client.CallFunc) error) error {
	if !forApp(t) {
		return client.Calls(ctx, f.base, t, bearer, name, do)
	}
	return do(func(ctx context.Context, args json.RawMessage) (*sdk.CallToolResult, error) {
		return f.CallTool(ctx, t, bearer, name, args)
	})
}

// appTransport reaches apps directly, as the app proxy does: never through
// an outbound proxy from the environment, connecting within ConnectTimeout.
func appTransport() http.RoundTripper {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = (&net.Dialer{Timeout: ConnectTimeout}).DialContext
	tr.ResponseHeaderTimeout = CallTimeout
	tr.IdleConnTimeout = 30 * time.Second
	return tr
}

// toApp sends a request for app://<app id><path> to that app's backend as
// the app proxy resolves it, at the app's path prefix plus the path (the
// path alone, with X-Forwarded-Prefix, when its template strips the
// prefix), with the template's own headers. It reads the app again for
// every request and sends nothing once the app no longer offers its tools
// at that path or is not running. It drops every X-Tapas- header the
// request or the template had; on a call it then tells the app who calls as
// the proxy tells it who views a page (the X-Tapas- headers, from the
// identity in the request's bearer, which goes along). A listing's requests
// carry neither (listingKey).
// Redirects are never followed (client.Client refuses them).
type toApp struct {
	s    *Source
	next http.RoundTripper
}

// errAppDown is an app not running when a request for it was made.
var errAppDown = errors.New("appmcp: the app is not running")

func (t *toApp) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != targetScheme || r.URL.Host == "" || r.URL.User != nil || r.URL.RawQuery != "" {
		return nil, fmt.Errorf("appmcp: not an app's address: %s", r.URL.Redacted())
	}
	ctx := r.Context()
	id := r.URL.Host
	app, tpl, err := t.s.liveAt(ctx, id, targetScheme+"://"+id+r.URL.Path)
	if err != nil {
		return nil, err
	}
	if !running(app, time.Now()) {
		return nil, errAppDown
	}
	be, err := t.s.c.Resolve(ctx, app, tpl)
	if err != nil {
		return nil, err
	}
	who, err := t.s.c.Identity.Verify(ctx, bearerOf(r), t.s.c.AppURL(app))
	if err != nil {
		return nil, err
	}
	out := r.Clone(ctx)
	u := *be.URL
	u.Path, u.RawPath, u.RawQuery = be.Prefix+app.ToolsPath, "", ""
	if be.StripPrefix {
		u.Path = app.ToolsPath
	}
	out.URL, out.Host = &u, u.Host
	for k, v := range be.Headers {
		out.Header[k] = v
	}
	for k := range out.Header {
		if model.IsViewerHeader(k) || strings.EqualFold(k, "X-Forwarded-Prefix") || strings.EqualFold(k, "Cookie") {
			out.Header.Del(k)
		}
	}
	if be.StripPrefix && be.Prefix != "" {
		out.Header.Set("X-Forwarded-Prefix", be.Prefix)
	}
	if listing, _ := ctx.Value(listingKey{}).(bool); listing {
		out.Header.Del("Authorization")
		return t.next.RoundTrip(out)
	}
	model.SetViewerHeaders(out.Header, who.Subject, who.Username, who.Email, who.Name, who.Groups)
	return t.next.RoundTrip(out)
}

// bearerOf is the bearer token r carries.
func bearerOf(r *http.Request) string {
	v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return v
}
