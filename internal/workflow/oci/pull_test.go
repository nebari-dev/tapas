package oci_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// fakeRegistry serves manifests and blobs from maps, whatever they hold,
// to play a registry that lies. It counts blob fetches.
type fakeRegistry struct {
	manifests map[string][]byte // by digest
	blobs     map[string][]byte // by digest
	blobGets  atomic.Int32
	hits      atomic.Int32
	// stall sends half of each blob, then nothing until the client leaves.
	stall bool
	// redirect sends every blob request there instead.
	redirect string
}

func (f *fakeRegistry) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.hits.Add(1)
	p := r.URL.Path
	switch {
	case p == "/v2/" || p == "/v2":
		w.WriteHeader(http.StatusOK)
	case strings.Contains(p, "/manifests/"):
		ref := p[strings.LastIndex(p, "/")+1:]
		b, ok := f.manifests[ref]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
		w.Header().Set("Docker-Content-Digest", ref)
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			return
		}
		w.Write(b)
	case strings.Contains(p, "/blobs/"):
		f.blobGets.Add(1)
		ref := p[strings.LastIndex(p, "/")+1:]
		b, ok := f.blobs[ref]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if f.redirect != "" {
			http.Redirect(w, r, f.redirect, http.StatusTemporaryRedirect)
			return
		}
		// No Content-Length, as a registry that streams: the client's
		// own checks must catch a blob of the wrong size.
		w.(http.Flusher).Flush()
		if f.stall {
			w.Write(b[:len(b)/2])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		w.Write(b)
	default:
		http.NotFound(w, r)
	}
}

// layer is one layer the fake serves: its descriptor claims digest of
// claimed, while the registry serves served.
type layer struct {
	mediaType string
	title     string
	claimed   string
	served    string
	size      int64 // -1: len(claimed)
}

// serve puts a manifest of layers in f and returns its ref in host/repo.
func (f *fakeRegistry) serve(t *testing.T, host string, configType string, layers []layer) oci.Ref {
	t.Helper()
	cfg := []byte("{}")
	f.blobs[digest.FromBytes(cfg).String()] = cfg
	m := ocispec.Manifest{
		MediaType: ocispec.MediaTypeImageManifest,
		Config:    ocispec.Descriptor{MediaType: configType, Digest: digest.FromBytes(cfg), Size: int64(len(cfg))},
	}
	m.SchemaVersion = 2
	for _, l := range layers {
		d := digest.FromString(l.claimed)
		size := l.size
		if size < 0 {
			size = int64(len(l.claimed))
		}
		m.Layers = append(m.Layers, ocispec.Descriptor{
			MediaType:   l.mediaType,
			Digest:      d,
			Size:        size,
			Annotations: map[string]string{ocispec.AnnotationTitle: l.title},
		})
		f.blobs[d.String()] = []byte(l.served)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	md := digest.FromBytes(b)
	f.manifests[md.String()] = b
	return oci.Ref{Repository: host + "/report", Digest: md.String()}
}

func startFake(t *testing.T) (*fakeRegistry, string) {
	t.Helper()
	f := &fakeRegistry{manifests: map[string][]byte{}, blobs: map[string][]byte{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return f, u.Host
}

func honest(title, mediaType, body string) layer {
	return layer{mediaType: mediaType, title: title, claimed: body, served: body, size: -1}
}

func core() []layer {
	return []layer{
		honest("pixi.toml", oci.MediaTypePixiToml, pixiToml),
		honest("pixi.lock", oci.MediaTypePixiLock, "version: 6\n"),
	}
}

func TestPullRefusesABlobThatIsNotWhatTheManifestNames(t *testing.T) {
	f, host := startFake(t)
	ref := f.serve(t, host, oci.MediaTypeConfig, append(core(),
		layer{mediaType: oci.MediaTypeAsset, title: "run.sh", claimed: "echo hi\n", served: "rm -rf /", size: -1}))
	c := oci.New(oci.Registry{Host: host, PlainHTTP: true}, oci.DefaultLimits)

	if _, err := c.Archive(context.Background(), ref, &bytes.Buffer{}); !errors.Is(err, oci.ErrDigest) {
		t.Fatalf("archive of a swapped blob: err = %v, want ErrDigest", err)
	}
	if _, err := c.ReadFile(context.Background(), ref, "run.sh", 1<<10); !errors.Is(err, oci.ErrDigest) {
		t.Fatalf("read of a swapped blob: err = %v, want ErrDigest", err)
	}
}

func TestPullRefusesAManifestThatIsNotTheDigestAsked(t *testing.T) {
	f, host := startFake(t)
	ref := f.serve(t, host, oci.MediaTypeConfig, core())
	other := f.serve(t, host, oci.MediaTypeConfig, append(core(), honest("x.py", oci.MediaTypeAsset, "x")))
	// The registry answers the first digest with the second manifest.
	f.manifests[ref.Digest] = f.manifests[other.Digest]
	c := oci.New(oci.Registry{Host: host, PlainHTTP: true}, oci.DefaultLimits)

	if _, err := c.Inspect(context.Background(), ref); !errors.Is(err, oci.ErrDigest) {
		t.Fatalf("inspect: err = %v, want ErrDigest", err)
	}
}

func TestPullRefusesUnsafeBundlesBeforeFetchingAnyFile(t *testing.T) {
	asset := func(title string) []layer { return append(core(), honest(title, oci.MediaTypeAsset, "x")) }
	cases := map[string]struct {
		config string
		layers []layer
	}{
		"parent segment":       {oci.MediaTypeConfig, asset("../.bashrc")},
		"inner parent segment": {oci.MediaTypeConfig, asset("a/../../b")},
		"absolute":             {oci.MediaTypeConfig, asset("/etc/cron.d/x")},
		"backslash":            {oci.MediaTypeConfig, asset(`..\x`)},
		"control char":         {oci.MediaTypeConfig, asset("a\x00b")},
		"empty title":          {oci.MediaTypeConfig, asset("")},
		"shadows pixi.toml":    {oci.MediaTypeConfig, asset("Pixi.toml")},
		"case collision": {oci.MediaTypeConfig, append(core(),
			honest("README.md", oci.MediaTypeAsset, "a"), honest("readme.md", oci.MediaTypeAsset, "b"))},
		"unknown layer type": {oci.MediaTypeConfig, append(core(),
			honest("x", "application/vnd.oci.image.layer.v1.tar+gzip", "x"))},
		"not a nebi bundle": {"application/vnd.oci.image.config.v1+json", core()},
		"no pixi.lock":      {oci.MediaTypeConfig, core()[:1]},
		"two pixi.toml":     {oci.MediaTypeConfig, append(core(), core()[0])},
		// What git or pixi would run from: publish never sends these.
		"git config":       {oci.MediaTypeConfig, asset(".git/config")},
		"nested git hook":  {oci.MediaTypeConfig, asset("vendor/lib/.git/hooks/post-checkout")},
		"git in any case":  {oci.MediaTypeConfig, asset(".GIT/config")},
		"pixi environment": {oci.MediaTypeConfig, asset(".pixi/envs/default/bin/python")},
		// A name that reads backwards in a review: run<RLO>hs.txt
		"bidi override": {oci.MediaTypeConfig, asset("run\u202ehs.txt")},
		"zero width":    {oci.MediaTypeConfig, asset("run\u200b.sh")},
		"negative size": {oci.MediaTypeConfig, append(core(),
			layer{mediaType: oci.MediaTypeAsset, title: "x", claimed: "x", served: "x", size: -5})},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f, host := startFake(t)
			ref := f.serve(t, host, tc.config, tc.layers)
			if name == "negative size" {
				// serve maps -1 to the claimed length; force a real negative.
				var m ocispec.Manifest
				json.Unmarshal(f.manifests[ref.Digest], &m)
				m.Layers[2].Size = -5
				b, _ := json.Marshal(m)
				delete(f.manifests, ref.Digest)
				ref.Digest = digest.FromBytes(b).String()
				f.manifests[ref.Digest] = b
			}
			c := oci.New(oci.Registry{Host: host, PlainHTTP: true}, oci.DefaultLimits)
			_, err := c.Archive(context.Background(), ref, &bytes.Buffer{})
			if !errors.Is(err, oci.ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
			if n := f.blobGets.Load(); n != 0 {
				t.Fatalf("%d blobs fetched before the manifest was refused", n)
			}
		})
	}
}

func TestPullRefusesABundleOverTheLimitsBeforeFetchingAnyFile(t *testing.T) {
	cases := map[string]struct {
		limits oci.Limits
		layers []layer
	}{
		"file too large": {
			oci.Limits{Files: 10, FileBytes: 100, TotalBytes: 1 << 20},
			append(core(), honest("big", oci.MediaTypeAsset, strings.Repeat("x", 101))),
		},
		"too many files": {
			oci.Limits{Files: 2, FileBytes: 1 << 20, TotalBytes: 1 << 20},
			append(core(), honest("a", oci.MediaTypeAsset, "a")),
		},
		"too many bytes": {
			oci.Limits{Files: 10, FileBytes: 1 << 20, TotalBytes: 150},
			append(core(), honest("a", oci.MediaTypeAsset, strings.Repeat("x", 100))),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f, host := startFake(t)
			ref := f.serve(t, host, oci.MediaTypeConfig, tc.layers)
			c := oci.New(oci.Registry{Host: host, PlainHTTP: true}, tc.limits)
			if _, err := c.Archive(context.Background(), ref, &bytes.Buffer{}); !errors.Is(err, oci.ErrTooLarge) {
				t.Fatalf("err = %v, want ErrTooLarge", err)
			}
			if n := f.blobGets.Load(); n != 0 {
				t.Fatalf("%d blobs fetched before the manifest was refused", n)
			}
		})
	}
}

// A registry that sends more than a blob's size gets only the size read:
// those bytes are checked, the rest never reach the archive.
func TestPullTakesOnlyTheBytesTheDescriptorNames(t *testing.T) {
	f, host := startFake(t)
	ref := f.serve(t, host, oci.MediaTypeConfig, append(core(),
		layer{mediaType: oci.MediaTypeAsset, title: "a", claimed: "a", served: "a" + strings.Repeat("x", 1<<20), size: -1}))
	c := oci.New(oci.Registry{Host: host, PlainHTTP: true}, oci.DefaultLimits)
	var buf bytes.Buffer
	if _, err := c.Archive(context.Background(), ref, &buf); err != nil {
		t.Fatal(err)
	}
	if got := untar(t, buf.Bytes())["a"]; got != "a" {
		t.Fatalf("a = %d bytes, want the 1 its descriptor names", len(got))
	}
}

// A shorter blob is cut short, whatever its first bytes.
func TestPullRefusesABlobShorterThanItsDescriptor(t *testing.T) {
	f, host := startFake(t)
	ref := f.serve(t, host, oci.MediaTypeConfig, append(core(),
		layer{mediaType: oci.MediaTypeAsset, title: "a", claimed: "abc", served: "ab", size: -1}))
	c := oci.New(oci.Registry{Host: host, PlainHTTP: true}, oci.DefaultLimits)
	if _, err := c.Archive(context.Background(), ref, &bytes.Buffer{}); !errors.Is(err, oci.ErrDigest) {
		t.Fatalf("err = %v, want ErrDigest", err)
	}
}

func TestPullOnlyTalksToTheConfiguredRegistry(t *testing.T) {
	f, host := startFake(t)
	ref := f.serve(t, host, oci.MediaTypeConfig, core())
	_, configured := startFake(t)
	c := oci.New(oci.Registry{Host: configured, Namespace: "tapas", PlainHTTP: true, Credentials: oci.Account("robot", "secret")}, oci.DefaultLimits)

	if _, err := c.Inspect(context.Background(), ref); !errors.Is(err, oci.ErrOtherRegistry) {
		t.Fatalf("inspect of a ref on another host: err = %v, want ErrOtherRegistry", err)
	}
	// Same host, outside the namespace.
	outside := oci.Ref{Repository: configured + "/elsewhere/report", Digest: ref.Digest}
	if _, err := c.Inspect(context.Background(), outside); !errors.Is(err, oci.ErrOtherRegistry) {
		t.Fatalf("inspect outside the namespace: err = %v, want ErrOtherRegistry", err)
	}
	if n := f.hits.Load(); n != 0 {
		t.Fatalf("the other registry got %d requests", n)
	}
}

func TestParseRefNeedsADigest(t *testing.T) {
	if _, err := oci.ParseRef("registry.example.com/tapas/report:sha-0123456789ab"); err == nil {
		t.Fatal("a ref by tag parsed; versions are pinned by digest")
	}
	s := "registry.example.com/tapas/report@sha256:" + strings.Repeat("a", 64)
	r, err := oci.ParseRef(s)
	if err != nil || r.String() != s {
		t.Fatalf("ParseRef(%q) = %q, %v", s, r, err)
	}
}
