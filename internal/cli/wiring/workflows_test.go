package wiring

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-containerregistry/pkg/registry"

	"github.com/nebari-dev/javo/internal/config"
)

func TestWorkflowBundlesNeedARegistry(t *testing.T) {
	b, err := WorkflowBundles(config.Platform{Workflows: config.WorkflowsCfg{Enabled: true}})
	if err != nil || b != nil {
		t.Fatalf("bundles = %v, %v; want none without a registry, so publishing answers 503", b, err)
	}
}

// A publish goes to the configured registry and namespace with the account
// read from the mounted credentials.
func TestWorkflowBundlesPushWithTheMountedAccount(t *testing.T) {
	reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	var unauthorized int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "robot" || p != "s3cret" {
			unauthorized++
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reg.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	creds := t.TempDir()
	os.WriteFile(filepath.Join(creds, "username"), []byte("robot\n"), 0o400)
	os.WriteFile(filepath.Join(creds, "password"), []byte("s3cret\n"), 0o400)
	p := config.Platform{Workflows: config.WorkflowsCfg{Enabled: true, Registry: config.WorkflowRegistryCfg{
		URL: (&url.URL{Scheme: "http", Host: host, Path: "/tapas"}).String(), Insecure: true, CredentialsDir: creds,
	}}}

	b, err := WorkflowBundles(p)
	if err != nil || b == nil {
		t.Fatalf("bundles = %v, %v", b, err)
	}
	m, err := b.Publish(context.Background(), "alice--report", fstest.MapFS{
		"pixi.toml": {Data: []byte("[workspace]\nname = \"report\"\n")},
		"pixi.lock": {Data: []byte("version: 6\n")},
		"SKILL.md":  {Data: []byte("# Report\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ref := m.Ref
	if ref.Repository != host+"/tapas/alice--report" || !strings.HasPrefix(ref.Digest, "sha256:") || !strings.HasPrefix(ref.Tag, "sha-") {
		t.Fatalf("ref = %+v", ref)
	}
	if unauthorized == 0 {
		t.Fatal("the registry never asked for the account, so the test proves nothing")
	}
}
