package telemetry_test

import (
	"context"
	"sort"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/nebari-dev/javo/internal/telemetry"
)

// installProviders makes the global providers an in-memory exporter and a
// manual reader, restoring the old ones when the test ends.
func installProviders(t *testing.T) (*tracetest.SpanRecorder, *sdkmetric.ManualReader) {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	reader := sdkmetric.NewManualReader()
	oldT, oldM := otel.GetTracerProvider(), otel.GetMeterProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetTracerProvider(oldT); otel.SetMeterProvider(oldM) })
	return rec, reader
}

func keys(kvs []attribute.KeyValue) []string {
	var out []string
	for _, kv := range kvs {
		out = append(out, string(kv.Key))
	}
	sort.Strings(out)
	return out
}

func sorted(s ...string) []string { sort.Strings(s); return s }

func refusalPoints(t *testing.T, reader *sdkmetric.ManualReader) []metricdata.DataPoint[int64] {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "tapas.connector.refusals" {
				return m.Data.(metricdata.Sum[int64]).DataPoints
			}
		}
	}
	return nil
}

func TestACallIsOneSpanWithOnlyTheListedAttributes(t *testing.T) {
	// What is known when the call starts: the connector and the tool.
	start := telemetry.CallAttrs{Connector: "gmail", Tool: "send_message"}
	// What the broker verified by the time the call ended (Q79).
	jobEnd := telemetry.CallEnd{JobName: "digest", JobID: "j1", RunID: "r1", Mode: "write"}
	// Tool carries something that looks like arguments: it is the tool's
	// name as given, and nothing else is ever read from a call.
	odd := telemetry.CallAttrs{Connector: "gmail", Tool: `{"to":"a@b.c","body":"secret"}`}

	tests := []struct {
		name    string
		attrs   telemetry.CallAttrs
		end     telemetry.CallEnd
		want    []string
		errType string
	}{
		{"a job call", start, with(jobEnd, "ok", "allow"),
			sorted("tapas.job.name", "tapas.job.id", "tapas.run.id", "tapas.connector", "tapas.tool", "tapas.tool.mode", "tapas.outcome", "tapas.policy.effect"), ""},
		{"an interactive call has no job or run", start, telemetry.CallEnd{Outcome: "ok", Mode: "read"},
			sorted("tapas.connector", "tapas.tool", "tapas.tool.mode", "tapas.outcome"), ""},
		{"a refused call names the outcome as its error", start, with(jobEnd, "denied_policy", "deny"),
			sorted("tapas.job.name", "tapas.job.id", "tapas.run.id", "tapas.connector", "tapas.tool", "tapas.tool.mode", "tapas.outcome", "tapas.policy.effect", "error.type"), "denied_policy"},
		{"a call refused before its run was verified has no job, run or mode", start, telemetry.CallEnd{Outcome: "denied_token"},
			sorted("tapas.connector", "tapas.tool", "tapas.outcome", "error.type"), "denied_token"},
		{"a tool name that looks like arguments adds no attribute", odd, telemetry.CallEnd{Outcome: "ok", Effect: "allow", Mode: "write"},
			sorted("tapas.connector", "tapas.tool", "tapas.tool.mode", "tapas.outcome", "tapas.policy.effect"), ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec, _ := installProviders(t)
			ctx, end := telemetry.NewCalls().Start(context.Background(), tc.attrs)
			if ctx == nil {
				t.Fatal("Start returned a nil context")
			}
			end(tc.end)
			spans := rec.Ended()
			if len(spans) != 1 {
				t.Fatalf("%d spans, want 1", len(spans))
			}
			sp := spans[0]
			if sp.Name() != "connector.call" {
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
			want := map[attribute.Key]string{
				"error.type": tc.errType, "tapas.outcome": tc.end.Outcome, "tapas.job.name": tc.end.JobName,
				"tapas.job.id": tc.end.JobID, "tapas.run.id": tc.end.RunID, "tapas.tool.mode": tc.end.Mode,
			}
			for _, kv := range sp.Attributes() {
				if w, ok := want[kv.Key]; ok && kv.Value.AsString() != w {
					t.Errorf("%s %q, want %q", kv.Key, kv.Value.AsString(), w)
				}
			}
		})
	}
}

// with is e ended with outcome and effect.
func with(e telemetry.CallEnd, outcome, effect string) telemetry.CallEnd {
	e.Outcome, e.Effect = outcome, effect
	return e
}

func TestOnlyRefusalsAreCounted(t *testing.T) {
	tests := []struct {
		name    string
		outcome string
		effect  string
		want    int64
	}{
		{"allowed call", "ok", "allow", 0},
		{"a call no rule was asked about", "ok", "", 0},
		{"a connector failure is not a refusal", "tool_error", "allow", 0},
		{"a deny", "denied_policy", "deny", 1},
		{"a rule asking for approval that refused a job's call", "denied_policy", "require_approval", 1},
		{"a person's call a rule asked approval for became a plan, not a refusal", "proposed", "require_approval", 0},
		{"an outcome the broker marks refused", "denied_authz", "", 1},
		{"a job's lapsed connection", "denied_not_connected", "", 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, reader := installProviders(t)
			_, end := telemetry.NewCalls().Start(context.Background(), telemetry.CallAttrs{Connector: "gmail", Tool: "t"})
			end(telemetry.CallEnd{Outcome: tc.outcome, Effect: tc.effect, Mode: "read"})
			pts := refusalPoints(t, reader)
			var total int64
			for _, p := range pts {
				total += p.Value
				if v, ok := p.Attributes.Value("tapas.outcome"); !ok || v.AsString() != tc.outcome {
					t.Errorf("counter outcome attribute %v, want %q", v, tc.outcome)
				}
				if p.Attributes.Len() != 1 {
					t.Errorf("counter has %d attributes, want only tapas.outcome", p.Attributes.Len())
				}
			}
			if total != tc.want {
				t.Errorf("refusals counted %d, want %d", total, tc.want)
			}
		})
	}
}

func TestACallWithNoProvidersInstalledIsHarmless(t *testing.T) {
	tests := []struct{ name, outcome, effect string }{
		{"allowed", "ok", "allow"},
		{"refused", "denied_policy", "deny"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, end := telemetry.NewCalls().Start(context.Background(), telemetry.CallAttrs{Connector: "c", Tool: "t"})
			if ctx == nil {
				t.Fatal("nil context")
			}
			end(telemetry.CallEnd{Outcome: tc.outcome, Effect: tc.effect, Mode: "read"})
			end(telemetry.CallEnd{Outcome: tc.outcome, Effect: tc.effect, Mode: "read"}) // a second call must not panic
		})
	}
}

func TestASpanIsAClientSpanAndFailsWhenTheOutcomeIsNotOK(t *testing.T) {
	tests := []struct {
		name    string
		outcome string
		effect  string
		want    codes.Code
		desc    string
	}{
		{"ok leaves the status unset", "ok", "allow", codes.Unset, ""},
		{"a refusal is an error", "denied_policy", "deny", codes.Error, "denied_policy"},
		{"a connector failure is an error", "tool_error", "allow", codes.Error, "tool_error"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec, _ := installProviders(t)
			_, end := telemetry.NewCalls().Start(context.Background(), telemetry.CallAttrs{Connector: "c", Tool: "t"})
			end(telemetry.CallEnd{Outcome: tc.outcome, Effect: tc.effect, Mode: "read"})
			sp := rec.Ended()[0]
			if sp.SpanKind() != trace.SpanKindClient {
				t.Errorf("span kind %v, want client", sp.SpanKind())
			}
			if sp.Status().Code != tc.want || sp.Status().Description != tc.desc {
				t.Errorf("status %+v, want code %v description %q", sp.Status(), tc.want, tc.desc)
			}
		})
	}
}
