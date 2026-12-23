package oci

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing/fstest"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/registry/remote"
)

// maxManifestBytes bounds a manifest read; 2000 files take about 400 KiB.
const maxManifestBytes = 4 << 20

// pulled is a checked manifest: its files and their layers, in order.
type pulled struct {
	repo   *remote.Repository
	m      Manifest
	layers []ocispec.Descriptor
}

// Inspect reads the manifest of ref and checks it: the registry served
// exactly ref's digest, the config and every layer are nebi's bundle media
// types, every path is safe, and the files are within Limits. No file is
// fetched.
func (c *Client) Inspect(ctx context.Context, ref Ref) (Manifest, error) {
	ctx, cancel := c.bounded(ctx)
	defer cancel()
	p, err := c.resolve(ctx, ref)
	if err != nil {
		return Manifest{}, err
	}
	return p.m, nil
}

func (c *Client) resolve(ctx context.Context, ref Ref) (pulled, error) {
	d, err := checkDigest(ref.Digest)
	if err != nil {
		return pulled{}, err
	}
	r, err := c.repository(ref.Repository)
	if err != nil {
		return pulled{}, err
	}
	_, rc, err := r.Manifests().FetchReference(ctx, d.String())
	if err != nil {
		return pulled{}, fmt.Errorf("fetch manifest %s: %w", ref, err)
	}
	body, err := io.ReadAll(io.LimitReader(rc, maxManifestBytes+1))
	rc.Close()
	if err != nil {
		return pulled{}, fmt.Errorf("read manifest %s: %w", ref, err)
	}
	if len(body) > maxManifestBytes {
		return pulled{}, fmt.Errorf("%w: manifest over %d bytes", ErrTooLarge, maxManifestBytes)
	}
	if digest.FromBytes(body) != d {
		return pulled{}, fmt.Errorf("%w: manifest of %s", ErrDigest, ref)
	}
	var m ocispec.Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return pulled{}, fmt.Errorf("%w: manifest: %v", ErrInvalid, err)
	}
	if m.MediaType != "" && m.MediaType != ocispec.MediaTypeImageManifest || m.Config.MediaType != MediaTypeConfig {
		return pulled{}, fmt.Errorf("%w: %s is not a nebi bundle", ErrInvalid, ref)
	}
	layers, err := c.classify(m.Layers)
	if err != nil {
		return pulled{}, err
	}
	out := pulled{repo: r, layers: layers, m: Manifest{Ref: Ref{Repository: ref.Repository, Tag: ref.Tag, Digest: d.String()}}}
	for _, l := range layers {
		out.m.Files = append(out.m.Files, File{Path: l.Annotations[ocispec.AnnotationTitle], Size: l.Size, Digest: l.Digest.String()})
	}
	return out, nil
}

// classify checks a bundle's layers as nebi does (one pixi.toml layer and
// one pixi.lock layer with those titles, any number of assets with safe,
// distinct paths, nothing else) and against Limits, and returns them
// pixi.toml first, pixi.lock second, then the assets in manifest order.
func (c *Client) classify(layers []ocispec.Descriptor) ([]ocispec.Descriptor, error) {
	var toml, lock *ocispec.Descriptor
	var assets []ocispec.Descriptor
	var total int64
	for i := range layers {
		l := layers[i]
		title := l.Annotations[ocispec.AnnotationTitle]
		if l.Size < 0 {
			return nil, fmt.Errorf("%w: layer %q has a negative size", ErrInvalid, title)
		}
		if _, err := checkDigest(l.Digest.String()); err != nil {
			return nil, err
		}
		switch l.MediaType {
		case MediaTypePixiToml, MediaTypePixiLock:
			want, slot := "pixi.toml", &toml
			if l.MediaType == MediaTypePixiLock {
				want, slot = "pixi.lock", &lock
			}
			if *slot != nil || title != want {
				return nil, fmt.Errorf("%w: core layer %q", ErrInvalid, title)
			}
			*slot = &l
		case MediaTypeAsset:
			assets = append(assets, l)
		default:
			return nil, fmt.Errorf("%w: layer of media type %q", ErrInvalid, l.MediaType)
		}
		if l.Size > c.limits.FileBytes {
			return nil, fmt.Errorf("%w: %s is over %d bytes", ErrTooLarge, title, c.limits.FileBytes)
		}
		total += l.Size
	}
	if toml == nil || lock == nil {
		return nil, fmt.Errorf("%w: no pixi.toml or pixi.lock", ErrInvalid)
	}
	paths := make([]string, len(assets))
	for i, a := range assets {
		paths[i] = a.Annotations[ocispec.AnnotationTitle]
	}
	if err := checkAssetPaths(paths); err != nil {
		return nil, err
	}
	if len(layers) > c.limits.Files {
		return nil, fmt.Errorf("%w: more than %d files", ErrTooLarge, c.limits.Files)
	}
	if total > c.limits.TotalBytes {
		return nil, fmt.Errorf("%w: the files are over %d bytes together", ErrTooLarge, c.limits.TotalBytes)
	}
	return append([]ocispec.Descriptor{*toml, *lock}, assets...), nil
}

// ReadFile returns the file at path of ref, checked against its digest, if
// it is at most limit bytes: for showing SKILL.md or workflow.yaml before
// an install.
func (c *Client) ReadFile(ctx context.Context, ref Ref, path string, limit int64) ([]byte, error) {
	ctx, cancel := c.bounded(ctx)
	defer cancel()
	p, err := c.resolve(ctx, ref)
	if err != nil {
		return nil, err
	}
	for i, f := range p.m.Files {
		if f.Path != path {
			continue
		}
		if f.Size > limit {
			return nil, fmt.Errorf("%w: %s is over %d bytes", ErrTooLarge, path, limit)
		}
		var buf bytes.Buffer
		if err := copyBlob(ctx, p.repo, p.layers[i], &buf); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	return nil, fmt.Errorf("%s: %w", path, errNoFile)
}

var errNoFile = errors.New("no such file in the bundle")

// Archive writes the files of ref to w as a gzipped tar of plain files
// (mode 0644; nebi's format keeps no modes), for Homes.Unpack. It fetches
// nothing before Inspect's checks pass, and writes nothing to w before
// every file is fetched and checked against its digest: the files wait in
// a temporary folder (at most Limits.TotalBytes), deleted on return. On an
// error w holds nothing, or an archive cut short if writing to w failed.
func (c *Client) Archive(ctx context.Context, ref Ref, w io.Writer) (Manifest, error) {
	ctx, cancel := c.bounded(ctx)
	defer cancel()
	p, err := c.resolve(ctx, ref)
	if err != nil {
		return Manifest{}, err
	}
	spool, err := os.MkdirTemp("", "tapas-bundle-")
	if err != nil {
		return Manifest{}, err
	}
	defer os.RemoveAll(spool)
	for i := range p.m.Files {
		if err := fetchTo(ctx, p.repo, p.layers[i], filepath.Join(spool, strconv.Itoa(i))); err != nil {
			return Manifest{}, err
		}
	}
	zw := gzip.NewWriter(w)
	tw := tar.NewWriter(zw)
	for i, f := range p.m.Files {
		h := &tar.Header{Typeflag: tar.TypeReg, Name: f.Path, Size: f.Size, Mode: 0o644, Format: tar.FormatPAX}
		if err := tw.WriteHeader(h); err != nil {
			return Manifest{}, err
		}
		if err := copyFile(tw, filepath.Join(spool, strconv.Itoa(i)), f.Size); err != nil {
			return Manifest{}, err
		}
	}
	if err := tw.Close(); err != nil {
		return Manifest{}, err
	}
	if err := zw.Close(); err != nil {
		return Manifest{}, err
	}
	return p.m, nil
}

// Files reads the files of ref into memory, each checked against its
// digest, after Inspect's checks: at most Limits.TotalBytes. For an import,
// which checks the folder and publishes it again.
func (c *Client) Files(ctx context.Context, ref Ref) (Manifest, fstest.MapFS, error) {
	ctx, cancel := c.bounded(ctx)
	defer cancel()
	p, err := c.resolve(ctx, ref)
	if err != nil {
		return Manifest{}, nil, err
	}
	out := fstest.MapFS{}
	for i, f := range p.m.Files {
		var b bytes.Buffer
		if err := copyBlob(ctx, p.repo, p.layers[i], &b); err != nil {
			return Manifest{}, nil, err
		}
		out[f.Path] = &fstest.MapFile{Data: b.Bytes(), Mode: 0o644}
	}
	return p.m, out, nil
}

// fetchTo writes the blob d, checked, to a new file at name.
func fetchTo(ctx context.Context, r *remote.Repository, d ocispec.Descriptor, name string) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := copyBlob(ctx, r, d, f); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// copyFile copies exactly size bytes of the file name to w.
func copyFile(w io.Writer, name string, size int64) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.CopyN(w, f, size); err != nil {
		return err
	}
	return nil
}

// copyBlob copies the blob d to w and fails with ErrDigest when the
// registry serves other bytes or fewer than d names; bytes past d's size
// are never read. What it wrote to w is checked only once it returns nil.
// An empty blob is not fetched (some registries refuse to serve it).
func copyBlob(ctx context.Context, r *remote.Repository, d ocispec.Descriptor, w io.Writer) error {
	title := d.Annotations[ocispec.AnnotationTitle]
	if d.Size == 0 {
		if d.Digest != digest.FromBytes(nil) {
			return fmt.Errorf("%w: %s is empty but names digest %s", ErrDigest, title, d.Digest)
		}
		return nil
	}
	rc, err := r.Blobs().Fetch(ctx, d)
	if err != nil {
		return fmt.Errorf("fetch %s: %w", title, err)
	}
	defer rc.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(rc, d.Size))
	if err != nil {
		return fmt.Errorf("fetch %s: %w", title, err)
	}
	if n != d.Size {
		return fmt.Errorf("%w: %s ended after %d of %d bytes", ErrDigest, title, n, d.Size)
	}
	if digest.NewDigest(digest.SHA256, h) != d.Digest {
		return fmt.Errorf("%w: %s", ErrDigest, title)
	}
	return nil
}

// Changes are the files that differ between two versions.
type Changes struct {
	Added, Removed, Changed []File
}

// Diff lists the files of to that from lacks (Added), the files of from
// that to lacks (Removed), and the files in both whose content differs
// (Changed, as in to).
func Diff(from, to Manifest) Changes {
	old := make(map[string]File, len(from.Files))
	for _, f := range from.Files {
		old[f.Path] = f
	}
	var c Changes
	for _, f := range to.Files {
		o, ok := old[f.Path]
		switch {
		case !ok:
			c.Added = append(c.Added, f)
		case o.Digest != f.Digest:
			c.Changed = append(c.Changed, f)
		}
		delete(old, f.Path)
	}
	for _, f := range from.Files {
		if _, ok := old[f.Path]; ok {
			c.Removed = append(c.Removed, f)
		}
	}
	return c
}
