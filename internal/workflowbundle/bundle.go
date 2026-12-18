// Package workflowbundle is a shared workflow's folder as an OCI artifact,
// in Nebi's bundle layout so Nebi's own tools open it as a workspace:
//
//   - one image manifest, config media type application/vnd.pixi.config.v1+toml
//     holding the two bytes {};
//   - layer 0 pixi.toml (application/vnd.pixi.toml.v1+toml) and layer 1
//     pixi.lock (application/vnd.pixi.lock.v1+yaml), titled with their names;
//   - every other file one layer of application/vnd.nebi.asset.v1, its path
//     relative to the folder in the layer's org.opencontainers.image.title.
//
// A workflow folder is an Agent Skills folder (SKILL.md) with a pixi
// environment and a workflow.yaml (model.WorkflowManifest). A version is
// identified by its manifest digest, and Pull takes only a digest, so a tag
// moved in the registry never changes what runs.
package workflowbundle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"golang.org/x/text/unicode/norm"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
	"sigs.k8s.io/yaml"

	"github.com/nebari-dev/javo/internal/model"
)

// Nebi's media types (nebari-dev/nebi internal/oci/publisher.go).
const (
	MediaTypeConfig = "application/vnd.pixi.config.v1+toml"
	MediaTypeToml   = "application/vnd.pixi.toml.v1+toml"
	MediaTypeLock   = "application/vnd.pixi.lock.v1+yaml"
	MediaTypeAsset  = "application/vnd.nebi.asset.v1"
)

// The files every workflow folder has.
const (
	PixiToml = "pixi.toml"
	PixiLock = "pixi.lock"
	SkillMD  = "SKILL.md"
)

// Limits of one folder.
const (
	MaxFiles = 1000
	MaxBytes = 20 << 20
)

// File is one file of a folder; Path is relative, with forward slashes.
type File struct {
	Path string
	Data []byte
}

// Folder is a workflow folder's files, in any order.
type Folder struct{ Files []File }

// File returns the content of the file at p, and whether there is one.
func (f Folder) File(p string) ([]byte, bool) {
	for _, file := range f.Files {
		if file.Path == p {
			return file.Data, true
		}
	}
	return nil, false
}

// skillName is the Agent Skills rule for a skill's name.
var skillName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)

// Check says whether f is a workflow folder and what it holds: SKILL.md
// with a name and a description, a valid workflow.yaml, pixi.toml and
// pixi.lock, safe paths, and at most MaxFiles files of MaxBytes in all.
func (f Folder) Check() (model.WorkflowContent, error) {
	var s model.WorkflowContent
	if len(f.Files) > MaxFiles {
		return s, fmt.Errorf("a workflow folder has at most %d files, this one %d", MaxFiles, len(f.Files))
	}
	seen := map[string]string{}
	for _, file := range f.Files {
		if err := checkPath(file.Path); err != nil {
			return s, fmt.Errorf("%s: %w", file.Path, err)
		}
		key := strings.ToLower(norm.NFC.String(file.Path))
		if prev, dup := seen[key]; dup {
			return s, fmt.Errorf("%s: the same name as %s apart from case", file.Path, prev)
		}
		seen[key] = file.Path
		s.Size += int64(len(file.Data))
		s.Files = append(s.Files, model.WorkflowFile{Path: file.Path, Size: int64(len(file.Data))})
	}
	if s.Size > MaxBytes {
		return s, fmt.Errorf("a workflow folder holds at most %d bytes, this one %d", MaxBytes, s.Size)
	}
	for _, p := range []string{SkillMD, model.WorkflowManifestFile, PixiToml, PixiLock} {
		if _, ok := f.File(p); !ok {
			return s, fmt.Errorf("a workflow folder has %s at its root", p)
		}
	}
	skill, _ := f.File(SkillMD)
	var err error
	if s.Name, s.Description, err = skillFrontMatter(skill); err != nil {
		return s, fmt.Errorf("%s: %w", SkillMD, err)
	}
	manifest, _ := f.File(model.WorkflowManifestFile)
	if s.Manifest, err = model.ParseWorkflowManifest(manifest); err != nil {
		return s, err
	}
	slices.SortFunc(s.Files, func(a, b model.WorkflowFile) int { return strings.Compare(a.Path, b.Path) })
	s.ContentDigest = contentDigest(f)
	return s, nil
}

// skillFrontMatter reads the name and description of a SKILL.md's YAML
// front matter.
func skillFrontMatter(b []byte) (name, description string, err error) {
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return "", "", errors.New("no front matter: it starts with a --- line")
	}
	front, _, ok := strings.Cut(rest, "\n---")
	if !ok {
		return "", "", errors.New("front matter has no closing --- line")
	}
	var fm struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := yaml.Unmarshal([]byte(front), &fm); err != nil {
		return "", "", fmt.Errorf("front matter: %w", err)
	}
	if !skillName.MatchString(fm.Name) {
		return "", "", errors.New("name is lowercase letters, digits and hyphens, at most 64")
	}
	if strings.TrimSpace(fm.Description) == "" || len(fm.Description) > 1024 {
		return "", "", errors.New("description is required, at most 1024 characters")
	}
	return fm.Name, fm.Description, nil
}

// contentDigest is the sha256 of the files sorted by path, each path and
// content preceded by its length.
func contentDigest(f Folder) string {
	files := slices.Clone(f.Files)
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	h := sha256.New()
	for _, file := range files {
		for _, b := range [][]byte{[]byte(file.Path), file.Data} {
			var n [8]byte
			for i, l := 0, uint64(len(b)); i < 8; i++ {
				n[i] = byte(l >> (8 * i))
			}
			h.Write(n[:])
			h.Write(b)
		}
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

var (
	controlChar     = regexp.MustCompile(`[\x00-\x1f\x7f]`)
	windowsReserved = regexp.MustCompile(`^(?i:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])$`)
)

// checkPath is Nebi's rule for an asset path (internal/oci/pathsafety.go),
// so whatever Tapas pushes Nebi also pulls, plus no secrets file (.env) and
// no .git or .pixi folder.
func checkPath(p string) error {
	switch {
	case p == "":
		return errors.New("empty path")
	case controlChar.MatchString(p):
		return errors.New("control character in the path")
	case strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) || (len(p) >= 2 && p[1] == ':'):
		return errors.New("absolute path")
	case strings.Contains(p, `\`):
		return errors.New("backslash in the path")
	case path.Clean(p) != p:
		return errors.New("not a canonical path")
	}
	for _, seg := range strings.Split(p, "/") {
		base, _, _ := strings.Cut(seg, ".")
		switch {
		case seg == "..":
			return errors.New("parent folder in the path")
		case seg == ".":
			return errors.New("current folder in the path")
		case strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " "):
			return fmt.Errorf("%q ends with a dot or a space", seg)
		case strings.ContainsAny(seg, `<>:"|?*`):
			return fmt.Errorf("%q has a character Windows refuses", seg)
		case windowsReserved.MatchString(base):
			return fmt.Errorf("%q is a reserved Windows name", seg)
		case seg == ".env" || strings.HasPrefix(seg, ".env."):
			return errors.New("a secrets file: secrets are the installer's, never in a workflow")
		case seg == ".git" || seg == ".pixi":
			return fmt.Errorf("%s is never part of a workflow", seg)
		}
	}
	return nil
}

// Pushed is a pushed version: its manifest digest and what the folder holds.
type Pushed struct {
	Digest  string
	Content model.WorkflowContent
}

// Push checks f, then pushes it to dst, tagged tag. repo names dst in the
// manifest's description, as Nebi does.
func Push(ctx context.Context, dst oras.Target, tag, repo string, f Folder) (Pushed, error) {
	sum, err := f.Check()
	if err != nil {
		return Pushed{}, err
	}
	src := memory.New()
	add := func(mediaType, title string, data []byte) (ocispec.Descriptor, error) {
		d := content.NewDescriptorFromBytes(mediaType, data)
		if title != "" {
			d.Annotations = map[string]string{ocispec.AnnotationTitle: title}
		}
		// Two files with the same bytes are one blob.
		if ok, err := src.Exists(ctx, d); err != nil || ok {
			return d, err
		}
		return d, src.Push(ctx, d, bytes.NewReader(data))
	}
	toml, _ := f.File(PixiToml)
	lock, _ := f.File(PixiLock)
	layers := make([]ocispec.Descriptor, 0, len(f.Files))
	for _, c := range []struct {
		mediaType, title string
		data             []byte
	}{{MediaTypeToml, PixiToml, toml}, {MediaTypeLock, PixiLock, lock}} {
		d, err := add(c.mediaType, c.title, c.data)
		if err != nil {
			return Pushed{}, err
		}
		layers = append(layers, d)
	}
	files := slices.Clone(f.Files)
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	for _, file := range files {
		if file.Path == PixiToml || file.Path == PixiLock {
			continue
		}
		d, err := add(MediaTypeAsset, file.Path, file.Data)
		if err != nil {
			return Pushed{}, err
		}
		layers = append(layers, d)
	}
	config, err := add(MediaTypeConfig, "", []byte("{}"))
	if err != nil {
		return Pushed{}, err
	}
	root, err := oras.PackManifest(ctx, src, oras.PackManifestVersion1_0, "", oras.PackManifestOptions{
		ConfigDescriptor:    &config,
		Layers:              layers,
		ManifestAnnotations: map[string]string{ocispec.AnnotationDescription: repo + ":" + tag},
	})
	if err != nil {
		return Pushed{}, fmt.Errorf("pack the workflow: %w", err)
	}
	if err := src.Tag(ctx, root, tag); err != nil {
		return Pushed{}, err
	}
	if _, err := oras.Copy(ctx, src, tag, dst, tag, oras.DefaultCopyOptions); err != nil {
		return Pushed{}, fmt.Errorf("push the workflow: %w", err)
	}
	return Pushed{Digest: root.Digest.String(), Content: sum}, nil
}

// Pull reads the bundle whose manifest digest is ref from src, refusing a
// tag, an artifact that is not a Nebi bundle, and a folder Check refuses.
// Every blob is checked against its digest as it is read.
func Pull(ctx context.Context, src oras.ReadOnlyTarget, ref string) (Folder, error) {
	if _, err := digest.Parse(ref); err != nil {
		return Folder{}, fmt.Errorf("a workflow is pulled by its digest (sha256:...), not %q", ref)
	}
	desc, err := src.Resolve(ctx, ref)
	if err != nil {
		return Folder{}, fmt.Errorf("resolve %s: %w", ref, err)
	}
	if desc.Digest.String() != ref {
		return Folder{}, fmt.Errorf("the registry answered %s for %s", desc.Digest, ref)
	}
	raw, err := content.FetchAll(ctx, src, desc)
	if err != nil {
		return Folder{}, fmt.Errorf("fetch %s: %w", ref, err)
	}
	var m ocispec.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Folder{}, fmt.Errorf("%s is not an image manifest: %w", ref, err)
	}
	if m.Config.MediaType != MediaTypeConfig {
		return Folder{}, fmt.Errorf("%s is not a Nebi bundle (config %q)", ref, m.Config.MediaType)
	}
	if len(m.Layers) > MaxFiles {
		return Folder{}, fmt.Errorf("%s has %d files, more than %d", ref, len(m.Layers), MaxFiles)
	}
	var total int64
	var f Folder
	for _, l := range m.Layers {
		title := l.Annotations[ocispec.AnnotationTitle]
		switch {
		case l.MediaType == MediaTypeToml && title == PixiToml, l.MediaType == MediaTypeLock && title == PixiLock:
		case l.MediaType == MediaTypeAsset && title != PixiToml && title != PixiLock:
		default:
			return Folder{}, fmt.Errorf("%s has a layer %q titled %q that a Nebi bundle does not", ref, l.MediaType, title)
		}
		if total += l.Size; l.Size < 0 || total > MaxBytes {
			return Folder{}, fmt.Errorf("%s holds more than %d bytes", ref, MaxBytes)
		}
		data, err := content.FetchAll(ctx, src, l)
		if err != nil {
			return Folder{}, fmt.Errorf("fetch %s of %s: %w", title, ref, err)
		}
		f.Files = append(f.Files, File{Path: title, Data: data})
	}
	if _, err := f.Check(); err != nil {
		return Folder{}, fmt.Errorf("%s: %w", ref, err)
	}
	return f, nil
}
