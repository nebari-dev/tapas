package wiring

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
	"github.com/nebari-dev/javo/internal/telemetry"
)

// Audit records the switch and builds the export loop only with
// audit.export.enabled. Off (a default install), there is no exporter and
// no sender, the receiver gets nothing, no switch row is written, and an
// event still waits on its row. On, the exporter has the replica's host
// name as its lease holder and the batch, refusal and lease values the
// spec names (a zero value of any of them fails quietly), and it posts to
// audit.export.url. An empty holder is refused with export on, before the
// switch is recorded: AuditExport.Lease gives the lease to every empty
// holder at once.
func TestAudit(t *testing.T) {
	hostFailed := errors.New("no host name")
	for _, tc := range []struct {
		name       string
		on         bool
		host       string
		hostErr    error
		err        string // what a refusal names
		wantSwitch []string
	}{
		{name: "export off", on: false, host: "javo-gateway-7d9f-abcde"},
		{name: "export off with no host name", on: false, hostErr: hostFailed},
		{name: "export on", on: true, host: "javo-gateway-7d9f-abcde", wantSwitch: []string{"audit.export.enabled"}},
		{name: "export on with an empty host name", on: true, host: "", err: "host name"},
		{name: "export on when the host name cannot be read", on: true, hostErr: hostFailed, err: "host name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			stubHostname(t, tc.host, tc.hostErr)
			var got atomic.Int64
			receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				got.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(receiver.Close)
			db := storetest.New(t)
			if err := db.Audit().Append(ctx, store.AuditEvent{Actor: "alice", Via: "session", Action: "app.create", ObjectKind: "app", ObjectID: "a1", Allowed: true}); err != nil {
				t.Fatal(err)
			}
			var p config.Platform
			p.Audit.Export = config.AuditExportCfg{Enabled: tc.on, URL: receiver.URL + "/v1/logs"}

			parts, err := Audit(ctx, p, db)

			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) || !strings.Contains(err.Error(), "audit.export.enabled") {
					t.Fatalf("err = %v, want a refusal naming %q and audit.export.enabled", err, tc.err)
				}
				if tc.hostErr != nil && !errors.Is(err, tc.hostErr) {
					t.Errorf("err = %v, want it to wrap %v", err, tc.hostErr)
				}
				if parts.Exporter != nil {
					t.Errorf("a refused start built an exporter")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if got := switchRows(t, db); !slices.Equal(got, tc.wantSwitch) {
				t.Errorf("switch rows = %v, want %v", got, tc.wantSwitch)
			}
			if !tc.on || tc.err != "" {
				if parts.Exporter != nil {
					t.Fatalf("export off built an exporter: %+v", parts.Exporter)
				}
				if n := got.Load(); n != 0 {
					t.Fatalf("the receiver got %d requests with export off", n)
				}
				st, err := db.AuditExport().Stats(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if st.Rows != 1 {
					t.Errorf("waiting rows = %d, want the event to wait (Q62)", st.Rows)
				}
				return
			}
			x := parts.Exporter
			if x == nil {
				t.Fatal("export on built no exporter")
			}
			if x.Holder != tc.host || x.Batch != 200 || x.MaxRefused != 3 || x.LeaseFor != 60*time.Second {
				t.Errorf("exporter holder %q, batch %d, maxRefused %d, leaseFor %s; want %q, 200, 3, 1m0s", x.Holder, x.Batch, x.MaxRefused, x.LeaseFor, tc.host)
			}
			if _, ok := x.Send.(*telemetry.AuditSender); !ok {
				t.Errorf("Send is %T, want *telemetry.AuditSender", x.Send)
			}
			if m, ok := x.Meter.(*telemetry.AuditExport); !ok || m == nil {
				t.Errorf("Meter is %T, want a *telemetry.AuditExport", x.Meter)
			}
			if _, ok := x.Rows.(*store.AuditExport); !ok {
				t.Errorf("Rows is %T, want *store.AuditExport", x.Rows)
			}
			sent, err := x.Flush(ctx)
			if err != nil {
				t.Fatal(err)
			}
			// The event and the switch row itself are both sent.
			if sent != 2 || got.Load() != 1 {
				t.Errorf("one flush sent %d rows in %d requests, want 2 in 1", sent, got.Load())
			}
		})
	}
}

// A restart with the same value writes no second switch row, and turning
// export off afterwards writes the off row, with no exporter.
func TestAuditSwitchFollowsTheConfigAcrossRestarts(t *testing.T) {
	ctx := context.Background()
	stubHostname(t, "javo-gateway-0", nil)
	db := storetest.New(t)
	for _, step := range []struct {
		on   bool
		want []string
	}{
		{true, []string{"audit.export.enabled"}},
		{true, []string{"audit.export.enabled"}},
		{false, []string{"audit.export.disabled", "audit.export.enabled"}},
		{false, []string{"audit.export.disabled", "audit.export.enabled"}},
	} {
		var p config.Platform
		p.Audit.Export = config.AuditExportCfg{Enabled: step.on, URL: "http://127.0.0.1:1/v1/logs"}
		parts, err := Audit(ctx, p, db)
		if err != nil {
			t.Fatal(err)
		}
		if (parts.Exporter != nil) != step.on {
			t.Fatalf("on %v: exporter %v", step.on, parts.Exporter)
		}
		if got := switchRows(t, db); !slices.Equal(got, step.want) {
			t.Fatalf("on %v: switch rows %v, want %v", step.on, got, step.want)
		}
	}
}

// stubHostname makes the replica's host name name, or err, for one test.
func stubHostname(t *testing.T, name string, err error) {
	t.Helper()
	before := hostname
	hostname = func() (string, error) { return name, err }
	t.Cleanup(func() { hostname = before })
}

// switchRows is the actions of the switch's audit rows, newest first.
func switchRows(t *testing.T, db *store.Store) []string {
	t.Helper()
	events, err := db.Audit().Page(context.Background(), store.AuditFilter{ObjectKind: "settings"}, store.AuditCursor{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range events {
		if e.ObjectName == "audit.export" {
			got = append(got, e.Action)
		}
	}
	return got
}

// Audit builds the client of the audit route only with audit.read.url,
// whether export is on or off, with the window and budget the spec names (a
// zero value of either fails every read), and passes on the service whose
// token the route takes.
func TestAuditRead(t *testing.T) {
	const route = "https://audit.example.com"
	for _, tc := range []struct {
		name   string
		export bool
		url    string
	}{
		{name: "no route"},
		{name: "no route, export on", export: true},
		{name: "a route", url: route},
		{name: "a route, export on", export: true, url: route},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubHostname(t, "javo-gateway-0", nil)
			var p config.Platform
			p.Audit.Export = config.AuditExportCfg{Enabled: tc.export, URL: "http://127.0.0.1:1/v1/logs"}
			p.Audit.Read.URL, p.Audit.Read.Service = tc.url, "org-audit"

			parts, err := Audit(context.Background(), p, storetest.New(t))
			if err != nil {
				t.Fatal(err)
			}

			if (parts.Exporter != nil) != tc.export {
				t.Errorf("exporter %v, want one: %v", parts.Exporter, tc.export)
			}
			if parts.Service != "org-audit" {
				t.Errorf("service %q, want org-audit", parts.Service)
			}
			if tc.url == "" {
				if parts.Read != nil {
					t.Fatalf("no audit.read.url built a client: %+v", parts.Read)
				}
				return
			}
			if parts.Read == nil {
				t.Fatal("audit.read.url built no client")
			}
			if c := parts.Read; c.BaseURL != tc.url || c.Window != 30*24*time.Hour || c.Budget != 10*time.Second {
				t.Errorf("client url %q, window %s, budget %s; want %q, 720h0m0s, 10s", c.BaseURL, c.Window, c.Budget, tc.url)
			}
		})
	}
}
