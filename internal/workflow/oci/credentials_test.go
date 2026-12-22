package oci_test

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"

	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// rotating is a registry behind basic auth whose password an outside job
// changes, as with tokens that expire.
type rotating struct {
	mu       sync.Mutex
	password string
	next     http.Handler
}

func (r *rotating) set(pw string) { r.mu.Lock(); r.password = pw; r.mu.Unlock() }

func (r *rotating) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	want := r.password
	r.mu.Unlock()
	if u, p, ok := req.BasicAuth(); !ok || u != "robot" || p != want {
		w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	r.next.ServeHTTP(w, req)
}

// The account is asked for when it is used, so one client keeps working
// after the password changed outside Tapas.
func TestTheAccountIsAskedForAtEachUse(t *testing.T) {
	reg := &rotating{password: "first", next: registry.New(registry.Logger(log.New(io.Discard, "", 0)))}
	srv := httptest.NewServer(reg)
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	var mu sync.Mutex
	current := "first"
	c := oci.New(oci.Registry{Host: host, PlainHTTP: true, Credentials: func(context.Context) (string, string, error) {
		mu.Lock()
		defer mu.Unlock()
		return "robot", current, nil
	}}, oci.DefaultLimits)

	files := workflowFolder()
	first, err := c.Publish(context.Background(), "report", folder(t, writeTree(t, files)).FS())
	if err != nil {
		t.Fatalf("publish with the first password: %v", err)
	}

	reg.set("second")
	mu.Lock()
	current = "second"
	mu.Unlock()
	files["SKILL.md"] = "# Weekly report, v2\n"
	if _, err := c.Publish(context.Background(), "report", folder(t, writeTree(t, files)).FS()); err != nil {
		t.Fatalf("publish after the password changed: %v", err)
	}
	if _, err := c.Inspect(context.Background(), first.Ref); err != nil {
		t.Fatalf("pull after the password changed: %v", err)
	}
}
