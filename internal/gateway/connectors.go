package gateway

import (
	"github.com/nebari-dev/javo/internal/gateway/connectors"
)

// connectorsAPI is the connector routes' API. Its routes are there in every
// build, so the OpenAPI document is the same for `javo local` and a
// cluster; with connectors off (always so in `javo local`) they answer 409.
func connectorsAPI(cfg Config) *connectors.API {
	a := &connectors.API{Registry: cfg.Connectors, Roles: cfg.Roles, PublicURL: cfg.MCP.PublicURL}
	if cfg.Connectors != nil {
		a.Vault, a.SignIn, a.Tools, a.Policy = cfg.ConnectorVault, cfg.ConnectorSignIn, connectorTools(cfg), cfg.ConnectorPolicy
	}
	return a
}
