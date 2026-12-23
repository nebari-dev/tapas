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
	on, off := true, false
	for _, tc := range []struct {
		name   string
		page   *bool // audit.page.enabled; nil is a config without the key
		want   bool  // what the gateway serves
		export bool
		url    string
	}{
		{name: "nothing set", want: true},
		{name: "the page turned off", page: &off},
		{name: "the page turned on", page: &on, want: true},
		{name: "a read URL, export off", want: true, url: route},
		{name: "a read URL, export on", want: true, url: route, export: true},
		{name: "export on, no read URL", page: &off, export: true},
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
			if got.AuditPage != tc.want || got.AuditExport != tc.export || got.AuditService != "org-audit" || got.PublicHost != "kept" {
				t.Errorf("page %v, export %v, service %q, public host %q", got.AuditPage, got.AuditExport, got.AuditService, got.PublicHost)
			}
			if (got.AuditRead != nil) != (tc.url != "") || got.AuditRead != nil && got.AuditRead.BaseURL != tc.url {
				t.Errorf("client %+v, want one of %q", got.AuditRead, tc.url)
			}
		})
	}
}
