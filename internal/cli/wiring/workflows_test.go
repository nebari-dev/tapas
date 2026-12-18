package wiring

import (
	"context"
	"encoding/base64"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
// mounted from a Secret, read when it is used: the gateway starts before
// the Secret holds it, and a password refreshed from outside Tapas works
// without a restart.
func TestWorkflowBundlesPushWithTheMountedAccountAsItIsNow(t *testing.T) {
	reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	var mu sync.Mutex
	password := "first"
	var unauthorized int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		want := password
		mu.Unlock()
		if u, p, ok := r.BasicAuth(); !ok || u != "robot" || p != want {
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
	p := config.Platform{Workflows: config.WorkflowsCfg{Enabled: true, Registry: config.WorkflowRegistryCfg{
		URL: (&url.URL{Scheme: "http", Host: host, Path: "/tapas"}).String(), Insecure: true, CredentialsDir: creds,
	}}}

	b, err := WorkflowBundles(p)
	if err != nil || b == nil {
		t.Fatalf("bundles before the Secret is filled = %v, %v", b, err)
	}
	// A kubernetes.io/dockerconfigjson Secret, as a token refresher writes it.
	dockerConfig := func(pw string) {
		auth := base64.StdEncoding.EncodeToString([]byte("robot:" + pw))
		body := `{"auths":{"` + host + `":{"auth":"` + auth + `"}}}`
		if err := os.WriteFile(filepath.Join(creds, ".dockerconfigjson"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	folder := func(skill string) fstest.MapFS {
		return fstest.MapFS{
			"pixi.toml": {Data: []byte("[workspace]\nname = \"report\"\n")},
			"pixi.lock": {Data: []byte("version: 6\n")},
			"SKILL.md":  {Data: []byte(skill)},
		}
	}

	dockerConfig("first")
	m, err := b.Publish(context.Background(), "alice--report", folder("# Report\n"))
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

	mu.Lock()
	password = "second"
	mu.Unlock()
	dockerConfig("second")
	if _, err := b.Publish(context.Background(), "alice--report", folder("# Report, v2\n")); err != nil {
		t.Fatalf("publish after the Secret was refreshed: %v", err)
	}
}
