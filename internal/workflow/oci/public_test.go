package oci_test

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/httpx"
	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// Files reads a bundle's files into memory, each checked against its
// digest, for an import to validate and push again.
func TestFilesReadsABundle(t *testing.T) {
	t.Parallel()
	host := startRegistry(t)
	c := oci.New(oci.Registry{Host: host, Namespace: "flows", PlainHTTP: true}, oci.DefaultLimits)
	src := writeTree(t, map[string]string{"pixi.toml": "[workspace]\n", "pixi.lock": "version: 6\n", "SKILL.md": "skill\n", "lib/run.py": "print(1)\n"})
	m, err := c.Publish(context.Background(), "report", folder(t, src).FS())
	if err != nil {
		t.Fatal(err)
	}
	got, files, err := c.Files(context.Background(), m.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if got.Ref.Digest != m.Ref.Digest || len(got.Files) != 4 {
		t.Fatalf("manifest %+v", got)
	}
	if b, err := fs.ReadFile(files, "lib/run.py"); err != nil || string(b) != "print(1)\n" {
		t.Fatalf("lib/run.py %q, %v", b, err)
	}
}

// A public client reads from any registry, but over https only and never
// from a loopback, private or metadata address unless an admin listed the
// host; it sends no account.
func TestPublicClientRefusesInternalAddresses(t *testing.T) {
	t.Parallel()
	host := startRegistry(t) // plain http on 127.0.0.1
	digest := "sha256:" + strings.Repeat("a", 64)
	ref, err := oci.ParseRef(host + "/flows/report@" + digest)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := oci.NewPublic(nil, oci.DefaultLimits).Files(context.Background(), ref); !errors.Is(err, httpx.ErrBlockedAddress) {
		t.Errorf("unlisted: %v", err)
	}
	// Listed, the address is dialled, over https only: the test registry,
	// which speaks plain http, then fails the request.
	hostname, _, _ := strings.Cut(host, ":")
	if _, _, err := oci.NewPublic([]string{hostname}, oci.DefaultLimits).Files(context.Background(), ref); err == nil || errors.Is(err, httpx.ErrBlockedAddress) || !strings.Contains(err.Error(), "https://") {
		t.Errorf("listed: %v", err)
	}
	if _, err := oci.NewPublic(nil, oci.DefaultLimits).Publish(context.Background(), host+"/flows/report", nil); !errors.Is(err, oci.ErrOtherRegistry) {
		t.Errorf("publish: %v", err)
	}
	if _, err := oci.ParseRef(host + "/flows/report:latest"); !errors.Is(err, oci.ErrInvalid) {
		t.Errorf("a tag: %v", err)
	}
}
