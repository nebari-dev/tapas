package oci

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"golang.org/x/sync/errgroup"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
)

// Plan is what Publish would push for a folder: the tag and the files.
// ID names exactly those files (a SHA-256 over every path and digest):
// hand it to PublishPlan so what goes out is what a person reviewed.
type Plan struct {
	ID    string
	Tag   string
	Files []File
	// Left is what the walk left out, a pruned folder as <name>/.
	Left []string
}

// Preview lists the files Publish would push from src, with their digests,
// and the tag they get, without touching the network. src must not follow
// links out of the folder; pass an os.Root's FS.
func Preview(src fs.FS, limits Limits) (Plan, error) {
	p, _, err := plan(src, limits)
	return p, err
}

// plan walks src and hashes every file it keeps. It also returns pixi.toml
// and pixi.lock, which go into the tag.
func plan(src fs.FS, limits Limits) (Plan, [2][]byte, error) {
	var core [2][]byte
	toml, err := readCapped(src, "pixi.toml", limits.FileBytes)
	if err != nil {
		return Plan{}, core, err
	}
	if _, err := readFilters(toml); err != nil {
		return Plan{}, core, err
	}
	entries, left, err := walk(src, limits)
	if err != nil {
		return Plan{}, core, err
	}
	var assets []File
	var have [2]bool
	for _, e := range entries {
		file := File{Path: e.path}
		switch e.path {
		case "pixi.toml", "pixi.lock":
			b, err := readCapped(src, e.path, limits.FileBytes)
			if err != nil {
				return Plan{}, core, err
			}
			i := map[string]int{"pixi.toml": 0, "pixi.lock": 1}[e.path]
			core[i], have[i] = b, true
			continue
		}
		file.Size, file.Digest, err = hashFile(src, e.path, e.size)
		if err != nil {
			return Plan{}, core, err
		}
		assets = append(assets, file)
	}
	if !have[0] || !have[1] {
		return Plan{}, core, fmt.Errorf("%w: pixi.toml and pixi.lock must both be plain files at the top of the folder", ErrInvalid)
	}
	paths := make([]string, len(assets))
	for i, a := range assets {
		paths[i] = a.Path
	}
	if err := checkAssetPaths(paths); err != nil {
		return Plan{}, core, err
	}
	files := []File{
		{Path: "pixi.toml", Size: int64(len(core[0])), Digest: digest.FromBytes(core[0]).String()},
		{Path: "pixi.lock", Size: int64(len(core[1])), Digest: digest.FromBytes(core[1]).String()},
	}
	files = append(files, assets...)
	return Plan{ID: planID(files), Tag: tagOf(core[0], core[1], assets), Files: files, Left: left}, core, nil
}

// planID is a SHA-256 over each file's path and digest, in order. Unlike
// the tag, no two lists of files share it by moving text between files.
func planID(files []File) string {
	h := sha256.New()
	for _, f := range files {
		h.Write([]byte(f.Path))
		h.Write([]byte{0})
		h.Write([]byte(f.Digest))
		h.Write([]byte{0})
	}
	return digest.NewDigest(digest.SHA256, h).String()
}

// readCapped reads the file name of src, at most limit bytes.
func readCapped(src fs.FS, name string, limit int64) ([]byte, error) {
	f, err := src.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: no %s in the folder", ErrInvalid, name)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%w: %s is over %d bytes", ErrTooLarge, name, limit)
	}
	return b, nil
}

// hashFile is the size and digest of the file name of src, which the walk
// saw at size bytes; a file that changed size since is an error.
func hashFile(src fs.FS, name string, size int64) (int64, string, error) {
	f, err := src.Open(name)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, size+1))
	if err != nil {
		return 0, "", fmt.Errorf("read %s: %w", name, err)
	}
	if n != size {
		return 0, "", fmt.Errorf("%s changed while it was read", name)
	}
	return n, digest.NewDigest(digest.SHA256, h).String(), nil
}

// Publish pushes the files of src as a bundle to repo (a repository name
// under the configured namespace, such as "workflows/report"), tagged with
// its content hash as nebi tags it, and returns the version pinned by
// digest. src must not follow links out of the folder; pass an os.Root's
// FS. The folder is walked as `nebi publish` walks it: every file but .git,
// .pixi, links and what the top .gitignore and [tool.nebi.bundle] leave
// out; pixi.toml and pixi.lock are required. Publishing the same files
// again returns the version already there, so its tag never moves.
func (c *Client) Publish(ctx context.Context, repo string, src fs.FS) (Manifest, error) {
	return c.publish(ctx, repo, src, "")
}

// PublishPlan is Publish of the files a Preview listed as id: when the
// folder holds other files now, it publishes nothing and answers
// ErrChanged.
func (c *Client) PublishPlan(ctx context.Context, repo string, src fs.FS, id string) (Manifest, error) {
	if id == "" {
		return Manifest{}, fmt.Errorf("%w: no plan named", ErrChanged)
	}
	return c.publish(ctx, repo, src, id)
}

func (c *Client) publish(ctx context.Context, repo string, src fs.FS, wantID string) (Manifest, error) {
	if c.anywhere {
		return Manifest{}, fmt.Errorf("%w: a client for any registry only reads", ErrOtherRegistry)
	}
	ctx, cancel := c.bounded(ctx)
	defer cancel()
	p, core, err := plan(src, c.limits)
	if err != nil {
		return Manifest{}, err
	}
	if wantID != "" && p.ID != wantID {
		return Manifest{}, ErrChanged
	}
	full := c.reg.base() + "/" + repo
	r, err := c.repository(full)
	if err != nil {
		return Manifest{}, err
	}
	if m, err := c.existing(ctx, r, full, p); err == nil || !errors.Is(err, errdef.ErrNotFound) {
		return m, err
	}

	config := []byte("{}")
	configDesc := ocispec.Descriptor{MediaType: MediaTypeConfig, Digest: digest.FromBytes(config), Size: int64(len(config))}
	layers := make([]ocispec.Descriptor, len(p.Files))
	for i, f := range p.Files {
		mt := MediaTypeAsset
		switch i {
		case 0:
			mt = MediaTypePixiToml
		case 1:
			mt = MediaTypePixiLock
		}
		layers[i] = ocispec.Descriptor{
			MediaType:   mt,
			Digest:      digest.Digest(f.Digest),
			Size:        f.Size,
			Annotations: map[string]string{ocispec.AnnotationTitle: f.Path},
		}
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	g.Go(func() error { return pushBlob(gctx, r, configDesc, bytes.NewReader(config)) })
	for i, d := range layers {
		g.Go(func() error {
			if i < 2 {
				return pushBlob(gctx, r, d, bytes.NewReader(core[i]))
			}
			f, err := src.Open(p.Files[i].Path)
			if err != nil {
				return err
			}
			defer f.Close()
			return pushBlob(gctx, r, d, io.LimitReader(f, d.Size))
		})
	}
	if err := g.Wait(); err != nil {
		return Manifest{}, err
	}

	manifest := ocispec.Manifest{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageManifest,
		Config:    configDesc,
		Layers:    layers,
		Annotations: map[string]string{
			// No creation time, unlike nebi: the same files always make the
			// same manifest, so two publishes racing for one tag cannot
			// leave it on another digest than the one recorded.
			ocispec.AnnotationDescription: full + ":" + p.Tag,
		},
	}
	body, err := json.Marshal(manifest)
	if err != nil {
		return Manifest{}, err
	}
	md := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageManifest, Digest: digest.FromBytes(body), Size: int64(len(body))}
	if err := r.PushReference(ctx, md, bytes.NewReader(body), p.Tag); err != nil {
		return Manifest{}, fmt.Errorf("push manifest: %w", err)
	}
	return Manifest{Ref: Ref{Repository: full, Tag: p.Tag, Digest: md.Digest.String()}, Files: p.Files}, nil
}

// existing returns the version already tagged p.Tag in r when it holds
// exactly p's files, errdef.ErrNotFound when the tag is free.
func (c *Client) existing(ctx context.Context, r *remote.Repository, full string, p Plan) (Manifest, error) {
	desc, err := r.Resolve(ctx, p.Tag)
	if err != nil {
		return Manifest{}, err
	}
	m, err := c.Inspect(ctx, Ref{Repository: full, Digest: desc.Digest.String()})
	if err != nil {
		return Manifest{}, fmt.Errorf("tag %s is taken: %w", p.Tag, err)
	}
	if !sameFiles(m.Files, p.Files) {
		return Manifest{}, fmt.Errorf("%w: tag %s already names other files", ErrInvalid, p.Tag)
	}
	m.Ref.Tag = p.Tag
	return m, nil
}

func sameFiles(a, b []File) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// pushBlob pushes content as d unless the registry has it already. The
// registry checks the digest, so a file changed since it was hashed fails.
func pushBlob(ctx context.Context, r *remote.Repository, d ocispec.Descriptor, content io.Reader) error {
	if ok, err := r.Exists(ctx, d); err == nil && ok {
		return nil
	}
	if err := r.Push(ctx, d, content); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
		return fmt.Errorf("push %s: %w", d.Annotations[ocispec.AnnotationTitle], err)
	}
	return nil
}
