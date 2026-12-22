// Package gitsrc fetches one folder of a Git repository at one commit, over
// Git's smart HTTP, for importing a workflow defined outside Tapas.
//
// A ref (a branch, a tag, or a full commit SHA; the default branch when
// empty) is resolved to a full commit SHA from what the server advertises.
// Only that commit is fetched, shallow: where the server allows it, its
// trees first without any file (a partial fetch, filter blob:none) and then
// only the files of the folder; else the commit's whole tree at depth 1.
// Every object the server sends is checked against Limits by its declared
// size before it is unpacked, so a pack cannot inflate past them. A link or
// a submodule in the folder is refused, never followed.
//
// The addresses it reaches are the caller's to guard: the Fetcher's Client
// (Client in production refuses plain http and private, loopback and
// metadata addresses, after name resolution).
package gitsrc

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"testing/fstest"
	"time"

	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/storage/filesystem"

	"github.com/nebari-dev/javo/internal/httpx"
)

var (
	// ErrInvalid is a source that cannot be fetched as given: not an https
	// address, a folder path that leaves the repository, a ref that is not a
	// branch, tag or full commit SHA, or a folder holding a link or a
	// submodule.
	ErrInvalid = errors.New("git: invalid source")
	// ErrNotFound is a repository, ref or folder the server does not have
	// (or will not show without credentials).
	ErrNotFound = errors.New("git: not found")
	// ErrAuth is a repository that needs credentials the fetch did not have.
	ErrAuth = errors.New("git: the repository needs credentials")
	// ErrTooLarge is a folder or a pack over Limits.
	ErrTooLarge = errors.New("git: over its limits")
	// ErrBySHA is a commit SHA that is not a branch or tag, on a server
	// that fetches only what it advertises.
	ErrBySHA = errors.New("git: this server does not fetch a commit by its SHA")
)

// Source is a folder of a repository at a ref.
type Source struct {
	// URL is the repository's https address.
	URL string
	// Ref is a branch, a tag or a full 40-character commit SHA; empty is
	// the repository's default branch.
	Ref string
	// Path is the folder, relative to the repository's root, forward
	// slashes; empty is the root.
	Path string
}

// Limits bound one fetch: the files of the folder, the bytes of any one
// and of all of them, and the bytes of the packs the server sends.
type Limits struct {
	Files      int
	FileBytes  int64
	TotalBytes int64
	PackBytes  int64
	// Time bounds the whole fetch; 0 is no bound beyond the context's.
	Time time.Duration
}

// Folder is what Fetch got: the full commit SHA the ref resolved to and the
// folder's files at that commit, by path relative to the folder.
type Folder struct {
	Commit string
	Files  fstest.MapFS
}

// Fetcher fetches folders with Client, within Limits.
type Fetcher struct {
	Client *http.Client
	Limits Limits
}

// Client is the HTTP client production fetches use: https only, to public
// addresses only except the hosts in allow (an admin's list, which may
// resolve to private addresses but still not to metadata ones), with at
// most three redirects, each checked the same way.
func Client(allow []string) *http.Client {
	g := httpx.Guard{PublicOnly: true, Internal: allow}
	t := g.Transport()
	t.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{
		Transport: httpsOnly{t},
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("git: too many redirects")
			}
			return nil
		},
	}
}

// httpsOnly refuses any request that is not https, an allowed host's
// included.
type httpsOnly struct{ next http.RoundTripper }

func (h httpsOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, httpx.ErrNotHTTPS
	}
	return h.next.RoundTrip(r)
}

// CheckURL refuses a repository address Fetch does not take: anything but
// https, an address carrying a user name or password, a query or a
// fragment, or one with no host or no path. It answers the address without
// a trailing slash.
func CheckURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Scheme != "https":
		return "", fmt.Errorf("%w: the repository address must start with https://", ErrInvalid)
	case u.User != nil:
		return "", fmt.Errorf("%w: the repository address must not carry a user name or password", ErrInvalid)
	case u.Host == "" || u.Opaque != "":
		return "", fmt.Errorf("%w: the repository address needs a host", ErrInvalid)
	case u.RawQuery != "" || u.Fragment != "" || u.ForceQuery:
		return "", fmt.Errorf("%w: the repository address must not have a query or a fragment", ErrInvalid)
	case strings.Trim(u.Path, "/") == "":
		return "", fmt.Errorf("%w: the repository address needs the repository's path", ErrInvalid)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// CleanPath is a folder path inside a repository: forward slashes, no
// leading or trailing slash, no "." or ".." segment. Empty is the root.
func CleanPath(p string) (string, error) {
	p = strings.Trim(p, "/")
	if p == "" {
		return "", nil
	}
	if !fs.ValidPath(p) || strings.Contains(p, "\\") {
		return "", fmt.Errorf("%w: the folder %q must be a path inside the repository, such as workflows/report", ErrInvalid, p)
	}
	return p, nil
}

// IsSHA reports whether ref is a full commit SHA, 40 lowercase hex digits.
func IsSHA(ref string) bool {
	if len(ref) != 40 || strings.ToLower(ref) != ref {
		return false
	}
	_, err := hex.DecodeString(ref)
	return err == nil
}

// Fetch resolves src.Ref to a commit and fetches src.Path at it. A non-empty
// token is sent as the password of a basic sign-in (GitHub's form for a
// token), to src's host only.
func (f *Fetcher) Fetch(ctx context.Context, src Source, token string) (Folder, error) {
	if f.Limits.Time > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, f.Limits.Time)
		defer cancel()
	}
	raw, err := CheckURL(src.URL)
	if err != nil {
		return Folder{}, err
	}
	dir, err := CleanPath(src.Path)
	if err != nil {
		return Folder{}, err
	}
	ep, err := transport.NewEndpoint(raw)
	if err != nil {
		return Folder{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var auth transport.AuthMethod
	if token != "" {
		auth = &githttp.BasicAuth{Username: "x-access-token", Password: token}
	}
	sess, err := githttp.NewClient(f.Client).NewUploadPackSession(ep, auth)
	if err != nil {
		return Folder{}, fetchError(err)
	}
	defer sess.Close()
	adv, err := sess.AdvertisedReferencesContext(ctx)
	if err != nil {
		return Folder{}, fetchError(err)
	}
	commit, err := resolve(adv, src.Ref)
	if err != nil {
		return Folder{}, err
	}
	caps := adv.Capabilities
	bySHA := caps.Supports(capability.AllowReachableSHA1InWant)
	if !advertised(adv, commit) && !bySHA {
		return Folder{}, fmt.Errorf("%w: name a branch or a tag instead", ErrBySHA)
	}

	tmp, err := os.MkdirTemp("", "gitsrc-")
	if err != nil {
		return Folder{}, err
	}
	defer os.RemoveAll(tmp)
	st := filesystem.NewStorage(osfs.New(tmp), cache.NewObjectLRU(8<<20))
	budget := &budget{left: f.Limits.PackBytes}

	// Without blobs first where the server can, then only the folder's.
	partial := caps.Supports(capability.Filter) && bySHA
	if err := f.fetch(ctx, sess, caps, st, []plumbing.Hash{commit}, true, partial, tmp, budget); err != nil {
		return Folder{}, err
	}
	files, err := f.list(st, commit, dir)
	if err != nil {
		return Folder{}, err
	}
	if partial && len(files) > 0 {
		var wants []plumbing.Hash
		seen := map[plumbing.Hash]bool{}
		for _, fl := range files {
			if !seen[fl.hash] {
				seen[fl.hash] = true
				wants = append(wants, fl.hash)
			}
		}
		if err := f.fetch(ctx, sess, caps, st, wants, false, false, tmp, budget); err != nil {
			return Folder{}, err
		}
	}
	out := Folder{Commit: commit.String(), Files: fstest.MapFS{}}
	var total int64
	for _, fl := range files {
		obj, err := st.EncodedObject(plumbing.BlobObject, fl.hash)
		if err != nil {
			return Folder{}, fmt.Errorf("git: the server did not send %s: %w", fl.path, err)
		}
		if obj.Size() > f.Limits.FileBytes {
			return Folder{}, fmt.Errorf("%w: %s is larger than %d bytes", ErrTooLarge, fl.path, f.Limits.FileBytes)
		}
		if total += obj.Size(); total > f.Limits.TotalBytes {
			return Folder{}, fmt.Errorf("%w: the folder's files are larger than %d bytes together", ErrTooLarge, f.Limits.TotalBytes)
		}
		r, err := obj.Reader()
		if err != nil {
			return Folder{}, err
		}
		b, err := io.ReadAll(io.LimitReader(r, obj.Size()+1))
		r.Close()
		if err != nil {
			return Folder{}, err
		}
		mode := fs.FileMode(0o644)
		if fl.mode == filemode.Executable {
			mode = 0o755
		}
		out.Files[fl.path] = &fstest.MapFile{Data: b, Mode: mode}
	}
	return out, nil
}

// fetchError is err from the transport in this package's terms.
func fetchError(err error) error {
	switch {
	case errors.Is(err, transport.ErrAuthenticationRequired), errors.Is(err, transport.ErrAuthorizationFailed):
		return fmt.Errorf("%w: %v", ErrAuth, err)
	case errors.Is(err, transport.ErrRepositoryNotFound), errors.Is(err, transport.ErrEmptyRemoteRepository):
		return fmt.Errorf("%w: no such repository, or it is private: %v", ErrNotFound, err)
	}
	return fmt.Errorf("git: %w", err)
}

// resolve is the commit ref names among what the server advertised: the
// default branch for "", a full SHA as it is, else a branch, then a tag
// (an annotated tag peeled to its commit). Only branches and tags are
// names: refs/pull/... and other hidden refs are refused.
func resolve(adv *packp.AdvRefs, ref string) (plumbing.Hash, error) {
	switch {
	case ref == "":
		if adv.Head == nil {
			return plumbing.ZeroHash, fmt.Errorf("%w: the repository has no default branch; name a branch or tag", ErrNotFound)
		}
		return *adv.Head, nil
	case IsSHA(ref):
		return plumbing.NewHash(ref), nil
	case strings.ContainsAny(ref, " ~^:?*[\\") || strings.Contains(ref, ".."):
		return plumbing.ZeroHash, fmt.Errorf("%w: %q is not a branch, tag or full commit SHA", ErrInvalid, ref)
	}
	names := []string{"refs/heads/" + ref, "refs/tags/" + ref}
	if strings.HasPrefix(ref, "refs/") {
		if !strings.HasPrefix(ref, "refs/heads/") && !strings.HasPrefix(ref, "refs/tags/") {
			return plumbing.ZeroHash, fmt.Errorf("%w: %q is not a branch or a tag", ErrInvalid, ref)
		}
		names = []string{ref}
	}
	for _, full := range names {
		if h, ok := adv.Peeled[full]; ok {
			return h, nil
		}
		if h, ok := adv.References[full]; ok {
			return h, nil
		}
	}
	return plumbing.ZeroHash, fmt.Errorf("%w: no branch or tag %q (a commit is named by its full 40-character SHA)", ErrNotFound, ref)
}

// advertised reports whether h is a commit the server listed.
func advertised(adv *packp.AdvRefs, h plumbing.Hash) bool {
	if adv.Head != nil && *adv.Head == h {
		return true
	}
	for _, m := range []map[string]plumbing.Hash{adv.References, adv.Peeled} {
		for _, x := range m {
			if x == h {
				return true
			}
		}
	}
	return false
}

// fetch asks for wants (shallow: at depth 1; partial: without blobs) and
// stores the pack in st, once checked against the limits.
func (f *Fetcher) fetch(ctx context.Context, sess transport.UploadPackSession, caps *capability.List, st *filesystem.Storage,
	wants []plumbing.Hash, shallow, partial bool, tmp string, b *budget) error {
	req := packp.NewUploadPackRequestFromCapabilities(caps)
	// The pack comes as it is: no side band to take apart, and no thin
	// pack, whose objects could refer to ones this fetch never had.
	for _, c := range []capability.Capability{capability.Sideband, capability.Sideband64k, capability.ThinPack} {
		req.Capabilities.Delete(c)
	}
	req.Wants = wants
	if shallow && caps.Supports(capability.Shallow) {
		req.Capabilities.Set(capability.Shallow)
		req.Depth = packp.DepthCommits(1)
	}
	if partial {
		req.Capabilities.Set(capability.Filter)
		req.Filter = packp.FilterBlobNone()
	}
	resp, err := sess.UploadPack(ctx, req)
	if err != nil {
		return fetchError(err)
	}
	defer resp.Close()
	pack, err := os.CreateTemp(tmp, "pack-")
	if err != nil {
		return err
	}
	defer pack.Close()
	n, err := io.Copy(pack, io.LimitReader(resp, b.left+1))
	if err != nil {
		return fmt.Errorf("git: read the pack: %w", err)
	}
	if b.left -= n; b.left < 0 {
		return fmt.Errorf("%w: the server sent more than %d bytes", ErrTooLarge, f.Limits.PackBytes)
	}
	if _, err := pack.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := f.checkPack(pack); err != nil {
		return err
	}
	if _, err := pack.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := packfile.UpdateObjectStorage(st, pack); err != nil {
		return fmt.Errorf("git: unpack: %w", err)
	}
	return nil
}

// budget is the pack bytes a fetch may still receive.
type budget struct{ left int64 }

// checkPack reads every object's declared size (for a delta, the size of
// the object it makes) before anything is unpacked: none may be over the
// limit of one file, nor all together over twice the folder's (trees and
// commits count too). go-git refuses an object that inflates past its
// declared size, so these bound what unpacking takes.
func (f *Fetcher) checkPack(r io.Reader) error {
	sc := packfile.NewScanner(r)
	_, count, err := sc.Header()
	if err != nil {
		return fmt.Errorf("git: read the pack: %w", err)
	}
	if limit := 4*f.Limits.Files + 64; int(count) > limit {
		return fmt.Errorf("%w: the server sent %d objects", ErrTooLarge, count)
	}
	var total int64
	for range count {
		h, err := sc.NextObjectHeader()
		if err != nil {
			return fmt.Errorf("git: read the pack: %w", err)
		}
		if h.Length > f.Limits.FileBytes {
			return fmt.Errorf("%w: an object of %d bytes", ErrTooLarge, h.Length)
		}
		size := h.Length
		var head headWriter
		if _, _, err := sc.NextObject(&head); err != nil {
			return fmt.Errorf("git: read the pack: %w", err)
		}
		if h.Type == plumbing.OFSDeltaObject || h.Type == plumbing.REFDeltaObject {
			// A delta starts with the size of its base, then of its result.
			rest := head.b.Bytes()
			_, rest = varint(rest)
			size, _ = varint(rest)
			if size < 0 || size > f.Limits.FileBytes {
				return fmt.Errorf("%w: an object larger than %d bytes", ErrTooLarge, f.Limits.FileBytes)
			}
		}
		if total += size; total > 2*f.Limits.TotalBytes {
			return fmt.Errorf("%w: the objects are larger than %d bytes together", ErrTooLarge, 2*f.Limits.TotalBytes)
		}
	}
	return nil
}

// headWriter keeps the first bytes written to it and drops the rest.
type headWriter struct{ b bytes.Buffer }

func (w *headWriter) Write(p []byte) (int, error) {
	if room := 32 - w.b.Len(); room > 0 {
		w.b.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// varint reads a delta header's little-endian base-128 size; -1 when b
// ends first or it does not fit.
func varint(b []byte) (int64, []byte) {
	var v int64
	for i, shift := 0, uint(0); i < len(b) && shift < 63; i, shift = i+1, shift+7 {
		v |= int64(b[i]&0x7f) << shift
		if b[i]&0x80 == 0 {
			return v, b[i+1:]
		}
	}
	return -1, nil
}

type file struct {
	path string
	hash plumbing.Hash
	mode filemode.FileMode
}

// list is the files of dir at commit, by path relative to dir, within the
// file limit. A link or a submodule is refused.
func (f *Fetcher) list(st *filesystem.Storage, commit plumbing.Hash, dir string) ([]file, error) {
	c, err := object.GetCommit(st, commit)
	if err != nil {
		return nil, fmt.Errorf("%w: %s is not a commit of this repository: %v", ErrNotFound, commit, err)
	}
	tree, err := c.Tree()
	if err != nil {
		return nil, fmt.Errorf("git: the commit's files: %w", err)
	}
	if dir != "" {
		if tree, err = tree.Tree(dir); err != nil {
			return nil, fmt.Errorf("%w: no folder %s at commit %s", ErrNotFound, dir, commit)
		}
	}
	var out []file
	var walk func(t *object.Tree, at string) error
	walk = func(t *object.Tree, at string) error {
		for _, e := range t.Entries {
			p := path.Join(at, e.Name)
			switch e.Mode {
			case filemode.Dir:
				sub, err := object.GetTree(st, e.Hash)
				if err != nil {
					return fmt.Errorf("git: the folder %s: %w", p, err)
				}
				if err := walk(sub, p); err != nil {
					return err
				}
			case filemode.Regular, filemode.Deprecated, filemode.Executable:
				if len(out) >= f.Limits.Files {
					return fmt.Errorf("%w: the folder holds more than %d files", ErrTooLarge, f.Limits.Files)
				}
				out = append(out, file{path: p, hash: e.Hash, mode: e.Mode})
			case filemode.Symlink:
				return fmt.Errorf("%w: %s is a link: a workflow folder holds only regular files", ErrInvalid, p)
			case filemode.Submodule:
				return fmt.Errorf("%w: %s is a submodule: a workflow folder holds only regular files", ErrInvalid, p)
			default:
				return fmt.Errorf("%w: %s is not a regular file", ErrInvalid, p)
			}
		}
		return nil
	}
	if err := walk(tree, ""); err != nil {
		return nil, err
	}
	return out, nil
}
