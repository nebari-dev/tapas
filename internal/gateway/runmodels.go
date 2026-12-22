package gateway

import (
	"context"
	"errors"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// runModels is authn.Authenticator.RunModels over the store: a run token's
// job may call a model as its owner while it is a workflow job that has
// the token (model.Job.HasRunToken) and an installed copy whose owner
// accepted, at install or move, that its version uses a model
// (JobInstalled.Model). Nil while the gateway serves no model endpoint.
func runModels(cfg Config) func(ctx context.Context, job string) (bool, error) {
	if cfg.AgentModel == nil {
		return nil
	}
	return func(ctx context.Context, id string) (bool, error) {
		j, err := cfg.Store.Jobs().Get(ctx, id)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return false, nil
		case err != nil:
			return false, err
		}
		return j.DeletedAt.IsZero() && j.Spec.Engine == model.EngineWorkflow && j.HasRunToken() &&
			j.Installed != nil && j.Installed.Model, nil
	}
}
