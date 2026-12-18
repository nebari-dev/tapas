package wiring

import (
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
	return oci.New(oci.Registry{
		Host: a.Host, Namespace: a.Namespace, Username: a.Username, Password: a.Password, PlainHTTP: a.PlainHTTP,
	}, oci.DefaultLimits), nil
}
