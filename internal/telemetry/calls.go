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

// CallAttrs names a connector call: who made it and which tool it is for.
// It has no field for an argument, a result, a token or anything a connector
// said, so none can reach a span or a metric.
type CallAttrs struct {
	// JobName, JobID and RunID are set for a job's call and empty for an
	// interactive one.
	JobName, JobID, RunID string
	Connector, Tool, Mode string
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

// Start begins the span of a call. The returned end func finishes it with the
// call's outcome and the effect of the policy check ("" when none was asked),
// and counts a refusal: a deny, a require_approval, or an outcome starting
// "denied_". Only the first call of end counts.
func (c *Calls) Start(ctx context.Context, a CallAttrs) (context.Context, func(outcome, effect string)) {
	attrs := make([]attribute.KeyValue, 0, 9)
	if a.JobName != "" {
		attrs = append(attrs, attribute.String("tapas.job.name", a.JobName))
	}
	if a.JobID != "" {
		attrs = append(attrs, attribute.String("tapas.job.id", a.JobID))
	}
	if a.RunID != "" {
		attrs = append(attrs, attribute.String("tapas.run.id", a.RunID))
	}
	attrs = append(attrs,
		attribute.String("tapas.connector", a.Connector),
		attribute.String("tapas.tool", a.Tool),
		attribute.String("tapas.tool.mode", a.Mode),
	)
	ctx, span := c.tracer.Start(ctx, callSpan, trace.WithAttributes(attrs...), trace.WithSpanKind(trace.SpanKindClient))
	var once sync.Once
	return ctx, func(outcome, effect string) {
		once.Do(func() {
			span.SetAttributes(attribute.String("tapas.outcome", outcome))
			if effect != "" {
				span.SetAttributes(attribute.String("tapas.policy.effect", effect))
			}
			if outcome != outcomeOK {
				span.SetAttributes(attribute.String("error.type", outcome))
				span.SetStatus(codes.Error, outcome)
			}
			if effect == "deny" || effect == "require_approval" || strings.HasPrefix(outcome, "denied_") {
				c.refusals.Add(ctx, 1, metric.WithAttributes(attribute.String("tapas.outcome", outcome)))
			}
			span.End()
		})
	}
}
