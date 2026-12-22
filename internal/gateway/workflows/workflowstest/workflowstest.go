// Package workflowstest is an in-memory registry for the workflow routes'
// tests: it keeps each pushed bundle's files by repository and digest, as
// workflows.Bundles sees a registry.
package workflowstest

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strconv"
	"sync"

	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// Host is the registry's host in every reference it answers.
const Host = "registry.example.com/workflows"

// Registry keeps pushed bundles in memory: each is its files by path.
type Registry struct {
	mu      sync.Mutex
	bundles map[string]map[string]string // repository@digest
	pulls   int
}

func NewRegistry() *Registry { return &Registry{bundles: map[string]map[string]string{}} }

// Publish keeps the files oci.Preview chooses from src, read as a push
// reads them.
func (r *Registry) Publish(ctx context.Context, repo string, src fs.FS) (oci.Manifest, error) {
	p, err := oci.Preview(src, oci.DefaultLimits)
	if err != nil {
		return oci.Manifest{}, err
	}
	return r.PublishPlan(ctx, repo, src, p.ID)
}

// PublishPlan is Publish of the plan id; oci.ErrChanged when src no
// longer holds its files.
func (r *Registry) PublishPlan(_ context.Context, repo string, src fs.FS, id string) (oci.Manifest, error) {
	p, err := oci.Preview(src, oci.DefaultLimits)
	if err != nil {
		return oci.Manifest{}, err
	}
	if p.ID != id {
		return oci.Manifest{}, oci.ErrChanged
	}
	files := map[string]string{}
	for _, f := range p.Files {
		b, err := fs.ReadFile(src, f.Path)
		if err != nil {
			return oci.Manifest{}, err
		}
		files[f.Path] = string(b)
	}
	return r.Put(repo, files), nil
}

// Put keeps files as a bundle of repo, as Publish does.
func (r *Registry) Put(repo string, files map[string]string) oci.Manifest {
	h := sha256.New()
	for _, p := range sortedPaths(files) {
		h.Write([]byte(p + "\x00" + strconv.Itoa(len(files[p])) + "\x00" + files[p]))
	}
	sum := hex.EncodeToString(h.Sum(nil))
	ref := oci.Ref{Repository: Host + "/" + repo, Digest: "sha256:" + sum, Tag: "sha-" + sum[:12]}
	r.mu.Lock()
	r.bundles[ref.String()] = files
	r.mu.Unlock()
	return oci.Manifest{Ref: ref, Files: manifestFiles(files)}
}

func sortedPaths(files map[string]string) []string {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}

func manifestFiles(files map[string]string) []oci.File {
	var out []oci.File
	for _, p := range sortedPaths(files) {
		sum := sha256.Sum256([]byte(files[p]))
		out = append(out, oci.File{Path: p, Size: int64(len(files[p])), Digest: "sha256:" + hex.EncodeToString(sum[:])})
	}
	return out
}

// Pushed is the files of the bundle repo@digest; nil when none was pushed.
func (r *Registry) Pushed(repo, digest string) map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bundles[repo+"@"+digest]
}

// Count is how many bundles were pushed.
func (r *Registry) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bundles)
}

// Pulls is how many times a bundle's files were fetched (ReadFile, Archive).
func (r *Registry) Pulls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pulls
}

func (r *Registry) bundle(ref oci.Ref) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.bundles[ref.String()]
	if !ok {
		return nil, fmt.Errorf("%w: no bundle %s", oci.ErrInvalid, ref)
	}
	return b, nil
}

func (r *Registry) Inspect(_ context.Context, ref oci.Ref) (oci.Manifest, error) {
	b, err := r.bundle(ref)
	if err != nil {
		return oci.Manifest{}, err
	}
	return oci.Manifest{Ref: ref, Files: manifestFiles(b)}, nil
}

func (r *Registry) ReadFile(_ context.Context, ref oci.Ref, path string, limit int64) ([]byte, error) {
	b, err := r.bundle(ref)
	if err != nil {
		return nil, err
	}
	c, ok := b[path]
	if !ok {
		return nil, fmt.Errorf("%w: no file %s", oci.ErrInvalid, path)
	}
	if int64(len(c)) > limit {
		return nil, oci.ErrTooLarge
	}
	r.mu.Lock()
	r.pulls++
	r.mu.Unlock()
	return []byte(c), nil
}

// Archive writes the bundle as a gzipped tar of plain files, mode 0644.
func (r *Registry) Archive(_ context.Context, ref oci.Ref, w io.Writer) (oci.Manifest, error) {
	b, err := r.bundle(ref)
	if err != nil {
		return oci.Manifest{}, err
	}
	r.mu.Lock()
	r.pulls++
	r.mu.Unlock()
	zw := gzip.NewWriter(w)
	tw := tar.NewWriter(zw)
	for _, p := range sortedPaths(b) {
		if err := tw.WriteHeader(&tar.Header{Name: p, Mode: 0o644, Size: int64(len(b[p])), Typeflag: tar.TypeReg}); err != nil {
			return oci.Manifest{}, err
		}
		if _, err := io.WriteString(tw, b[p]); err != nil {
			return oci.Manifest{}, err
		}
	}
	if err := tw.Close(); err != nil {
		return oci.Manifest{}, err
	}
	if err := zw.Close(); err != nil {
		return oci.Manifest{}, err
	}
	return oci.Manifest{Ref: ref, Files: manifestFiles(b)}, nil
}
