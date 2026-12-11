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

// RemoveConnectorsWith is removeConnectors of owner's job name, running
// between after its checks and before it writes, so a test can change the
// job there, as a race would.
func (s *API) RemoveConnectorsWith(ctx context.Context, name, owner string, between func()) error {
	_, err := s.removeConnectorsWith(ctx, &jobNameInput{Name: name, Owner: owner}, between)
	return err
}
