package config

import (
	"net/url"
	"strings"

	"github.com/google/uuid"
)

// AnalyticsCfg is where the UI reports page views: an Umami server, such as
// the Nebari analytics pack. Off unless both are set.
type AnalyticsCfg struct {
	// URL is the server's https address, without a path.
	URL string `json:"url,omitempty"`
	// WebsiteID is the id the server gave this install.
	WebsiteID string `json:"websiteID,omitempty"`
}

// On reports whether the UI sends page views.
func (c AnalyticsCfg) On() bool { return c.URL != "" && c.WebsiteID != "" }

// Origin is the server's address without a trailing slash, as a
// Content-Security-Policy takes it; empty when analytics is off.
func (c AnalyticsCfg) Origin() string {
	if !c.On() {
		return ""
	}
	return strings.TrimSuffix(c.URL, "/")
}

func (c AnalyticsCfg) validate(bad func(key, format string, a ...any)) {
	if c.URL == "" && c.WebsiteID == "" {
		return
	}
	// ValidHost also keeps a CSP directive out of the address.
	u, err := url.Parse(c.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || !ValidHost(u.Host) || strings.TrimSuffix(c.URL, "/") != "https://"+u.Host {
		bad("analytics.url", "must be an https address with a plain host name and nothing after it")
	}
	if id, err := uuid.Parse(c.WebsiteID); err != nil || id.String() != c.WebsiteID {
		bad("analytics.websiteID", "%q is not a lowercase UUID", c.WebsiteID)
	}
}
