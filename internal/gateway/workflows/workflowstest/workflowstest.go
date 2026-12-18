// Package workflowstest has an in-memory registry for the workflow routes'
// tests, and a stand-in for the catalogue until the store's lands (#319,
// part A).
package workflowstest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"strconv"
	"sync"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/workflows"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// Registry keeps pushed bundles in memory: each is its files by path.
type Registry struct {
	mu      sync.Mutex
	bundles map[string]map[string]string // repository@digest
}

func NewRegistry() *Registry { return &Registry{bundles: map[string]map[string]string{}} }

// Publish keeps the files oci.Preview chooses from fsys, read as a push
// reads them, under the plan's tag and a digest of its id.
func (r *Registry) Publish(ctx context.Context, repo string, fsys fs.FS) (oci.Manifest, error) {
	p, err := oci.Preview(fsys, oci.DefaultLimits)
	if err != nil {
		return oci.Manifest{}, err
	}
	return r.PublishPlan(ctx, repo, fsys, p.ID)
}

// PublishPlan is Publish of the plan id; oci.ErrChanged when fsys no
// longer holds its files.
func (r *Registry) PublishPlan(_ context.Context, repo string, fsys fs.FS, id string) (oci.Manifest, error) {
	p, err := oci.Preview(fsys, oci.DefaultLimits)
	if err != nil {
		return oci.Manifest{}, err
	}
	if p.ID != id {
		return oci.Manifest{}, oci.ErrChanged
	}
	files := map[string]string{}
	for _, f := range p.Files {
		b, err := fs.ReadFile(fsys, f.Path)
		if err != nil {
			return oci.Manifest{}, err
		}
		files[f.Path] = string(b)
	}
	sum := sha256.Sum256([]byte(p.ID))
	ref := oci.Ref{Repository: "registry.example.com/workflows/" + repo, Digest: "sha256:" + hex.EncodeToString(sum[:]), Tag: p.Tag}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bundles[ref.String()] = files
	return oci.Manifest{Ref: ref, Files: p.Files}, nil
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

// Catalogue keeps workflows and their versions in memory.
type Catalogue struct {
	mu        sync.Mutex
	workflows map[string]workflows.Workflow
	versions  map[string][]workflows.Version
}

func NewCatalogue() *Catalogue {
	return &Catalogue{workflows: map[string]workflows.Workflow{}, versions: map[string][]workflows.Version{}}
}

func (c *Catalogue) Publish(_ context.Context, _ model.Actor, w workflows.Workflow, v workflows.Version) (workflows.Version, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := ""
	for k, have := range c.workflows {
		if have.Publisher == w.Publisher && have.Name == w.Name {
			id = k
		}
	}
	if id == "" {
		id = "wf-" + strconv.Itoa(len(c.workflows)+1)
		w.CreatedAt = time.Unix(1, 0)
	} else {
		w.CreatedAt = c.workflows[id].CreatedAt
	}
	vs := c.versions[id]
	if n := len(vs); n > 0 && vs[n-1].Digest == v.Digest {
		return workflows.Version{}, workflows.ErrUnchanged
	}
	w.ID, v.WorkflowID, v.Version = id, id, int64(len(vs)+1)
	w.Latest, w.UpdatedAt, v.PublishedAt = v.Version, time.Unix(2, 0), time.Unix(2, 0)
	c.workflows[id] = w
	c.versions[id] = append(vs, v)
	return v, nil
}

func (c *Catalogue) Get(_ context.Context, id string) (workflows.Workflow, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	w, ok := c.workflows[id]
	if !ok {
		return workflows.Workflow{}, store.ErrNotFound
	}
	return w, nil
}

// Versions is workflow id's versions, oldest first.
func (c *Catalogue) Versions(id string) []workflows.Version {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]workflows.Version(nil), c.versions[id]...)
}
