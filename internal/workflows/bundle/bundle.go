// Package bundle publishes and pulls a shared workflow's files as a nebi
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
package bundle

import (
	"errors"
	"fmt"
	"strings"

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
	// ErrDigest means the registry served content other than the digest
	// asked for: a manifest or a file was changed or cut short.
	ErrDigest = errors.New("bundle: content does not match its digest")
	// ErrOtherRegistry means a reference is not in the configured
	// registry and namespace; nothing is sent to it.
	ErrOtherRegistry = errors.New("bundle: reference outside the configured registry")
)

// Registry is where bundles go: Host (with port, no scheme), an optional
// Namespace every repository is under, and the credentials, sent to Host
// only. PlainHTTP is for test registries.
type Registry struct {
	Host      string
	Namespace string
	Username  string
	Password  string
	PlainHTTP bool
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
	Files      int
	FileBytes  int64
	TotalBytes int64
}

// DefaultLimits leave room for vendored dependencies while keeping a
// bundle small enough to unpack into a home in one go.
var DefaultLimits = Limits{Files: 2000, FileBytes: 64 << 20, TotalBytes: 128 << 20}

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
	reg    Registry
	limits Limits
	http   *auth.Client
}

// New returns a Client for reg.
func New(reg Registry, limits Limits) *Client {
	c := &auth.Client{Client: retry.DefaultClient, Cache: auth.NewCache()}
	if reg.Username != "" || reg.Password != "" {
		c.Credential = auth.StaticCredential(reg.Host, auth.Credential{Username: reg.Username, Password: reg.Password})
	}
	return &Client{reg: reg, limits: limits, http: c}
}

// repository opens the repository full (host/namespace/name), which must be
// under the configured registry and namespace.
func (c *Client) repository(full string) (*remote.Repository, error) {
	base := c.reg.base()
	if !strings.HasPrefix(full, base+"/") {
		return nil, fmt.Errorf("%w: %s is not under %s", ErrOtherRegistry, full, base)
	}
	repo, err := remote.NewRepository(full)
	if err != nil {
		return nil, fmt.Errorf("%w: repository %q: %v", ErrInvalid, full, err)
	}
	if repo.Reference.Registry != c.reg.Host {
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
