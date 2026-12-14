package telemetry_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/nebari-dev/javo/internal/telemetry"
)

func TestAModelCallIsOneSpanAndOneCount(t *testing.T) {
	full := telemetry.ModelCallAttrs{Surface: "app", Agent: "pi", Model: "openrouter/anthropic/claude-sonnet:beta"}
	tests := []struct {
		name     string
		attrs    telemetry.ModelCallAttrs
		outcome  string
		want     []string
		wantCode codes.Code
	}{
		{"an ok call", full, "ok",
			sorted("tapas.surface", "tapas.agent", "tapas.model", "tapas.outcome"), codes.Unset},
		{"a refused call is an error", full, "spend_limit",
			sorted("tapas.surface", "tapas.agent", "tapas.model", "tapas.outcome", "error.type"), codes.Error},
		{"empty tags are left off", telemetry.ModelCallAttrs{Surface: "chat", Model: "gpt-4o"}, "ok",
			sorted("tapas.surface", "tapas.model", "tapas.outcome"), codes.Unset},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec, reader := installProviders(t)
			ctx, end := telemetry.NewModelCalls().Start(context.Background(), tc.attrs)
			if ctx == nil {
				t.Fatal("Start returned a nil context")
			}
			end(tc.outcome)
			end(tc.outcome) // a second call neither ends nor counts again
			spans := rec.Ended()
			if len(spans) != 1 {
				t.Fatalf("%d spans, want 1", len(spans))
			}
			sp := spans[0]
			if sp.Name() != "model.call" {
				t.Errorf("span name %q", sp.Name())
			}
			got := keys(sp.Attributes())
			if len(got) != len(tc.want) {
				t.Fatalf("attributes %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("attributes %v, want %v", got, tc.want)
				}
			}
			for _, kv := range sp.Attributes() {
				switch kv.Key {
				case "tapas.outcome":
					if kv.Value.AsString() != tc.outcome {
						t.Errorf("tapas.outcome %q, want %q", kv.Value.AsString(), tc.outcome)
					}
				case "tapas.model":
					if kv.Value.AsString() != tc.attrs.Model {
						t.Errorf("tapas.model %q, want %q", kv.Value.AsString(), tc.attrs.Model)
					}
				}
			}
			if sp.Status().Code != tc.wantCode {
				t.Errorf("status %v, want %v", sp.Status().Code, tc.wantCode)
			}

			var rm metricdata.ResourceMetrics
			if err := reader.Collect(context.Background(), &rm); err != nil {
				t.Fatal(err)
			}
			var total int64
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					if m.Name != "tapas.ai.model_calls" {
						continue
					}
					for _, p := range m.Data.(metricdata.Sum[int64]).DataPoints {
						total += p.Value
						if v, ok := p.Attributes.Value("tapas.outcome"); !ok || v.AsString() != tc.outcome {
							t.Errorf("counter outcome %v, want %q", v, tc.outcome)
						}
						if p.Attributes.Len() != len(tc.want)-boolToInt(tc.wantCode == codes.Error) {
							t.Errorf("counter attributes %v", p.Attributes.ToSlice())
						}
					}
				}
			}
			if total != 1 {
				t.Errorf("counted %d calls, want 1", total)
			}
		})
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestNilModelCallsRecordsNothing(t *testing.T) {
	type ctxKey struct{}
	var c *telemetry.ModelCalls
	in := context.WithValue(context.Background(), ctxKey{}, "kept")
	ctx, end := c.Start(in, telemetry.ModelCallAttrs{Surface: "chat", Model: "m"})
	if ctx.Value(ctxKey{}) != "kept" {
		t.Error("the context was not passed through")
	}
	end("ok") // must not panic
}

// With no collector named, or one that cannot be reached, a model call and
// shutting telemetry down finish at once and fail nothing (journey 11).
func TestModelCallsNeverWaitOnACollector(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close() // nothing listens here any more
	tests := []struct{ name, endpoint string }{
		{"no endpoint", ""},
		{"an unreachable endpoint", deadURL},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			oldT, oldM := otel.GetTracerProvider(), otel.GetMeterProvider()
			t.Cleanup(func() { otel.SetTracerProvider(oldT); otel.SetMeterProvider(oldM) })
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", tc.endpoint)
			t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "500")
			stop, err := telemetry.Start(t.Context(), "javo", "test")
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, end := telemetry.NewModelCalls().Start(context.Background(), telemetry.ModelCallAttrs{Surface: "chat", Agent: "explain", Model: "gpt-4o"})
				end("ok")
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_ = stop(ctx) // an unreachable collector may fail the flush, never the call
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("a model call or shutdown blocked on the collector")
			}
		})
	}
}
