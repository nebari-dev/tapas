package config

import "testing"

// The web UI frames apps only when its own host is outside the apps' domain.
func TestUIInAppsDomainIsTrueOnlyForTheDomainAndHostsInsideIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		ui, apps string
		want     bool
	}{
		"a host beside the domain":           {"hub.example.org", "apps.example.org", false},
		"a host that only ends the same way": {"myapps.example.org", "apps.example.org", false},
		"the domain itself":                  {"apps.example.org", "apps.example.org", true},
		"a host inside the domain":           {"hub.apps.example.org", "apps.example.org", true},
		"another case":                       {"Hub.Apps.Example.org", "apps.example.ORG", true},
		"no apps domain":                     {"hub.example.org", "", false},
		"no UI host":                         {"", "apps.example.org", false},
	} {
		if got := (URLs{Mode: "subdomain", UIHost: tc.ui, AppsDomain: tc.apps}).UIInAppsDomain(); got != tc.want {
			t.Errorf("%s: UIInAppsDomain(%q, %q) = %v, want %v", name, tc.ui, tc.apps, got, tc.want)
		}
	}
}
