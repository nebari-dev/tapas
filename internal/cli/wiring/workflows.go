package wiring

import (
	"context"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/workflows"
	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// WorkflowBundles is the workflows registry the gateway publishes to and
// installs from, nil while none is configured (the routes then answer
// 503). The account is read from its mounted Secret each time the client
// signs in to the registry, so a Secret refreshed from outside Tapas works
// without a restart, and a Secret not filled yet does not stop the start.
func WorkflowBundles(p config.Platform) (workflows.Bundles, error) {
	r := p.Workflows.Registry
	if !r.Set() {
		return nil, nil
	}
	a, err := r.Access()
	if err != nil {
		return nil, err
	}
	return oci.New(oci.Registry{
		Host: a.Host, Namespace: a.Namespace, PlainHTTP: a.PlainHTTP,
		Credentials: func(context.Context) (string, string, error) { return r.Credentials() },
	}, oci.DefaultLimits), nil
}
