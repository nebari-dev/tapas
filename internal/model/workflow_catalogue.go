package model

import (
	"regexp"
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
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// WorkflowVersion is one published version of a workflow, never changed
// once stored. Repository and Digest pin the bundle in the registry:
// installs pull Ref(), never the tag. Tag is the bundle's content tag
// (nebi's sha-<12 hex> over its pixi files and every file's path and
// digest), so the same files have the same tag. Changes is the publisher's
// note on what changed.
type WorkflowVersion struct {
	WorkflowID  string
	Version     int64
	Repository  string
	Digest      string
	Tag         string
	Changes     string
	PublishedAt time.Time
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
