package workflowbundle_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/oci"

	"github.com/nebari-dev/javo/internal/workflowbundle"
)

var ctx = context.Background()

// registry is an empty OCI store that, like a registry, resolves a
// manifest by its digest.
func registry(t *testing.T) *oci.Store {
	t.Helper()
	s, err := oci.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// digestFolder is a valid script workflow folder.
func digestFolder() workflowbundle.Folder {
	return workflowbundle.Folder{Files: []workflowbundle.File{
		{Path: "SKILL.md", Data: []byte("---\nname: weekly-digest\ndescription: Mails a digest of the week's pull requests.\n---\n# Weekly digest\n")},
		{Path: "workflow.yaml", Data: []byte("kind: script\nrun: [python, scripts/digest.py]\ntriggers: [schedule, manual]\n")},
		{Path: "pixi.toml", Data: []byte("[workspace]\nname = \"weekly-digest\"\n")},
		{Path: "pixi.lock", Data: []byte("version: 6\n")},
		{Path: "scripts/digest.py", Data: []byte("print('digest')\n")},
	}}
}

func with(f workflowbundle.Folder, path string, data []byte) workflowbundle.Folder {
	out := workflowbundle.Folder{}
	for _, file := range f.Files {
		if file.Path != path {
			out.Files = append(out.Files, file)
		}
	}
	if data != nil {
		out.Files = append(out.Files, workflowbundle.File{Path: path, Data: data})
	}
	return out
}

// A pushed folder pulls back by its digest with the same files, and its
// summary says what the folder is.
func TestPushThenPullByDigest(t *testing.T) {
	t.Parallel()
	reg := registry(t)
	pushed, err := workflowbundle.Push(ctx, reg, "v1", "registry.example/tapas/alice/weekly-digest", digestFolder())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(pushed.Digest, "sha256:") || pushed.Content.Name != "weekly-digest" ||
		pushed.Content.Manifest.Kind != "script" || len(pushed.Content.Files) != 5 {
		t.Fatalf("Push = %+v", pushed)
	}
	got, err := workflowbundle.Pull(ctx, reg, pushed.Digest)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, f := range digestFolder().Files {
		want[f.Path] = string(f.Data)
	}
	if len(got.Files) != len(want) {
		t.Fatalf("pulled %d files, want %d", len(got.Files), len(want))
	}
	for _, f := range got.Files {
		if want[f.Path] != string(f.Data) {
			t.Fatalf("pulled %s = %q, want %q", f.Path, f.Data, want[f.Path])
		}
	}
}

// The artifact is a Nebi bundle, so Nebi's own reader opens it: config
// application/vnd.pixi.config.v1+toml holding {}, pixi.toml and pixi.lock as
// its first two layers, and every other file one asset layer titled with its
// path.
func TestPushWritesNebiLayout(t *testing.T) {
	t.Parallel()
	reg := registry(t)
	pushed, err := workflowbundle.Push(ctx, reg, "v1", "registry.example/tapas/alice/weekly-digest", digestFolder())
	if err != nil {
		t.Fatal(err)
	}
	desc, err := reg.Resolve(ctx, "v1")
	if err != nil || desc.Digest.String() != pushed.Digest {
		t.Fatalf("tag v1 = %v, %v; want %s", desc.Digest, err, pushed.Digest)
	}
	r, err := reg.Fetch(ctx, desc)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	var m ocispec.Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m.MediaType != ocispec.MediaTypeImageManifest || m.Config.MediaType != "application/vnd.pixi.config.v1+toml" || m.Config.Size != 2 {
		t.Fatalf("manifest %s, config %+v", m.MediaType, m.Config)
	}
	if len(m.Layers) != 5 ||
		m.Layers[0].MediaType != "application/vnd.pixi.toml.v1+toml" || m.Layers[0].Annotations[ocispec.AnnotationTitle] != "pixi.toml" ||
		m.Layers[1].MediaType != "application/vnd.pixi.lock.v1+yaml" || m.Layers[1].Annotations[ocispec.AnnotationTitle] != "pixi.lock" {
		t.Fatalf("layers = %+v", m.Layers)
	}
	titles := map[string]bool{}
	for _, l := range m.Layers[2:] {
		if l.MediaType != "application/vnd.nebi.asset.v1" {
			t.Fatalf("asset layer type %s", l.MediaType)
		}
		titles[l.Annotations[ocispec.AnnotationTitle]] = true
	}
	for _, p := range []string{"SKILL.md", "workflow.yaml", "scripts/digest.py"} {
		if !titles[p] {
			t.Fatalf("no asset layer titled %s in %v", p, titles)
		}
	}
}

// The same files in another order have the same content digest; one
// changed byte gives another.
func TestContentDigestFollowsTheFiles(t *testing.T) {
	t.Parallel()
	a, err := digestFolder().Check()
	if err != nil {
		t.Fatal(err)
	}
	f := digestFolder()
	f.Files[0], f.Files[4] = f.Files[4], f.Files[0]
	b, err := f.Check()
	if err != nil {
		t.Fatal(err)
	}
	c, err := with(digestFolder(), "scripts/digest.py", []byte("print('Digest')\n")).Check()
	if err != nil {
		t.Fatal(err)
	}
	if a.ContentDigest != b.ContentDigest || a.ContentDigest == c.ContentDigest {
		t.Fatalf("digests %s %s %s", a.ContentDigest, b.ContentDigest, c.ContentDigest)
	}
}

// A folder that is not a workflow, or that holds a path a reader must not
// write, is refused before anything is pushed.
func TestCheckRefusesWhatIsNotAWorkflow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		folder workflowbundle.Folder
		want   string
	}{
		{"no SKILL.md", with(digestFolder(), "SKILL.md", nil), "SKILL.md"},
		{"no workflow.yaml", with(digestFolder(), "workflow.yaml", nil), "workflow.yaml"},
		{"no pixi.lock", with(digestFolder(), "pixi.lock", nil), "pixi.lock"},
		{"SKILL.md without description", with(digestFolder(), "SKILL.md", []byte("---\nname: weekly-digest\n---\n")), "description"},
		{"SKILL.md with a bad name", with(digestFolder(), "SKILL.md", []byte("---\nname: Weekly Digest\ndescription: d\n---\n")), "name"},
		{"SKILL.md without front matter", with(digestFolder(), "SKILL.md", []byte("# Weekly\n")), "front matter"},
		{"invalid workflow.yaml", with(digestFolder(), "workflow.yaml", []byte("kind: dag\ntriggers: [manual]\n")), "kind"},
		{"a parent path", with(digestFolder(), "../etc/passwd", []byte("x")), "../etc/passwd"},
		{"an absolute path", with(digestFolder(), "/etc/passwd", []byte("x")), "/etc/passwd"},
		{"a non-canonical path", with(digestFolder(), "scripts//a.py", []byte("x")), "scripts//a.py"},
		{"a case collision", with(digestFolder(), "scripts/Digest.py", []byte("x")), "scripts/Digest.py"},
		{"a .env file", with(digestFolder(), ".env", []byte("TOKEN=x")), ".env"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := tc.folder.Check(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Check = %v, want an error naming %s", err, tc.want)
			}
			if _, err := workflowbundle.Push(ctx, registry(t), "v1", "registry.example/r", tc.folder); err == nil {
				t.Fatal("Push accepted it")
			}
		})
	}
}

// Pull refuses an artifact that is not a Nebi bundle, and a digest the
// registry does not have.
func TestPullRefusesOtherArtifacts(t *testing.T) {
	t.Parallel()
	reg := registry(t)
	if _, err := workflowbundle.Pull(ctx, reg, "sha256:"+strings.Repeat("0", 64)); err == nil {
		t.Fatal("pulled a digest the registry does not have")
	}
	if _, err := workflowbundle.Pull(ctx, reg, "v1"); err == nil || !strings.Contains(err.Error(), "digest") {
		t.Fatalf("Pull by tag = %v, want a refusal: pulls are by digest only", err)
	}
}

// An image that is not a Nebi bundle is refused even when its digest is
// asked for.
func TestPullRefusesAnArtifactThatIsNotABundle(t *testing.T) {
	t.Parallel()
	reg := registry(t)
	cfg := content.NewDescriptorFromBytes(ocispec.MediaTypeImageConfig, []byte("{}"))
	if err := reg.Push(ctx, cfg, bytes.NewReader([]byte("{}"))); err != nil {
		t.Fatal(err)
	}
	img, err := oras.PackManifest(ctx, reg, oras.PackManifestVersion1_0, "", oras.PackManifestOptions{ConfigDescriptor: &cfg})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workflowbundle.Pull(ctx, reg, img.Digest.String()); err == nil || !strings.Contains(err.Error(), "not a Nebi bundle") {
		t.Fatalf("Pull = %v, want a refusal", err)
	}
}
