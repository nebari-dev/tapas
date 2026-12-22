package telemetry

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/nebari-dev/javo/internal/audit"
)

const (
	auditPending      = "tapas.audit.export.pending"
	auditOldestAge    = "tapas.audit.export.oldest_age"
	auditFailures     = "tapas.audit.export.failures"
	auditSetAside     = "tapas.audit.export.set_aside"
	auditReadRefusals = "tapas.audit.read.refusals"
)

// AuditExport is the health of the audit export and of audit reads: how
// many rows wait and for how long, how many are set aside, the failed
// sends, and the reads the audit route or the broker refused. Only the
// read refusals carry an attribute, their outcome. A nil *AuditExport
// records nothing.
type AuditExport struct {
	pending, setAside metric.Int64Gauge
	oldestAge         metric.Float64Gauge
	failures          metric.Int64Counter
	readRefusals      metric.Int64Counter
}

// NewAuditExport returns AuditExport on the global meter provider; with
// none installed it does nothing.
func NewAuditExport() *AuditExport {
	m := otel.Meter(scopeName)
	a := &AuditExport{}
	// An instrument that cannot be made is a no-op one; export carries on.
	a.pending, _ = m.Int64Gauge(auditPending,
		metric.WithDescription("Audit events waiting to be sent to the audit log"))
	a.oldestAge, _ = m.Float64Gauge(auditOldestAge, metric.WithUnit("s"),
		metric.WithDescription("Age of the oldest audit event waiting to be sent"))
	a.setAside, _ = m.Int64Gauge(auditSetAside,
		metric.WithDescription("Audit events set aside, waiting for an operator"))
	a.failures, _ = m.Int64Counter(auditFailures,
		metric.WithDescription("Sends of audit events that failed, a halted export included"))
	a.readRefusals, _ = m.Int64Counter(auditReadRefusals,
		metric.WithDescription("Reads of the audit log the audit route or the broker refused, by outcome"))
	return a
}

// Waiting reports how the export stands at now: the rows waiting, the age
// of the oldest in seconds (0 with none), and the rows set aside.
func (a *AuditExport) Waiting(ctx context.Context, s audit.Stats, now time.Time) {
	if a == nil {
		return
	}
	age := 0.0
	if s.Rows > 0 && !s.Oldest.IsZero() {
		// Another replica's clock may be ahead: an age is never below 0.
		age = max(now.Sub(s.Oldest).Seconds(), 0)
	}
	if a.pending != nil {
		a.pending.Record(ctx, s.Rows)
	}
	if a.oldestAge != nil {
		a.oldestAge.Record(ctx, age)
	}
	if a.setAside != nil {
		a.setAside.Record(ctx, s.SetAside)
	}
}

// Failed counts one failed send.
func (a *AuditExport) Failed(ctx context.Context) {
	if a == nil || a.failures == nil {
		return
	}
	a.failures.Add(ctx, 1)
}

// ReadRefused counts one read refused, by outcome: forbidden,
// sign_in_again, timeout or unavailable.
func (a *AuditExport) ReadRefused(ctx context.Context, outcome string) {
	if a == nil || a.readRefusals == nil {
		return
	}
	a.readRefusals.Add(ctx, 1, metric.WithAttributes(attribute.String("tapas.outcome", outcome)))
}
