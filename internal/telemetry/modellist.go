package telemetry

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

const modelListRefreshFailures = "tapas.ai.model_list.refresh_failures"

// ModelListRefreshes counts the background refreshes of a person's model
// list that failed. A failure carries no attribute: not the person, not the
// cause. A nil *ModelListRefreshes records nothing.
type ModelListRefreshes struct {
	failures metric.Int64Counter
}

// NewModelListRefreshes returns ModelListRefreshes on the global meter
// provider; with none installed it does nothing.
func NewModelListRefreshes() *ModelListRefreshes {
	r := &ModelListRefreshes{}
	// An instrument that cannot be made is a no-op one; the refresh carries on.
	r.failures, _ = otel.Meter(scopeName).Int64Counter(modelListRefreshFailures,
		metric.WithDescription("Refreshes of a person's model list that failed"))
	return r
}

// Failed counts one failed refresh.
func (r *ModelListRefreshes) Failed(ctx context.Context) {
	if r == nil || r.failures == nil {
		return
	}
	r.failures.Add(ctx, 1)
}
