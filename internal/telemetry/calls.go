package telemetry

import (
	"context"
	"strings"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const (
	callSpan       = "connector.call"
	refusalCounter = "tapas.connector.refusals"
	scopeName      = "github.com/nebari-dev/javo/internal/telemetry"

	outcomeOK = "ok"
)

// CallAttrs names a connector call by what is known when it starts: the
// connector and the tool. It has no field for an argument, a result, a token
// or anything a connector said, so none can reach a span or a metric.
type CallAttrs struct {
	Connector, Tool string
}

// CallEnd is how a call ended, and what was only known, or only verified,
// by then (Q79). JobName, JobID and RunID are set for a job's call once the
// broker confirmed the run is the job's, and empty otherwise; Mode is the
// tool's stored mode, empty when the call ended before it was read.
type CallEnd struct {
	Outcome, Effect       string
	JobName, JobID, RunID string
	Mode                  string
}

// Calls starts a span for each connector call and counts the ones Tapas
// refused. It uses the tracer and meter providers Start installed; with none
// installed those do nothing, and so does Calls.
type Calls struct {
	tracer   trace.Tracer
	refusals metric.Int64Counter
}

// NewCalls returns Calls on the global tracer and meter providers.
func NewCalls() *Calls {
	c := &Calls{tracer: otel.Tracer(scopeName)}
	// An instrument that cannot be made is a no-op one; the call carries on.
	c.refusals, _ = otel.Meter(scopeName).Int64Counter(refusalCounter,
		metric.WithDescription("Connector calls Tapas refused, by outcome"))
	return c
}

// Start begins the span of a call. The returned end func finishes it with
// how the call ended (CallEnd): the outcome, the effect of the policy check
// ("" when none was asked), and the job, run and mode when known. It counts
// a refusal when the outcome starts "denied_" (Q80); the effect does not
// decide it, so a person's call a rule wanted approved, which became a
// plan, is not one. Only the first call of end counts.
func (c *Calls) Start(ctx context.Context, a CallAttrs) (context.Context, func(CallEnd)) {
	ctx, span := c.tracer.Start(ctx, callSpan, trace.WithAttributes(
		attribute.String("tapas.connector", a.Connector),
		attribute.String("tapas.tool", a.Tool),
	), trace.WithSpanKind(trace.SpanKindClient))
	var once sync.Once
	return ctx, func(e CallEnd) {
		once.Do(func() {
			attrs := make([]attribute.KeyValue, 0, 8)
			for _, kv := range []struct{ key, value string }{
				{"tapas.job.name", e.JobName}, {"tapas.job.id", e.JobID}, {"tapas.run.id", e.RunID},
				{"tapas.tool.mode", e.Mode}, {"tapas.policy.effect", e.Effect},
			} {
				if kv.value != "" {
					attrs = append(attrs, attribute.String(kv.key, kv.value))
				}
			}
			attrs = append(attrs, attribute.String("tapas.outcome", e.Outcome))
			if e.Outcome != outcomeOK {
				attrs = append(attrs, attribute.String("error.type", e.Outcome))
				span.SetStatus(codes.Error, e.Outcome)
			}
			span.SetAttributes(attrs...)
			if strings.HasPrefix(e.Outcome, "denied_") {
				c.refusals.Add(ctx, 1, metric.WithAttributes(attribute.String("tapas.outcome", e.Outcome)))
			}
			span.End()
		})
	}
}
