package wiring

import (
	"context"
	"io/fs"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/workflows"
	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// WorkflowBundles is the workflows registry the gateway publishes to and
// installs from, nil while none is configured (the routes then answer
// 503). The credentials are read once, at start: restart the gateway after
// changing their Secret.
func WorkflowBundles(p config.Platform) (workflows.Bundles, error) {
	if !p.Workflows.Registry.Set() {
		return nil, nil
	}
	a, err := p.Workflows.Registry.Access()
	if err != nil {
		return nil, err
	}
	return ociBundles{oci.New(oci.Registry{
		Host: a.Host, Namespace: a.Namespace, Username: a.Username, Password: a.Password, PlainHTTP: a.PlainHTTP,
	}, oci.DefaultLimits)}, nil
}

// ociBundles is the OCI layer as the workflow routes ask for it.
type ociBundles struct{ c *oci.Client }

func (b ociBundles) Publish(ctx context.Context, repo string, fsys fs.FS) (workflows.Ref, error) {
	m, err := b.c.Publish(ctx, repo, fsys)
	if err != nil {
		return workflows.Ref{}, err
	}
	return workflows.Ref{Repository: m.Ref.Repository, Digest: m.Ref.Digest, Tag: m.Ref.Tag}, nil
}
