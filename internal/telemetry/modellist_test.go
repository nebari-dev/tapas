package telemetry_test

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/nebari-dev/javo/internal/telemetry"
)

func TestModelListRefreshFailuresAreCounted(t *testing.T) {
	tests := []struct {
		name     string
		failures int
		want     int64
	}{
		{"none", 0, 0},
		{"one", 1, 1},
		{"three", 3, 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, reader := installProviders(t)
			r := telemetry.NewModelListRefreshes()
			for range tc.failures {
				r.Failed(context.Background())
			}
			var rm metricdata.ResourceMetrics
			if err := reader.Collect(context.Background(), &rm); err != nil {
				t.Fatal(err)
			}
			var got int64
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					if m.Name != "tapas.ai.model_list.refresh_failures" {
						continue
					}
					for _, p := range m.Data.(metricdata.Sum[int64]).DataPoints {
						if p.Attributes.Len() != 0 {
							t.Errorf("a refresh failure carries attributes %v, want none", p.Attributes.ToSlice())
						}
						got += p.Value
					}
				}
			}
			if got != tc.want {
				t.Errorf("counted %d failures, want %d", got, tc.want)
			}
		})
	}
}

func TestNilModelListRefreshesRecordsNothing(t *testing.T) {
	var r *telemetry.ModelListRefreshes
	r.Failed(context.Background()) // must not panic
}
