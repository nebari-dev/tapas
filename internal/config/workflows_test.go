package config

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowsRegistryReadsTheAddress(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\nworkflows:\n  enabled: true\n  registry:\n    url: https://registry.example.com:5000/tapas/workflows/\n")
	if err != nil {
		t.Fatal(err)
	}
	a, err := p.Workflows.Registry.Access()
	if err != nil {
		t.Fatal(err)
	}
	if want := (RegistryAccess{Host: "registry.example.com:5000", Namespace: "tapas/workflows"}); a != want {
		t.Fatalf("access = %+v, want %+v", a, want)
	}
}

// registryAt is a registry config whose account is mounted in creds.
func registryAt(t *testing.T, creds string) WorkflowRegistryCfg {
	t.Helper()
	p, err := load(t, "auth:\n  local:\n    enabled: true\nworkflows:\n  enabled: true\n  registry:\n    url: https://registry.example.com:5000/tapas\n    credentialsDir: "+creds+"\n")
	if err != nil {
		t.Fatal(err)
	}
	return p.Workflows.Registry
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The account is read each time it is used, so a Secret refreshed from
// outside Tapas (a token that expires) works without a restart.
func TestWorkflowsRegistryAccountIsReadAtEachUse(t *testing.T) {
	creds := t.TempDir()
	write(t, creds, "username", "robot\n")
	write(t, creds, "password", "first\n")
	r := registryAt(t, creds)
	if u, pw, err := r.Credentials(); err != nil || u != "robot" || pw != "first" {
		t.Fatalf("credentials = %q, %q, %v", u, pw, err)
	}
	write(t, creds, "password", "second\n")
	if u, pw, err := r.Credentials(); err != nil || u != "robot" || pw != "second" {
		t.Fatalf("after the Secret changed: credentials = %q, %q, %v", u, pw, err)
	}
}

func TestWorkflowsRegistryWithoutAnAccountIsAnonymous(t *testing.T) {
	if u, pw, err := registryAt(t, t.TempDir()).Credentials(); err != nil || u != "" || pw != "" {
		t.Fatalf("credentials = %q, %q, %v; want anonymous", u, pw, err)
	}
	creds := t.TempDir()
	write(t, creds, "username", "robot\n")
	if _, _, err := registryAt(t, creds).Credentials(); err == nil {
		t.Fatal("a user name without a password was taken")
	}
}

func basicAuth(user, pass string) string {
	return base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
}

// A Secret of type kubernetes.io/dockerconfigjson works too: the entry for
// the configured host, by auth or by username and password.
func TestWorkflowsRegistryTakesTheDockerConfigEntryForItsHost(t *testing.T) {
	cases := map[string]string{
		"auth":              `{"auths":{"other.example.com":{"auth":"` + basicAuth("someone", "else") + `"},"registry.example.com:5000":{"auth":"` + basicAuth("robot", "s3cret") + `"}}}`,
		"username":          `{"auths":{"registry.example.com:5000":{"username":"robot","password":"s3cret"}}}`,
		"url form":          `{"auths":{"https://registry.example.com:5000/v1/":{"auth":"` + basicAuth("robot", "s3cret") + `"}}}`,
		"colon in password": `{"auths":{"registry.example.com:5000":{"auth":"` + basicAuth("robot", "s3:cret") + `"}}}`,
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			creds := t.TempDir()
			write(t, creds, ".dockerconfigjson", cfg)
			u, pw, err := registryAt(t, creds).Credentials()
			want := "s3cret"
			if name == "colon in password" {
				want = "s3:cret"
			}
			if err != nil || u != "robot" || pw != want {
				t.Fatalf("credentials = %q, %q, %v", u, pw, err)
			}
		})
	}
}

func TestWorkflowsRegistryRefusesADockerConfigItCannotUse(t *testing.T) {
	cases := map[string]string{
		"no entry for the host": `{"auths":{"registry.example.com":{"auth":"` + basicAuth("robot", "s3cret") + `"}}}`,
		"not json":              `{"auths":`,
		"auth not base64":       `{"auths":{"registry.example.com:5000":{"auth":"%%%"}}}`,
		"auth without a colon":  `{"auths":{"registry.example.com:5000":{"auth":"` + base64.StdEncoding.EncodeToString([]byte("robot")) + `"}}}`,
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			creds := t.TempDir()
			write(t, creds, ".dockerconfigjson", cfg)
			_, _, err := registryAt(t, creds).Credentials()
			if err == nil {
				t.Fatal("credentials read")
			}
			if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), basicAuth("robot", "s3cret")) {
				t.Fatalf("the error repeats the secret: %v", err)
			}
		})
	}
}

func TestWorkflowsRegistryCanBeLeftOut(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\nworkflows:\n  enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Workflows.Registry.Set() {
		t.Fatalf("registry = %+v, want none", p.Workflows.Registry)
	}
}

func TestWorkflowsRegistryRefusesABadAddress(t *testing.T) {
	for _, u := range []string{
		"registry.example.com/tapas",                  // no scheme: http or https must be said
		"ftp://registry.example.com",                  // not http
		"https://robot:s3cret@registry.example.com",   // credentials belong in the Secret
		"https:///tapas",                              // no host
		"https://registry.example.com/tapas?x=1",      // a query means nothing to a registry
		"https://registry.example.com/Tapas",          // OCI repository names are lower case
		"https://registry.example.com/tapas/../other", // not a clean namespace
		"http://registry.example.com/tapas",           // plain http without insecure: true
	} {
		_, err := load(t, "auth:\n  local:\n    enabled: true\nworkflows:\n  registry:\n    url: "+u+"\n")
		if err == nil || !strings.Contains(err.Error(), "workflows.registry.url") {
			t.Errorf("url %q: err = %v, want it to name workflows.registry.url", u, err)
		}
	}
}

// Starting workflows from events is off unless turned on, needs workflows
// on, and limits each copy to a number of runs an hour.
func TestWorkflowEventsAreOffByDefaultAndBounded(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\nworkflows:\n  enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Workflows.Events.Enabled || p.Workflows.Events.RunsPerHour != DefaultEventRunsPerHour {
		t.Fatalf("events = %+v, want off with the default limit", p.Workflows.Events)
	}
	on, err := load(t, "auth:\n  local:\n    enabled: true\nworkflows:\n  enabled: true\n  events:\n    enabled: true\n    runsPerHour: 5\n")
	if err != nil || !on.Workflows.Events.Enabled || on.Workflows.Events.RunsPerHour != 5 {
		t.Fatalf("events = %+v, %v", on.Workflows.Events, err)
	}
	for _, doc := range []string{
		"workflows:\n  events:\n    enabled: true\n",
		"workflows:\n  enabled: true\n  events:\n    enabled: true\n    runsPerHour: 100000\n",
		"workflows:\n  enabled: true\n  events:\n    enabled: true\n    runsPerHour: -1\n",
	} {
		if _, err := load(t, "auth:\n  local:\n    enabled: true\n"+doc); err == nil {
			t.Errorf("took %q", doc)
		}
	}
}
