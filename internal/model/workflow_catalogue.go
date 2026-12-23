package model

import (
	"regexp"
	"strings"
	"time"
)

// Workflow is a shared workflow in the catalogue: its publisher, its name
// (SKILL.md's, unique per publisher), its description and its newest
// version. Its files are not here: each version is a nebi bundle in an OCI
// registry (WorkflowVersion).
type Workflow struct {
	ID          string
	Publisher   string
	Name        string
	Description string
	Latest      int64
	// Source is where an imported workflow comes from; zero for one
	// published from its publisher's home. Every version comes from it.
	Source    WorkflowSource
	CreatedAt time.Time
	UpdatedAt time.Time
}

// The kinds of WorkflowSource.
const (
	// WorkflowSourceGit is a folder of a Git repository: URL the https
	// address, Path the folder; a version's revision is the commit.
	WorkflowSourceGit = "git"
	// WorkflowSourceOCI is a nebi bundle in an OCI registry: URL is
	// registry/repository, Path empty; a version's revision is the
	// manifest digest.
	WorkflowSourceOCI = "oci"
)

// WorkflowSource is where an imported workflow comes from.
type WorkflowSource struct {
	Kind string
	URL  string
	Path string
}

var gitCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// WorkflowVersion is one published version of a workflow, never changed
// once stored. Repository and Digest pin the bundle in the registry:
// installs pull Ref(), never the tag. Tag is the bundle's content tag
// (nebi's sha-<12 hex> over its pixi files and every file's path and
// digest), so the same files have the same tag. Changes is the publisher's
// note on what changed.
type WorkflowVersion struct {
	WorkflowID string
	Version    int64
	Repository string
	Digest     string
	Tag        string
	Changes    string
	// SourceRevision is the commit or digest an imported version was
	// taken at; empty for one published from a home.
	SourceRevision string
	PublishedAt    time.Time
}

// Ref is the version's pull reference, repository@digest.
func (v *WorkflowVersion) Ref() string { return v.Repository + "@" + v.Digest }

var (
	// workflowName is the open skill format's rule for a skill's name: 1
	// to 64 lowercase letters, digits and hyphens, no hyphen at either end
	// or two in a row.
	workflowName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	sha256Digest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	// contentTag is nebi's content tag (contenthash.HashBundle).
	contentTag = regexp.MustCompile(`^sha-[0-9a-f]{12}$`)
	// ociRepository is host[:port]/path, lowercase, as the OCI
	// distribution spec names repositories.
	ociRepository = regexp.MustCompile(`^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)+$`)
)

// ValidWorkflowName reports whether name may name a workflow: the open
// skill format's rule for SKILL.md's name.
func ValidWorkflowName(name string) bool { return len(name) <= 64 && workflowName.MatchString(name) }

// Validate checks the workflow's own fields.
func (w *Workflow) Validate() error {
	var v validator
	v.owner("publisher", w.Publisher)
	if !ValidWorkflowName(w.Name) {
		v.add("name", "name must be 1 to 64 lowercase letters, digits and single hyphens, not starting or ending with one")
	}
	if w.Description == "" {
		v.add("description", "description is required")
	}
	v.maxLen("description", w.Description, 1024)
	v.visible("description", w.Description)
	s := w.Source
	switch s.Kind {
	case "":
		if s.URL != "" || s.Path != "" {
			v.add("source", "a workflow published from a home has no source")
		}
	case WorkflowSourceGit:
		if !strings.HasPrefix(s.URL, "https://") {
			v.add("source.url", "a Git source is an https address")
		}
	case WorkflowSourceOCI:
		if !ociRepository.MatchString(s.URL) || s.Path != "" {
			v.add("source.url", "an OCI source is registry/repository")
		}
	default:
		v.add("source.kind", "source kind is git or oci")
	}
	v.maxLen("source.url", s.URL, 2048)
	v.maxLen("source.path", s.Path, 1024)
	v.visible("source.url", s.URL)
	v.visible("source.path", s.Path)
	return v.err()
}

// ValidateRevision checks the revision a version from source s is taken
// at: none for a workflow published from a home, a full commit SHA for
// Git, a sha256 manifest digest for OCI.
func (s WorkflowSource) ValidateRevision(revision string) error {
	var v validator
	switch {
	case s.Kind == WorkflowSourceGit && !gitCommit.MatchString(revision):
		v.add("sourceRevision", "a version imported from Git is pinned to a full commit SHA")
	case s.Kind == WorkflowSourceOCI && !sha256Digest.MatchString(revision):
		v.add("sourceRevision", "a version imported from a registry is pinned to a sha256 digest")
	case s.Kind == "" && revision != "":
		v.add("sourceRevision", "a version published from a home has no source revision")
	}
	return v.err()
}

// Validate checks what every stored version satisfies: a registry
// repository, a sha256 manifest digest, a content tag, and a note of at
// most 2000 characters.
func (wv *WorkflowVersion) Validate() error {
	var v validator
	if !ociRepository.MatchString(wv.Repository) {
		v.add("repository", "repository is a registry host and a lowercase path")
	}
	v.maxLen("repository", wv.Repository, 255)
	if !sha256Digest.MatchString(wv.Digest) {
		v.add("digest", "digest is sha256:<64 hex>")
	}
	if !contentTag.MatchString(wv.Tag) {
		v.add("tag", "tag is the bundle's content tag, sha-<12 hex>")
	}
	v.maxLen("changes", wv.Changes, 2000)
	v.visible("changes", wv.Changes)
	return v.err()
}
