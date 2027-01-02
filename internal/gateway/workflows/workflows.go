// Package workflows serves sharing a workflow (#319): its publisher pushes a
// folder of their home to an OCI registry as a Nebi bundle, one immutable
// version at a time, and colleagues install their own copy, which runs as
// them. Every route answers 404 unless workflows.enabled.
//
// The catalogue (which workflows and versions exist, each version a
// reference pinned by digest) is the store's (store.Workflows); the
// bundles themselves are in the registry, reached through Bundles
// (oci.Client in production).
package workflows

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/jobs"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/storage"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// Bundles pushes and pulls workflow bundles in the registry configured for
// workflows: what the routes use of oci.Client.
type Bundles interface {
	// Publish pushes the files of src, chosen as nebi publish chooses
	// them, as a bundle in the repository repo; the same files again
	// answer the version already there.
	Publish(ctx context.Context, repo string, src fs.FS) (oci.Manifest, error)
	// PublishPlan is Publish of exactly the files a Preview named id;
	// oci.ErrChanged when src no longer holds them.
	PublishPlan(ctx context.Context, repo string, src fs.FS, id string) (oci.Manifest, error)
	// Inspect lists the files of the bundle ref, pinned by digest.
	Inspect(ctx context.Context, ref oci.Ref) (oci.Manifest, error)
	// ReadFile is one file of the bundle, at most limit bytes.
	ReadFile(ctx context.Context, ref oci.Ref, path string, limit int64) ([]byte, error)
	// Archive writes the bundle's files, each checked against its digest,
	// as a gzipped tar; on an error what it wrote must be thrown away.
	Archive(ctx context.Context, ref oci.Ref, w io.Writer) (oci.Manifest, error)
}

// Options are the platform's: workflows.enabled and the registry. A nil
// Bundles answers 503 on the routes that need the registry.
type Options struct {
	Enabled bool
	Bundles Bundles
	// Environments holds the platform's bundled pixi environments, one
	// folder per template environment name with its pixi.toml and
	// pixi.lock (podfiles.ImageDir/envs): a command job's folder publishes
	// with its template's when it has none of its own. Nil offers none.
	Environments fs.FS
	// Fingerprints finds the publisher's secret values in the files a
	// publish writes from a job (secrets.Lookout); nil looks for none and
	// says so.
	Fingerprints *secrets.Fingerprinter
	// ReadTimeout bounds reading a folder for a preview, its listings
	// included; 0 is DefaultReadTimeout.
	ReadTimeout time.Duration
	// Sources is where imports read workflows made outside (NewSources);
	// nil answers 503 on the import routes.
	Sources Sources
	// GitHub gives a person's GitHub connection's token, for importing
	// from a private github.com repository; nil reads public ones only.
	GitHub GitHubTokens
	// Events is starting installed copies from events; off by default.
	Events EventOptions
}

// API serves the workflow routes.
type API struct {
	DB    *store.Store
	Roles config.Roles
	Homes storage.Homes
	// Connectors names the connectors a workflow's calls go to; nil
	// leaves them unnamed.
	Connectors Connectors
	// JobPolicy words a workflow's job rules in Tapas's words and makes
	// their examples; nil leaves rules unworded, with a problem saying so.
	JobPolicy policy.JobChecker
	// Jobs makes the installed copies, with the jobs routes' checks.
	Jobs *jobs.API
	// URLs is where the platform is served: an event address is absolute
	// on its UI host.
	URLs config.URLs
	Options

	// archives holds a slot per bundle being pulled (slots).
	slotsOnce sync.Once
	archives  chan struct{}
}

// Register adds the workflow routes.
func (a *API) Register(api huma.API) {
	a.registerPublish(api)
	a.registerPreview(api)
	a.registerRead(api)
	a.registerInstall(api)
	a.registerWithdraw(api)
	a.registerMove(api)
	a.registerImport(api)
	a.registerEvents(api)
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
