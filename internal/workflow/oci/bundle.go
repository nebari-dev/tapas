// Package oci publishes and pulls a shared workflow's files as a nebi
// bundle in an OCI registry.
//
// The format is nebi's (internal/oci at release 0.16), unchanged: an OCI
// image manifest whose config has media type MediaTypeConfig, then a
// pixi.toml layer, a pixi.lock layer and one MediaTypeAsset layer per other
// file, each named by its org.opencontainers.image.title annotation. So a
// version Tapas publishes imports with `nebi import`, and a folder
// published with `nebi publish` pulls here. nebi's Go packages are internal
// and its server API publishes only pixi.toml and pixi.lock, so the format
// is implemented here with oras-go, the client nebi uses.
//
// Pulls go by digest only, to the configured registry only; every blob is
// checked against the digest and size its manifest names, and a manifest
// with an unsafe path, an unknown layer or more than Limits is refused
// before any file is fetched.
package oci

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/httpx"
	"github.com/opencontainers/go-digest"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/retry"
)

// The media types of nebi's bundle format.
const (
	MediaTypeConfig   = "application/vnd.pixi.config.v1+toml"
	MediaTypePixiToml = "application/vnd.pixi.toml.v1+toml"
	MediaTypePixiLock = "application/vnd.pixi.lock.v1+yaml"
	MediaTypeAsset    = "application/vnd.nebi.asset.v1"
)

var (
	// ErrInvalid means a folder or a manifest is not a bundle Tapas takes:
	// no pixi.toml or pixi.lock, an unsafe path, an unknown layer.
	ErrInvalid = errors.New("bundle: not a valid workflow bundle")
	// ErrTooLarge means a folder or a manifest is over its Limits.
	ErrTooLarge = errors.New("bundle: over its limits")
	// ErrTooSlow is a walk of the folder that took longer than Limits.Walk.
	ErrTooSlow = errors.New("bundle: the folder took too long to read")
	// ErrDigest means the registry served content other than the digest
	// asked for: a manifest or a file was changed or cut short.
	ErrDigest = errors.New("bundle: content does not match its digest")
	// ErrOtherRegistry means a reference is not in the configured
	// registry and namespace; nothing is sent to it.
	ErrOtherRegistry = errors.New("bundle: reference outside the configured registry")
	// ErrChanged means the folder's files are no longer the ones a Preview
	// listed: nothing was published.
	ErrChanged = errors.New("bundle: the folder changed since it was previewed")
)

// Registry is where bundles go: Host (with port, no scheme), an optional
// Namespace every repository is under, and the account. PlainHTTP is for
// test registries.
type Registry struct {
	Host      string
	Namespace string
	// Credentials is asked for the account each time the client signs in
	// to Host, so an account that changes (a token refreshed from outside)
	// is used as it is then; it is sent to Host only. Nil is anonymous.
	Credentials func(ctx context.Context) (username, password string, err error)
	PlainHTTP   bool
}

// Account is Credentials for an account that does not change.
func Account(username, password string) func(context.Context) (string, string, error) {
	return func(context.Context) (string, string, error) { return username, password, nil }
}

// base is the repository prefix every bundle of r is under.
func (r Registry) base() string {
	if r.Namespace == "" {
		return r.Host
	}
	return r.Host + "/" + strings.Trim(r.Namespace, "/")
}

// Limits bound one bundle, published or pulled: how many files (pixi.toml
// and pixi.lock count), the bytes of any one file and of all of them.
type Limits struct {
	// Files bounds the files a bundle carries, and the folders its walk
	// enters.
	Files      int
	FileBytes  int64
	TotalBytes int64
	// Walk bounds the time a walk of the folder takes; 0 is no bound.
	Walk time.Duration
}

// DefaultLimits leave room for vendored dependencies while keeping a
// bundle small enough to unpack into a home in one go. A file is at most
// 50 MiB, the largest a home's file pod opens (files.MaxOpenBytes).
var DefaultLimits = Limits{Files: 2000, FileBytes: 50 << 20, TotalBytes: 128 << 20, Walk: 20 * time.Second}

// Ref names one published version: its repository (host/namespace/repo),
// the digest of its manifest, and the tag it was pushed under (for people;
// pulls use the digest only).
type Ref struct {
	Repository string
	Tag        string
	Digest     string
}

// String is the reference pinned by digest, host/repo@sha256:...
func (r Ref) String() string { return r.Repository + "@" + r.Digest }

// ParseRef reads a reference pinned by digest; one by tag is refused.
func ParseRef(s string) (Ref, error) {
	r, err := registry.ParseReference(s)
	if err != nil {
		return Ref{}, fmt.Errorf("%w: reference %q: %v", ErrInvalid, s, err)
	}
	d, err := r.Digest()
	if err != nil {
		return Ref{}, fmt.Errorf("%w: reference %q is not pinned by digest", ErrInvalid, s)
	}
	return Ref{Repository: r.Registry + "/" + r.Repository, Digest: d.String()}, nil
}

// File is one file of a bundle: its path in the bundle (forward slashes),
// size and content digest (sha256:...).
type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

// Manifest is a published version: its reference and its files, pixi.toml
// and pixi.lock first, then the rest by path.
type Manifest struct {
	Ref   Ref
	Files []File
}

// Client publishes to and pulls from one Registry within Limits.
type Client struct {
	reg     Registry
	limits  Limits
	http    *auth.Client
	timeout time.Duration
	// anywhere takes a repository on any registry (NewPublic).
	anywhere bool
}

// DefaultTimeout bounds one Publish, Inspect, ReadFile or Archive.
const DefaultTimeout = 10 * time.Minute

// New returns a Client for reg. Its requests go to reg's host, over http
// only when PlainHTTP says so; a redirect (to the registry's blob storage)
// is followed only over https to a public address, so a registry cannot
// have the gateway call a service inside the cluster for it. The account
// is sent to reg's host only.
func New(reg Registry, limits Limits) *Client {
	host := reg.Host
	if h, _, err := net.SplitHostPort(reg.Host); err == nil {
		host = h
	}
	return newClient(reg, limits, httpx.Guard{PublicOnly: true, Internal: []string{host}})
}

// NewPublic returns a Client that only reads, from any registry,
// anonymously and over https only: for importing a bundle someone names.
// It reaches no loopback, private or metadata address, a redirect's
// included, except the hosts in allow (an admin's list), which may be
// private but not metadata addresses. Inspect, ReadFile, Archive and Files
// take any repository; Publish has no registry to push to.
func NewPublic(allow []string, limits Limits) *Client {
	c := newClient(Registry{}, limits, httpx.Guard{PublicOnly: true, Internal: allow})
	c.anywhere = true
	return c
}

func newClient(reg Registry, limits Limits, g httpx.Guard) *Client {
	t := g.Transport()
	t.ResponseHeaderTimeout = 30 * time.Second
	hc := &http.Client{
		Transport: retry.NewTransport(schemeCheck{registry: reg.Host, plain: reg.PlainHTTP, next: t}),
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("bundle: too many redirects")
			}
			return nil
		},
	}
	c := &auth.Client{Client: hc, Cache: auth.NewCache()}
	if reg.Credentials != nil {
		c.Credential = func(ctx context.Context, hostport string) (auth.Credential, error) {
			// Asked at each sign-in to the registry, never for another
			// host (a token service elsewhere included).
			if hostport != reg.Host {
				return auth.EmptyCredential, nil
			}
			u, p, err := reg.Credentials(ctx)
			if err != nil {
				return auth.EmptyCredential, err
			}
			return auth.Credential{Username: u, Password: p}, nil
		}
	}
	return &Client{reg: reg, limits: limits, http: c, timeout: DefaultTimeout}
}

// schemeCheck refuses plain http except to the registry itself when it is
// configured so.
type schemeCheck struct {
	registry string
	plain    bool
	next     http.RoundTripper
}

func (s schemeCheck) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" && !(s.plain && r.URL.Host == s.registry) {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, fmt.Errorf("bundle: refused plain http to %s", r.URL.Host)
	}
	return s.next.RoundTrip(r)
}

// bounded is ctx with the client's deadline.
func (c *Client) bounded(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, c.timeout)
}

// repository opens the repository full (host/namespace/name), which must be
// under the configured registry and namespace and name no tag or digest.
func (c *Client) repository(full string) (*remote.Repository, error) {
	base := c.reg.base()
	if !c.anywhere && !strings.HasPrefix(full, base+"/") {
		return nil, fmt.Errorf("%w: %s is not under %s", ErrOtherRegistry, full, base)
	}
	repo, err := remote.NewRepository(full)
	if err != nil || repo.Reference.Reference != "" {
		return nil, fmt.Errorf("%w: repository %q", ErrInvalid, full)
	}
	if !c.anywhere && repo.Reference.Registry != c.reg.Host {
		return nil, fmt.Errorf("%w: %s is not on %s", ErrOtherRegistry, full, c.reg.Host)
	}
	repo.PlainHTTP = c.reg.PlainHTTP
	repo.Client = c.http
	return repo, nil
}

// checkDigest refuses a digest that is not a well-formed sha256 one.
func checkDigest(s string) (digest.Digest, error) {
	d, err := digest.Parse(s)
	if err != nil || d.Algorithm() != digest.SHA256 {
		return "", fmt.Errorf("%w: digest %q is not sha256", ErrInvalid, s)
	}
	return d, nil
}
