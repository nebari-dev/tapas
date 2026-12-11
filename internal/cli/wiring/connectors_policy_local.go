//go:build local

package wiring

import (
	"context"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors/policy"
)

// connectorPolicy is none: a binary built with the tag local has no
// connectors (it refuses connectors.enabled before it gets here), so no
// policy engine is carried.
func connectorPolicy(context.Context, config.ConnectorPolicyCfg) policy.Checker { return nil }

// jobPolicy is none: with no connectors there are no job calls to decide.
func jobPolicy() (policy.JobChecker, error) { return nil, nil }
