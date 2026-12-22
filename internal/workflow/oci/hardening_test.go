package oci_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// Archive writes nothing until every file is checked, so no caller (and
// no half-unpacked folder) ever holds bytes the registry swapped in.
func TestArchiveWritesNothingUntilEveryFileIsVerified(t *testing.T) {
	f, host := startFake(t)
	ref := f.serve(t, host, oci.MediaTypeConfig, append(core(),
		honest("a.sh", oci.MediaTypeAsset, strings.Repeat("echo ok\n", 1000)),
		layer{mediaType: oci.MediaTypeAsset, title: "z.sh", claimed: "echo hi\n", served: "rm -rf /", size: -1}))
	c := oci.New(oci.Registry{Host: host, PlainHTTP: true}, oci.DefaultLimits)

	var buf bytes.Buffer
	if _, err := c.Archive(context.Background(), ref, &buf); !errors.Is(err, oci.ErrDigest) {
		t.Fatalf("err = %v, want ErrDigest", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("Archive wrote %d bytes before it found the swapped file", buf.Len())
	}
}

// A registry that stops sending mid-file does not hold the caller past the
// client's deadline.
func TestPullGivesUpOnAStalledRegistry(t *testing.T) {
	f, host := startFake(t)
	ref := f.serve(t, host, oci.MediaTypeConfig, append(core(), honest("big", oci.MediaTypeAsset, strings.Repeat("x", 1<<16))))
	f.stall = true
	c := oci.New(oci.Registry{Host: host, PlainHTTP: true}, oci.DefaultLimits)
	c.SetTimeout(500 * time.Millisecond)

	start := time.Now()
	_, err := c.Archive(context.Background(), ref, &bytes.Buffer{})
	if err == nil {
		t.Fatal("archive of a stalled blob succeeded")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("archive returned after %s", d)
	}
}

// A registry may redirect a blob to its storage, but never to a private
// address other than its own: the gateway would fetch it for the registry.
func TestPullFollowsNoRedirectToAnotherPrivateHost(t *testing.T) {
	var hits atomic.Int32
	inside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	t.Cleanup(inside.Close)
	u, _ := url.Parse(inside.URL)
	f, host := startFake(t)
	ref := f.serve(t, host, oci.MediaTypeConfig, core())
	// The registry is 127.0.0.1; localhost is another name for a private
	// address, as a cluster service name would be.
	f.redirect = "http://localhost:" + u.Port() + "/admin"
	c := oci.New(oci.Registry{Host: host, PlainHTTP: true}, oci.DefaultLimits)

	if _, err := c.Archive(context.Background(), ref, &bytes.Buffer{}); err == nil {
		t.Fatal("archive through a redirect to a private host succeeded")
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("the private host got %d requests", n)
	}
}

// Rules in a subfolder's .gitignore, and a top .gitignore saved with a
// byte order mark, keep files out as git would: what the publisher thinks
// is ignored is never published.
func TestPublishHonoursEveryGitignore(t *testing.T) {
	files := workflowFolder()
	files["data/.gitignore"] = "*.csv\n!keep.csv\n"
	files["data/customers.csv"] = "alice,alice@example.com\n"
	files["data/keep.csv"] = "a\n"
	files[".gitignore"] = "\ufeffsecrets.json\nout/\n"
	files["secrets.json"] = "{}\n"
	p, err := oci.Preview(folder(t, writeTree(t, files)).FS(), oci.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range p.Files {
		got[f.Path] = true
	}
	if got["data/customers.csv"] || got["secrets.json"] {
		t.Fatalf("ignored files published: %v", p.Files)
	}
	if !got["data/keep.csv"] || !got["data/.gitignore"] {
		t.Fatalf("files not ignored were left out: %v", p.Files)
	}
}

// What a person reviewed in the preview is what goes out, or nothing does.
func TestPublishPlanRefusesAFolderThatChangedSinceItsPreview(t *testing.T) {
	host := startRegistry(t)
	c := oci.New(oci.Registry{Host: host, PlainHTTP: true}, oci.DefaultLimits)
	dir := writeTree(t, workflowFolder())
	src := folder(t, dir).FS()
	p, err := oci.Preview(src, oci.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scripts", "report.py"), []byte("print('other')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PublishPlan(context.Background(), "report", src, p.ID); !errors.Is(err, oci.ErrChanged) {
		t.Fatalf("publish of a changed folder: err = %v, want ErrChanged", err)
	}
	p, err = oci.Preview(src, oci.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	m, err := c.PublishPlan(context.Background(), "report", src, p.ID)
	if err != nil || m.Ref.Tag != p.Tag {
		t.Fatalf("publish as previewed = %+v, %v", m.Ref, err)
	}
}

func TestPublishRefusesARepositoryNameWithATagOrDigest(t *testing.T) {
	host := startRegistry(t)
	c := oci.New(oci.Registry{Host: host, PlainHTTP: true}, oci.DefaultLimits)
	src := folder(t, writeTree(t, workflowFolder())).FS()
	for _, repo := range []string{"report:v1", "report@sha256:" + strings.Repeat("a", 64)} {
		if _, err := c.Publish(context.Background(), repo, src); !errors.Is(err, oci.ErrInvalid) {
			t.Errorf("publish to %q: err = %v, want ErrInvalid", repo, err)
		}
	}
}

// A folder whose file names hide their real order is refused at publish
// as at pull.
func TestPublishRefusesInvisibleCharactersInNames(t *testing.T) {
	files := workflowFolder()
	files["run\u202ehs.txt"] = "x"
	if _, err := oci.Preview(folder(t, writeTree(t, files)).FS(), oci.DefaultLimits); !errors.Is(err, oci.ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
}
