package model

import (
	"regexp"
	"time"
)

// Workflow is a workflow folder its publisher shared: colleagues install
// their own copy of one of its versions. Name is the folder's SKILL.md name,
// unique per publisher. Latest is its newest version.
type Workflow struct {
	ID          string
	Publisher   string
	Name        string
	DisplayName string
	Description string
	Latest      int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// WorkflowFile is one file of a workflow folder: its path in the folder and
// its size.
type WorkflowFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// WorkflowContent is what a workflow folder holds: its SKILL.md's name and
// description, its workflow.yaml, its files and their total size.
// ContentDigest (sha256:...) is the same for the same files, whatever
// registry or tag they were pushed to.
type WorkflowContent struct {
	Name          string           `json:"name"`
	Description   string           `json:"description"`
	Manifest      WorkflowManifest `json:"manifest"`
	Files         []WorkflowFile   `json:"files"`
	Size          int64            `json:"size"`
	ContentDigest string           `json:"contentDigest"`
}

// WorkflowVersion is one published version of a workflow. It never changes
// once stored. The folder itself is in an OCI registry: Repository is where
// it was pushed and Digest its manifest digest, by which every install pulls
// it. Template is the template the publisher ran it with, a suggestion for
// installers.
type WorkflowVersion struct {
	WorkflowID  string
	Version     int64
	Repository  string
	Digest      string
	Template    string
	Content     WorkflowContent
	Notes       string
	PublishedAt time.Time
}

// Ref is the version's pull reference: repository@digest.
func (wv *WorkflowVersion) Ref() string { return wv.Repository + "@" + wv.Digest }

// Validate checks the workflow's own fields.
func (w *Workflow) Validate() error {
	var v validator
	v.owner("publisher", w.Publisher)
	v.name(w.Name)
	v.maxLen("metadata.name", w.Name, 63)
	if w.DisplayName == "" {
		v.add("displayName", "displayName is required")
	}
	v.maxLen("displayName", w.DisplayName, 100)
	v.maxLen("description", w.Description, 2000)
	return v.err()
}

var (
	sha256Digest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	// ociRepository is host[:port]/path, lowercase as the distribution
	// spec names repositories.
	ociRepository = regexp.MustCompile(`^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)+$`)
)

// Validate checks what every stored version satisfies: a repository, a
// sha256 manifest digest, a template, and content with a valid manifest.
func (wv *WorkflowVersion) Validate() error {
	var v validator
	if !ociRepository.MatchString(wv.Repository) {
		v.add("repository", "repository is a registry host and a path")
	}
	v.maxLen("repository", wv.Repository, 255)
	if !sha256Digest.MatchString(wv.Digest) {
		v.add("digest", "digest is sha256:<64 hex>")
	}
	if !sha256Digest.MatchString(wv.Content.ContentDigest) {
		v.add("content.contentDigest", "contentDigest is sha256:<64 hex>")
	}
	if wv.Template == "" {
		v.add("template", "template is required")
	}
	v.maxLen("notes", wv.Notes, 2000)
	return v.merge(wv.Content.Manifest.Validate())
}
