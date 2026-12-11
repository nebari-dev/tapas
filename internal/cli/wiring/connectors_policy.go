//go:build !local

package wiring

import (
	"context"
	"fmt"
	"time"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/connectors/policy/opa"
)

// policyReloadEvery is how often the rules directory is read for changes.
// A ConfigMap's mount changes about a minute after the ConfigMap does.
const policyReloadEvery = 10 * time.Second

// connectorPolicy is OPA over the rules in c.RulesDir, loaded now and
// whenever they change until ctx ends. Rules that do not load deny every
// call (and are logged); a change that does not load keeps the last rules
// that did.
func connectorPolicy(ctx context.Context, c config.ConnectorPolicyCfg) policy.Checker {
	e := opa.New(opa.Config{Dir: c.RulesDir})
	e.Start(ctx, policyReloadEvery)
	return e
}

// jobPolicy is the built-in job rule templates, compiled once: what decides
// a job's connector calls by the job's own rules.
func jobPolicy() (policy.JobChecker, error) {
	r, err := opa.NewJobRules(opa.JobConfig{})
	if err != nil {
		return nil, fmt.Errorf("job rule templates: %w", err)
	}
	return r, nil
}
