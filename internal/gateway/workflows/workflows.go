// Package workflows serves sharing a workflow (#319): its publisher pushes a
// folder of their home to an OCI registry as a Nebi bundle, one immutable
// version at a time, and colleagues install their own copy, which runs as
// them. Every route answers 404 unless workflows.enabled.
//
// The catalogue (which workflows and versions exist, each version a
// reference pinned by digest) and the registry (the bundles themselves)
// are interfaces here: the store and the OCI layer implement them.
package workflows

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/storage"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// Workflow is one published workflow in the catalogue. Name is the
// SKILL.md name, unique per publisher.
type Workflow struct {
	ID, Publisher, Name, Description string
	Latest                           int64
	CreatedAt, UpdatedAt             time.Time
}

// Version is one published version: the bundle at Repository, pinned by
// Digest (the manifest's), and what changed since the one before.
type Version struct {
	WorkflowID                       string
	Version                          int64
	Repository, Digest, Tag, Changes string
	PublishedAt                      time.Time
}

// Ref is the reference a version installs from: Repository@Digest.
func (v Version) Ref() string { return v.Repository + "@" + v.Digest }

// ErrUnchanged is the catalogue's answer to a version whose digest is the
// latest version's.
var ErrUnchanged = errors.New("workflows: same files as the latest version")

// Catalogue keeps the published workflows and their versions, never their
// files.
type Catalogue interface {
	// Publish records v as the next version of the publisher's workflow
	// w.Name, making the workflow on its first version; ErrUnchanged when
	// v's digest is the latest's.
	Publish(ctx context.Context, actor model.Actor, w Workflow, v Version) (Version, error)
	// Get is one workflow; store.ErrNotFound when there is none.
	Get(ctx context.Context, id string) (Workflow, error)
}

// Bundles pushes workflow bundles to the registry configured for
// workflows: what the routes use of oci.Client.
type Bundles interface {
	// Publish pushes the files of src, chosen as nebi publish chooses
	// them, as a bundle in the repository repo; the same files again
	// answer the version already there.
	Publish(ctx context.Context, repo string, src fs.FS) (oci.Manifest, error)
	// PublishPlan is Publish of exactly the files a Preview named id;
	// oci.ErrChanged when src no longer holds them.
	PublishPlan(ctx context.Context, repo string, src fs.FS, id string) (oci.Manifest, error)
}

// Options are the platform's: workflows.enabled and what serves the
// catalogue and the registry. A nil Catalogue or Bundles answers 503 on
// the routes that need it.
type Options struct {
	Enabled   bool
	Catalogue Catalogue
	Bundles   Bundles
}

// API serves the workflow routes.
type API struct {
	DB    *store.Store
	Roles config.Roles
	Homes storage.Homes
	Options
}

// Register adds the workflow routes.
func (a *API) Register(api huma.API) {
	a.registerPublish(api)
	a.registerPreview(api)
}

func tagged(op huma.Operation) huma.Operation {
	op.Tags = []string{"workflows"}
	op.Errors = append(op.Errors, http.StatusUnauthorized, http.StatusNotFound)
	return op
}

func (a *API) on() error {
	if !a.Enabled {
		return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgWorkflowsOff))
	}
	return nil
}

// session is on plus a person signed in in the browser: no API token may
// share or take in a workflow.
func (a *API) session(ctx context.Context) error {
	if err := a.on(); err != nil {
		return err
	}
	if authn.NoTokens(ctx) != nil {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgWorkflowSessionOnly))
	}
	return nil
}

// member checks the caller may use workflows: whoever may create jobs.
func (a *API) member(ctx context.Context) error {
	u := authn.User(ctx)
	if d := authz.Decide(u, authz.RolesOf(u, a.Roles), authz.ActCreateJob, authz.Object{}); !d.Allowed {
		return problem.New(http.StatusForbidden, reasons.Msg(d.Code))
	}
	return nil
}

// ownJob is the caller's own job name: looked up among the caller's only,
// with no ?owner=, so not even a platform admin reaches someone else's.
// Missing, deleted and not the caller's answer the same 404.
func (a *API) ownJob(ctx context.Context, name string) (model.Job, error) {
	u := authn.User(ctx)
	notFound := problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgJobNotFound))
	job, err := a.DB.Jobs().GetByOwnerName(ctx, u.ID, name)
	switch {
	case errors.Is(err, store.ErrNotFound) || err == nil && !job.DeletedAt.IsZero():
		return model.Job{}, notFound
	case err != nil:
		return model.Job{}, problem.Internal("read job", err)
	}
	if d := authz.Decide(u, authz.RolesOf(u, a.Roles), authz.ActManageJob, authz.Object{Job: &job}); !d.Allowed || d.Via != "owner" {
		return model.Job{}, notFound
	}
	return job, nil
}

// homeStarting is the answer while the person's file pod starts: try again
// in a moment, as the files routes say.
func homeStarting() error {
	return problem.Reason(http.StatusServiceUnavailable, reasons.HomeStarting).WithHeader("Retry-After", "2")
}

// busy is the answer while this gateway pulls as many bundles as it may at
// once.
func busy() error {
	return problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgWorkflowBusy)).WithHeader("Retry-After", "5")
}
