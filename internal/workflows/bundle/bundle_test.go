package bundle_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"

	"github.com/nebari-dev/javo/internal/workflows/bundle"
)

// startRegistry serves an in-memory OCI registry for the test and returns
// its host.
func startRegistry(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(registry.New(registry.Logger(nopLogger())))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Host
}

// writeTree writes files (path to content) under a new folder and returns
// it.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// folder opens dir as the fs.FS Publish reads, one that cannot leave dir.
func folder(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

// untar reads a gzipped tar into path -> content, failing on any entry
// that is not a regular file.
func untar(t *testing.T, archive []byte) map[string]string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	out := map[string]string{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag != tar.TypeReg {
			t.Fatalf("entry %q has type %c, want a regular file", h.Name, h.Typeflag)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out[h.Name] = string(b)
	}
}

const pixiToml = "[workspace]\nname = \"report\"\nchannels = [\"conda-forge\"]\nplatforms = [\"linux-64\"]\n\n[tasks]\nreport = \"python scripts/report.py\"\n\n[tool.nebi.bundle]\nexclude = [\"*.log\"]\n"

func workflowFolder() map[string]string {
	return map[string]string{
		"pixi.toml":         pixiToml,
		"pixi.lock":         "version: 6\n",
		"SKILL.md":          "# Weekly report\n",
		"workflow.yaml":     "run: report\n",
		"scripts/report.py": "print('hello')\n",
		"data/empty.txt":    "",
		".gitignore":        "out/\n",
		"out/result.csv":    "a,b\n",
		"debug.log":         "noise\n",
		".git/config":       "[core]\n",
		".pixi/envs/x":      "env\n",
	}
}

func TestPublishedBundleArchivesTheFolderByteForByte(t *testing.T) {
	ctx := context.Background()
	host := startRegistry(t)
	dir := writeTree(t, workflowFolder())
	// A link to a file outside the folder is never followed into the bundle.
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "passwd")); err != nil {
		t.Fatal(err)
	}
	c := bundle.New(bundle.Registry{Host: host, Namespace: "tapas", PlainHTTP: true}, bundle.DefaultLimits)

	published, err := c.Publish(ctx, "workflows/report", folder(t, dir).FS())
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if !strings.HasPrefix(published.Ref.String(), host+"/tapas/workflows/report@sha256:") {
		t.Fatalf("ref = %q, want it pinned by digest in the configured registry", published.Ref)
	}

	var buf bytes.Buffer
	got, err := c.Archive(ctx, published.Ref, &buf)
	if err != nil {
		t.Fatalf("archive: %v", err)
	}
	want := map[string]string{
		"pixi.toml":         pixiToml,
		"pixi.lock":         "version: 6\n",
		"SKILL.md":          "# Weekly report\n",
		"workflow.yaml":     "run: report\n",
		"scripts/report.py": "print('hello')\n",
		"data/empty.txt":    "",
		".gitignore":        "out/\n",
	}
	files := untar(t, buf.Bytes())
	if len(files) != len(want) {
		t.Fatalf("archive holds %v, want %v", keys(files), keys(want))
	}
	for p, body := range want {
		if files[p] != body {
			t.Errorf("%s = %q, want %q", p, files[p], body)
		}
	}
	if got.Ref != published.Ref || len(got.Files) != len(want) {
		t.Fatalf("archive manifest = %+v, want the published one %+v", got, published)
	}

	inspected, err := c.Inspect(ctx, published.Ref)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	for _, f := range inspected.Files {
		if f.Size != int64(len(want[f.Path])) {
			t.Errorf("%s size %d, want %d", f.Path, f.Size, len(want[f.Path]))
		}
	}
	skill, err := c.ReadFile(ctx, published.Ref, "SKILL.md", 1<<10)
	if err != nil || string(skill) != "# Weekly report\n" {
		t.Fatalf("read SKILL.md = %q, %v", skill, err)
	}
}

func TestPublishingTheSameFilesKeepsTheDigestAndAChangeMakesANewOne(t *testing.T) {
	ctx := context.Background()
	host := startRegistry(t)
	c := bundle.New(bundle.Registry{Host: host, PlainHTTP: true}, bundle.DefaultLimits)
	files := workflowFolder()

	first, err := c.Publish(ctx, "report", folder(t, writeTree(t, files)).FS())
	if err != nil {
		t.Fatal(err)
	}
	again, err := c.Publish(ctx, "report", folder(t, writeTree(t, files)).FS())
	if err != nil {
		t.Fatal(err)
	}
	if again.Ref != first.Ref {
		t.Fatalf("same files published as %s, then %s: the first digest's tag moved", first.Ref, again.Ref)
	}

	files["scripts/report.py"] = "print('changed')\n"
	changed, err := c.Publish(ctx, "report", folder(t, writeTree(t, files)).FS())
	if err != nil {
		t.Fatal(err)
	}
	if changed.Ref.Digest == first.Ref.Digest || changed.Ref.Tag == first.Ref.Tag {
		t.Fatalf("a changed file kept tag %s and digest %s", changed.Ref.Tag, changed.Ref.Digest)
	}
	// The old version is still there, unchanged.
	if _, err := c.Inspect(ctx, first.Ref); err != nil {
		t.Fatalf("inspect the first version: %v", err)
	}
	d := bundle.Diff(first, changed)
	if len(d.Changed) != 1 || d.Changed[0].Path != "scripts/report.py" || len(d.Added) != 0 || len(d.Removed) != 0 {
		t.Fatalf("diff = %+v, want only scripts/report.py changed", d)
	}
}

func TestPublishRefusesAFolderOverItsLimits(t *testing.T) {
	ctx := context.Background()
	host := startRegistry(t)
	files := workflowFolder()
	files["data/big.bin"] = strings.Repeat("x", 2048)
	dir := writeTree(t, files)

	for name, limits := range map[string]bundle.Limits{
		"one file too large": {Files: 100, FileBytes: 1024, TotalBytes: 1 << 20},
		"too many files":     {Files: 3, FileBytes: 1 << 20, TotalBytes: 1 << 20},
		"too many bytes":     {Files: 100, FileBytes: 1 << 20, TotalBytes: 2000},
	} {
		c := bundle.New(bundle.Registry{Host: host, PlainHTTP: true}, limits)
		if _, err := c.Publish(ctx, "big", folder(t, dir).FS()); !errors.Is(err, bundle.ErrTooLarge) {
			t.Errorf("%s: publish err = %v, want ErrTooLarge", name, err)
		}
	}
}

func TestPublishNeedsPixiFiles(t *testing.T) {
	host := startRegistry(t)
	c := bundle.New(bundle.Registry{Host: host, PlainHTTP: true}, bundle.DefaultLimits)
	dir := writeTree(t, map[string]string{"pixi.toml": pixiToml, "SKILL.md": "x"})
	if _, err := c.Publish(context.Background(), "nolock", folder(t, dir).FS()); !errors.Is(err, bundle.ErrInvalid) {
		t.Fatalf("publish without pixi.lock: err = %v, want ErrInvalid", err)
	}
}

func TestPreviewListsWhatPublishWouldSend(t *testing.T) {
	dir := writeTree(t, workflowFolder())
	p, err := bundle.Preview(folder(t, dir).FS(), bundle.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range p.Files {
		paths = append(paths, f.Path)
	}
	want := "pixi.toml pixi.lock .gitignore SKILL.md data/empty.txt scripts/report.py workflow.yaml"
	if strings.Join(paths, " ") != want {
		t.Fatalf("preview = %v, want %s", paths, want)
	}
	if !strings.HasPrefix(p.Tag, "sha-") || len(p.Tag) != 16 {
		t.Fatalf("tag %q is not nebi's sha-<12 hex> form", p.Tag)
	}
}

func nopLogger() *log.Logger { return log.New(io.Discard, "", 0) }

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
