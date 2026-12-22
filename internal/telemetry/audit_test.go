package telemetry_test

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/nebari-dev/javo/internal/audit"
	"github.com/nebari-dev/javo/internal/telemetry"
)

// The meter is the exporter's.
var _ audit.Meter = (*telemetry.AuditExport)(nil)

// point is one data point: its value and its attributes as key to value.
type point struct {
	value float64
	attrs map[string]string
}

// collect answers every data point of the audit metrics by metric name.
func collect(t *testing.T, reader interface {
	Collect(context.Context, *metricdata.ResourceMetrics) error
}) map[string][]point {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string][]point{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch d := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, p := range d.DataPoints {
					out[m.Name] = append(out[m.Name], point{float64(p.Value), attrMap(p.Attributes.ToSlice())})
				}
			case metricdata.Gauge[int64]:
				for _, p := range d.DataPoints {
					out[m.Name] = append(out[m.Name], point{float64(p.Value), attrMap(p.Attributes.ToSlice())})
				}
			case metricdata.Gauge[float64]:
				for _, p := range d.DataPoints {
					out[m.Name] = append(out[m.Name], point{p.Value, attrMap(p.Attributes.ToSlice())})
				}
			default:
				t.Errorf("metric %s is %T", m.Name, m.Data)
			}
		}
	}
	return out
}

func attrMap(kvs []attribute.KeyValue) map[string]string {
	if len(kvs) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, kv := range kvs {
		out[string(kv.Key)] = kv.Value.Emit()
	}
	return out
}

func sameAttrs(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestAuditExportMetrics(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC)
	type want struct {
		name  string
		value float64
		attrs map[string]string
	}
	tests := []struct {
		name   string
		record func(m *telemetry.AuditExport)
		want   []want
	}{
		{
			name: "waiting rows",
			record: func(m *telemetry.AuditExport) {
				m.Waiting(context.Background(), audit.Stats{Rows: 5, Oldest: now.Add(-90 * time.Second), SetAside: 2, Refused: 1}, now)
			},
			want: []want{
				{"tapas.audit.export.pending", 5, nil},
				{"tapas.audit.export.oldest_age", 90, nil},
				{"tapas.audit.export.set_aside", 2, nil},
			},
		},
		{
			name: "nothing waiting",
			record: func(m *telemetry.AuditExport) {
				m.Waiting(context.Background(), audit.Stats{}, now)
			},
			want: []want{
				{"tapas.audit.export.pending", 0, nil},
				{"tapas.audit.export.oldest_age", 0, nil},
				{"tapas.audit.export.set_aside", 0, nil},
			},
		},
		{
			name: "the last report is the one kept",
			record: func(m *telemetry.AuditExport) {
				m.Waiting(context.Background(), audit.Stats{Rows: 9, Oldest: now.Add(-time.Hour), SetAside: 4}, now)
				m.Waiting(context.Background(), audit.Stats{Rows: 1, Oldest: now.Add(-1500 * time.Millisecond)}, now)
			},
			want: []want{
				{"tapas.audit.export.pending", 1, nil},
				{"tapas.audit.export.oldest_age", 1.5, nil},
				{"tapas.audit.export.set_aside", 0, nil},
			},
		},
		{
			name: "failed sends",
			record: func(m *telemetry.AuditExport) {
				for range 3 {
					m.Failed(context.Background())
				}
			},
			want: []want{{"tapas.audit.export.failures", 3, nil}},
		},
		{
			name: "read refusals by outcome",
			record: func(m *telemetry.AuditExport) {
				for _, o := range []string{"forbidden", "sign_in_again", "timeout", "unavailable", "forbidden"} {
					m.ReadRefused(context.Background(), o)
				}
			},
			want: []want{
				{"tapas.audit.read.refusals", 2, map[string]string{"tapas.outcome": "forbidden"}},
				{"tapas.audit.read.refusals", 1, map[string]string{"tapas.outcome": "sign_in_again"}},
				{"tapas.audit.read.refusals", 1, map[string]string{"tapas.outcome": "timeout"}},
				{"tapas.audit.read.refusals", 1, map[string]string{"tapas.outcome": "unavailable"}},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, reader := installProviders(t)
			m := telemetry.NewAuditExport()
			tc.record(m)
			got := collect(t, reader)
			n := 0
			for _, ps := range got {
				n += len(ps)
			}
			if n != len(tc.want) {
				t.Errorf("got %d data points %v, want %d", n, got, len(tc.want))
			}
			for _, w := range tc.want {
				found := false
				for _, p := range got[w.name] {
					if p.value == w.value && sameAttrs(p.attrs, w.attrs) {
						found = true
					}
				}
				if !found {
					t.Errorf("no %s of %v with attributes %v; got %v", w.name, w.value, w.attrs, got[w.name])
				}
			}
		})
	}
}

func TestNilAuditExportRecordsNothing(t *testing.T) {
	_, reader := installProviders(t)
	var m *telemetry.AuditExport
	m.Waiting(context.Background(), audit.Stats{Rows: 1, Oldest: time.Now()}, time.Now())
	m.Failed(context.Background())
	m.ReadRefused(context.Background(), "forbidden")
	if got := collect(t, reader); len(got) != 0 {
		t.Errorf("a nil AuditExport recorded %v", got)
	}
}

// With no meter provider installed, every method runs without a panic and
// without an error: the instruments are the global no-op ones.
func TestAuditExportWithNoMeterProviderDoesNothing(t *testing.T) {
	m := telemetry.NewAuditExport() // the global provider is the no-op one
	m.Waiting(context.Background(), audit.Stats{Rows: 1, Oldest: time.Now()}, time.Now())
	m.Failed(context.Background())
	m.ReadRefused(context.Background(), "forbidden")
}
