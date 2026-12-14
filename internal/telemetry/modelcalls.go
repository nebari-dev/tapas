package telemetry

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const (
	modelCallSpan    = "model.call"
	modelCallCounter = "tapas.ai.model_calls"
)

// ModelCallAttrs names a model call: where it came from, which agent made it
// and which model it asked for. It has no field for a prompt, a reply, a token
// or a key, so none can reach a span or a metric.
type ModelCallAttrs struct {
	// Surface is chat, app, job or platform; Agent is the agent tag. Either
	// may be empty, and an empty one is left off.
	Surface, Agent, Model string
}

// ModelCalls starts a span for each model call and counts them by outcome. It
// uses the tracer and meter providers Start installed; with none installed
// those do nothing, and so does ModelCalls. A nil *ModelCalls records nothing.
type ModelCalls struct {
	tracer trace.Tracer
	calls  metric.Int64Counter
}

// NewModelCalls returns ModelCalls on the global tracer and meter providers.
func NewModelCalls() *ModelCalls {
	c := &ModelCalls{tracer: otel.Tracer(scopeName)}
	// An instrument that cannot be made is a no-op one; the call carries on.
	c.calls, _ = otel.Meter(scopeName).Int64Counter(modelCallCounter,
		metric.WithDescription("Model calls Tapas made, by surface, agent, model and outcome"))
	return c
}

// Start begins the span of a model call. The returned end func finishes it
// with the call's outcome and counts the call; only its first call counts. On
// a nil receiver Start returns ctx and an end func that does nothing.
func (c *ModelCalls) Start(ctx context.Context, a ModelCallAttrs) (context.Context, func(outcome string)) {
	if c == nil || c.tracer == nil {
		return ctx, func(string) {}
	}
	attrs := make([]attribute.KeyValue, 0, 3)
	if a.Surface != "" {
		attrs = append(attrs, attribute.String("tapas.surface", a.Surface))
	}
	if a.Agent != "" {
		attrs = append(attrs, attribute.String("tapas.agent", a.Agent))
	}
	if a.Model != "" {
		attrs = append(attrs, attribute.String("tapas.model", a.Model))
	}
	ctx, span := c.tracer.Start(ctx, modelCallSpan, trace.WithAttributes(attrs...), trace.WithSpanKind(trace.SpanKindClient))
	var once sync.Once
	return ctx, func(outcome string) {
		once.Do(func() {
			outcomeAttr := attribute.String("tapas.outcome", outcome)
			span.SetAttributes(outcomeAttr)
			if outcome != outcomeOK {
				span.SetAttributes(attribute.String("error.type", outcome))
				span.SetStatus(codes.Error, outcome)
			}
			if c.calls != nil {
				c.calls.Add(ctx, 1, metric.WithAttributes(append(attrs, outcomeAttr)...))
			}
			span.End()
		})
	}
}
