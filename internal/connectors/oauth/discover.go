package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// endpoints are where a connector's people sign in and what its
// authorization server supports.
type endpoints struct {
	authorize, token, revoke, register string
	// issuer names itself on the redirect when issParam (RFC 9207).
	issuer   string
	issParam bool
	// resource is sent as RFC 8707's resource parameter: the resource the
	// MCP server's metadata named when the endpoints were discovered, ""
	// for static ones.
	resource string
	// authMethods are the token endpoint's client authentication methods.
	authMethods []string
}

// EndpointsTTL is how long a discovery is kept before Start reads the MCP
// server's metadata again to see whether it still names the pinned
// authorization server.
const EndpointsTTL = time.Hour

type cachedServer struct {
	s  connectors.AuthServer
	at time.Time
}

// pinnedEndpoints are c's static endpoints when it has them, else those of the
// authorization server pinned on it. Without either it is CodeDiscovery:
// only Start discovers, and it pins what it found. Finishing a sign-in,
// refreshing and revoking never follow a later discovery, so a server the
// metadata names afterwards never gets a code, a token or the client
// secret.
func pinnedEndpoints(c connectors.Connector) (endpoints, error) {
	if c.OAuth.AuthorizeURL != "" {
		return endpoints{authorize: c.OAuth.AuthorizeURL, token: c.OAuth.TokenURL, revoke: c.OAuth.RevokeURL}, nil
	}
	p := c.OAuth.Server
	if p == nil {
		return endpoints{}, &connectors.OAuthError{Code: connectors.CodeDiscovery}
	}
	// A server pinned before the resource was kept on it was found with
	// metadata naming exactly c.URL.
	resource := p.Resource
	if resource == "" {
		resource = c.URL
	}
	return endpoints{
		authorize: p.AuthorizeURL, token: p.TokenURL, revoke: p.RevokeURL, register: p.RegistrationURL,
		issuer: p.Issuer, issParam: p.IssParameter, resource: resource, authMethods: p.TokenAuthMethods,
	}, nil
}

// startEndpoints are where a new sign-in to c goes, and c as it is then.
// The first one discovers the authorization server and pins it on c (actor
// is on the audit log for that). Later ones read the metadata again (at
// most once per EndpointsTTL): when it names another issuer, c is marked
// moved and it is connectors.ErrServerMoved until an admin saves c again.
// A failed re-read keeps the pinned server.
func (s *Service) startEndpoints(ctx context.Context, actor model.Actor, c connectors.Connector) (connectors.Connector, endpoints, error) {
	if c.OAuth.AuthorizeURL != "" {
		e, err := pinnedEndpoints(c)
		return c, e, err
	}
	if c.OAuth.Server == nil {
		found, err := s.discovered(ctx, c)
		if err != nil {
			return c, endpoints{}, err
		}
		got, err := s.c.Clients.Pin(ctx, actor, c, found)
		if errors.Is(err, store.ErrConflict) {
			// Changed or pinned meanwhile: use what is stored now.
			if got, err = s.c.Clients.Get(ctx, c.ID); err == nil && got.OAuth.Server == nil && got.OAuth.AuthorizeURL == "" {
				err = connectors.ErrSignInExpired
			}
		}
		if err != nil {
			return c, endpoints{}, err
		}
		if c = got; c.OAuth.AuthorizeURL != "" {
			e, err := pinnedEndpoints(c)
			return c, e, err
		}
	}
	if c.OAuth.Server.Moved {
		return c, endpoints{}, connectors.ErrServerMoved
	}
	if found, err := s.discovered(ctx, c); err == nil && found.Issuer != c.OAuth.Server.Issuer {
		if err := s.c.Clients.ServerMoved(ctx, model.Actor{System: model.SystemGateway}, c); err != nil {
			return c, endpoints{}, err
		}
		return c, endpoints{}, connectors.ErrServerMoved
	}
	e, err := pinnedEndpoints(c)
	return c, e, err
}

// discovered is the authorization server c's MCP server names, kept for
// EndpointsTTL per connector and address.
func (s *Service) discovered(ctx context.Context, c connectors.Connector) (connectors.AuthServer, error) {
	key := c.ID + "\x00" + c.URL
	now := s.c.Now()
	s.mu.Lock()
	hit, ok := s.cache[key]
	s.mu.Unlock()
	if ok && now.Sub(hit.at) < EndpointsTTL {
		return hit.s, nil
	}
	found, err := s.discover(ctx, c.URL)
	if err != nil {
		return connectors.AuthServer{}, err
	}
	s.mu.Lock()
	for k, v := range s.cache {
		if now.Sub(v.at) >= EndpointsTTL {
			delete(s.cache, k)
		}
	}
	s.cache[key] = cachedServer{s: found, at: now}
	s.mu.Unlock()
	return found, nil
}

// discover finds the authorization server of the MCP server at mcpURL:
// RFC 9728 metadata (from the WWW-Authenticate hint, else the well-known
// paths) whose resource covers mcpURL, then the server's RFC 8414 or
// OpenID metadata. A server without PKCE S256 is refused. The resource the
// metadata names is kept with the server and sent as RFC 8707's resource
// parameter.
func (s *Service) discover(ctx context.Context, mcpURL string) (connectors.AuthServer, error) {
	ctx, cancel := context.WithTimeout(ctx, HTTPTimeout)
	defer cancel()
	failed := &connectors.OAuthError{Code: connectors.CodeDiscovery}
	prm := s.resourceMetadata(ctx, mcpURL)
	if prm == nil || len(prm.AuthorizationServers) == 0 {
		return connectors.AuthServer{}, failed
	}
	issuer := prm.AuthorizationServers[0]
	if connectors.CheckURL(issuer, s.c.InternalHosts) != nil {
		return connectors.AuthServer{}, failed
	}
	asm, err := s.authServerMetadata(ctx, issuer)
	if err != nil || asm == nil || asm.Issuer == "" || asm.AuthorizationEndpoint == "" || asm.TokenEndpoint == "" {
		return connectors.AuthServer{}, failed
	}
	if !slices.Contains(asm.CodeChallengeMethodsSupported, "S256") {
		return connectors.AuthServer{}, &connectors.OAuthError{Code: connectors.CodeNoPKCE}
	}
	for _, u := range []string{asm.AuthorizationEndpoint, asm.TokenEndpoint, asm.RevocationEndpoint, asm.RegistrationEndpoint} {
		if u != "" && connectors.CheckURL(u, s.c.InternalHosts) != nil {
			return connectors.AuthServer{}, failed
		}
	}
	return connectors.AuthServer{
		Issuer: asm.Issuer, AuthorizeURL: asm.AuthorizationEndpoint, TokenURL: asm.TokenEndpoint,
		RevokeURL: asm.RevocationEndpoint, RegistrationURL: asm.RegistrationEndpoint,
		IssParameter: asm.AuthorizationResponseIssParameterSupported, TokenAuthMethods: asm.TokenEndpointAuthMethodsSupported,
		Resource: prm.Resource,
	}, nil
}

// resourceMetadata is the RFC 9728 metadata of the MCP server at mcpURL,
// or nil when none is found. Its resource must cover mcpURL (covers):
// metadata for mcpURL exactly is used first, else the first found for a
// path above it.
func (s *Service) resourceMetadata(ctx context.Context, mcpURL string) *oauthex.ProtectedResourceMetadata {
	var above *oauthex.ProtectedResourceMetadata
	for _, u := range s.metadataURLs(ctx, mcpURL) {
		if connectors.CheckURL(u, s.c.InternalHosts) != nil {
			continue
		}
		var prm oauthex.ProtectedResourceMetadata
		if found, err := s.getMetadata(ctx, u, &prm); err != nil || !found {
			continue
		}
		switch covers(prm.Resource, mcpURL) {
		case coversExactly:
			return &prm
		case coversAbove:
			if above == nil {
				above = &prm
			}
		}
	}
	return above
}

// coverage is how a protected resource's identifier relates to the MCP
// address a token will be sent to.
type coverage int

const (
	coversNot coverage = iota
	coversAbove
	coversExactly
)

// covers says whether resource identifies the MCP server at mcpURL.
// RFC 9728 section 3.3 asks for exactly mcpURL; some servers name their
// origin instead (Slack's metadata names https://mcp.slack.com for
// https://mcp.slack.com/mcp), as the MCP SDKs accept. So resource also
// covers mcpURL from above when it has the same scheme, host and port, no
// user info, query or fragment, and a path that is mcpURL's path or whole
// segments of it from the start: https://mcp.slack.com/m does not cover
// https://mcp.slack.com/mcp, and a longer path or another host never
// does. Paths with "." or ".." segments only match exactly.
func covers(resource, mcpURL string) coverage {
	if resource == mcpURL {
		return coversExactly
	}
	if strings.ContainsAny(resource, "?#") {
		return coversNot
	}
	r, err := url.Parse(resource)
	if err != nil {
		return coversNot
	}
	m, err := url.Parse(mcpURL)
	if err != nil {
		return coversNot
	}
	if r.Opaque != "" || r.User != nil || r.Scheme != m.Scheme || !strings.EqualFold(r.Host, m.Host) {
		return coversNot
	}
	if dotSegments(r.Path) || dotSegments(m.Path) {
		return coversNot
	}
	rp, mp := strings.TrimSuffix(r.Path, "/")+"/", strings.TrimSuffix(m.Path, "/")+"/"
	if strings.HasPrefix(mp, rp) {
		return coversAbove
	}
	return coversNot
}

// dotSegments says whether path has a "." or ".." segment.
func dotSegments(path string) bool {
	for seg := range strings.SplitSeq(path, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

// authServerMetadata is the RFC 8414 (or OpenID) metadata of issuer, from
// the first of its well-known addresses that has one; nil when none has.
// Its issuer must be issuer (a trailing slash aside, as the MCP SDK
// compares).
func (s *Service) authServerMetadata(ctx context.Context, issuer string) (*oauthex.AuthServerMeta, error) {
	for _, u := range authServerMetadataURLs(issuer) {
		var asm oauthex.AuthServerMeta
		found, err := s.getMetadata(ctx, u, &asm)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		if strings.TrimSuffix(asm.Issuer, "/") != strings.TrimSuffix(issuer, "/") {
			return nil, fmt.Errorf("oauth: metadata issuer %q is not %q", asm.Issuer, issuer)
		}
		return &asm, nil
	}
	return nil, nil
}

// authServerMetadataURLs are where issuer's metadata may be, in the order
// the MCP authorization spec gives: RFC 8414 and OpenID with the path
// inserted, then OpenID with the path appended.
func authServerMetadataURLs(issuer string) []string {
	u, err := url.Parse(issuer)
	if err != nil {
		return nil
	}
	path := strings.Trim(u.Path, "/")
	at := func(p string) string {
		v := *u
		v.Path, v.RawPath = p, ""
		return v.String()
	}
	if path == "" {
		return []string{at("/.well-known/oauth-authorization-server"), at("/.well-known/openid-configuration")}
	}
	return []string{
		at("/.well-known/oauth-authorization-server/" + path),
		at("/.well-known/openid-configuration/" + path),
		at("/" + path + "/.well-known/openid-configuration"),
	}
}

// maxMetadata caps one metadata document.
const maxMetadata = 1 << 20

// getMetadata reads the JSON metadata document at u into v. The address
// passes the connector URL rules (https, or plain http on an internal
// host) and is fetched with the guarded client, so an in-cluster
// connector is discovered like any other; the MCP SDK's own fetch allows
// plain http on loopback only. found is false when u answers 4xx: there is
// no document there.
func (s *Service) getMetadata(ctx context.Context, u string, v any) (found bool, err error) {
	if err := connectors.CheckURL(u, s.c.InternalHosts); err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := s.c.HTTP.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode >= 400 && res.StatusCode < 500:
		return false, nil
	case res.StatusCode != http.StatusOK:
		return false, fmt.Errorf("oauth: metadata answered %d", res.StatusCode)
	}
	if mt, _, err := mime.ParseMediaType(res.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return false, errors.New("oauth: metadata is not JSON")
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxMetadata)).Decode(v); err != nil {
		return false, err
	}
	return true, nil
}

// metadataURLs are where the MCP server's metadata may be: the address its
// unauthenticated answer names, then the well-known path with the MCP
// path appended, then the well-known path at the root.
func (s *Service) metadataURLs(ctx context.Context, mcpURL string) []string {
	var out []string
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, mcpURL, nil); err == nil {
		req.Header.Set("Accept", "application/json, text/event-stream")
		if res, err := s.c.HTTP.Do(req); err == nil {
			_ = res.Body.Close()
			if cs, err := oauthex.ParseWWWAuthenticate(res.Header.Values("WWW-Authenticate")); err == nil {
				for _, c := range cs {
					if u := c.Params["resource_metadata"]; u != "" {
						out = append(out, u)
						break
					}
				}
			}
		}
	}
	u, err := url.Parse(mcpURL)
	if err != nil {
		return out
	}
	u.RawQuery = ""
	path := strings.TrimLeft(u.Path, "/")
	u.Path = "/.well-known/oauth-protected-resource"
	root := u.String()
	// The hint may name a well-known address: each is read once.
	if path != "" {
		u.Path += "/" + path
		if !slices.Contains(out, u.String()) {
			out = append(out, u.String())
		}
	}
	if !slices.Contains(out, root) {
		out = append(out, root)
	}
	return out
}
