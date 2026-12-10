//go:build !local

package jobs

import (
	"context"
	"encoding/json"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/model"
)

// ApplyJobWith is ApplyJob running between after its checks and before it
// writes, so a test can make the job there, as a race would.
func (s *API) ApplyJobWith(ctx context.Context, target string, body json.RawMessage, pin connectors.JobPin, c model.JobConnectors, between func()) error {
	return s.applyJob(ctx, target, body, pin, c, between)
}
