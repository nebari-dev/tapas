package config

import (
	"strings"
	"testing"
)

const websiteID = "e818221e-c910-52c4-8164-7aa8e911e55d"

func TestAnalyticsIsOffByDefault(t *testing.T) {
	p, err := load(t, localAuth)
	if err != nil {
		t.Fatal(err)
	}
	if p.Analytics.On() || p.Analytics.Origin() != "" {
		t.Fatalf("analytics = %+v", p.Analytics)
	}
}

func TestAnalyticsReadsItsSettings(t *testing.T) {
	for _, address := range []string{"https://analytics.example.com", "https://analytics.example.com/"} {
		p, err := load(t, localAuth+"analytics:\n  url: "+address+"\n  websiteID: "+websiteID+"\n")
		if err != nil {
			t.Fatal(err)
		}
		if !p.Analytics.On() || p.Analytics.Origin() != "https://analytics.example.com" || p.Analytics.WebsiteID != websiteID {
			t.Errorf("%s: analytics = %+v", address, p.Analytics)
		}
	}
}

func TestAnalyticsRejectsBadValues(t *testing.T) {
	id := "\n  websiteID: " + websiteID
	for name, tc := range map[string]struct{ yaml, want string }{
		"over http":                  {"url: http://analytics.example.com" + id, "analytics.url"},
		"with a path":                {"url: https://example.com/umami" + id, "analytics.url"},
		"with a query":               {"url: https://example.com?a=b" + id, "analytics.url"},
		"with a login":               {"url: https://u:p@example.com" + id, "analytics.url"},
		"host with a CSP directive":  {`url: "https://example.com;script-src"` + id, "analytics.url"},
		"no host":                    {"url: https://" + id, "analytics.url"},
		"no website":                 {"url: https://analytics.example.com", "analytics.websiteID"},
		"website not a UUID":         {"url: https://analytics.example.com\n  websiteID: powershift", "analytics.websiteID"},
		"website without an address": {"websiteID: " + websiteID, "analytics.url"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := load(t, localAuth+"analytics:\n  "+tc.yaml+"\n")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one naming %s", err, tc.want)
			}
		})
	}
}
