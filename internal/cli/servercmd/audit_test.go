package servercmd

import (
	"context"
	"testing"

	"github.com/nebari-dev/javo/internal/cli/wiring"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// The audit section reaches the gateway's config, and nothing else in the
// config is changed.
func TestWithAudit(t *testing.T) {
	t.Parallel()
	const route = "https://audit.example.com"
	for _, tc := range []struct {
		name         string
		page, export bool
		url          string
	}{
		{name: "all off"},
		{name: "the page only", page: true},
		{name: "a read URL, export off", page: true, url: route},
		{name: "a read URL, export on", page: true, url: route, export: true},
		{name: "export on, no read URL", export: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var p config.Platform
			p.Audit.Page.Enabled = tc.page
			p.Audit.Export.Enabled, p.Audit.Export.URL = tc.export, "http://collector.example.com/v1/logs"
			p.Audit.Read.URL, p.Audit.Read.Service = tc.url, "org-audit"
			parts, err := wiring.Audit(context.Background(), p, storetest.New(t))
			if err != nil {
				t.Fatal(err)
			}
			got := withAudit(gateway.Config{PublicHost: "kept"}, p.Audit, parts)
			if got.AuditPage != tc.page || got.AuditExport != tc.export || got.AuditService != "org-audit" || got.PublicHost != "kept" {
				t.Errorf("page %v, export %v, service %q, public host %q", got.AuditPage, got.AuditExport, got.AuditService, got.PublicHost)
			}
			if (got.AuditRead != nil) != (tc.url != "") || got.AuditRead != nil && got.AuditRead.BaseURL != tc.url {
				t.Errorf("client %+v, want one of %q", got.AuditRead, tc.url)
			}
		})
	}
}
