package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowsRegistryReadsTheAddressAndTheMountedCredentials(t *testing.T) {
	creds := t.TempDir()
	os.WriteFile(filepath.Join(creds, "username"), []byte("robot\n"), 0o400)
	os.WriteFile(filepath.Join(creds, "password"), []byte("s3cret\n"), 0o400)
	p, err := load(t, "auth:\n  local:\n    enabled: true\nworkflows:\n  enabled: true\n  registry:\n    url: https://registry.example.com:5000/tapas/workflows/\n    credentialsDir: "+creds+"\n")
	if err != nil {
		t.Fatal(err)
	}
	a, err := p.Workflows.Registry.Access()
	if err != nil {
		t.Fatal(err)
	}
	want := RegistryAccess{Host: "registry.example.com:5000", Namespace: "tapas/workflows", Username: "robot", Password: "s3cret"}
	if a != want {
		t.Fatalf("access = %+v, want %+v", a, want)
	}
}

func TestWorkflowsRegistryWithoutCredentialsIsAnonymous(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\nworkflows:\n  enabled: true\n  registry:\n    url: http://registry.registry.svc:5000\n    insecure: true\n    credentialsDir: "+t.TempDir()+"\n")
	if err != nil {
		t.Fatal(err)
	}
	a, err := p.Workflows.Registry.Access()
	if err != nil {
		t.Fatal(err)
	}
	if a != (RegistryAccess{Host: "registry.registry.svc:5000", PlainHTTP: true}) {
		t.Fatalf("access = %+v", a)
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
