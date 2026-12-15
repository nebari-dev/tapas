package model

import (
	"fmt"
	"path"
	"time"
)

// MaxWorkflowSource is the largest source file a published version holds.
const MaxWorkflowSource = 1 << 20

// Workflow is a job its publisher shared: colleagues install their own copy
// of one of its versions. Name is the publisher's job name it was published
// from, unique per publisher. Latest is its newest version.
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

// WorkflowVersion is one published version of a workflow. It never changes
// once stored. Spec is what a copy's runs execute; it holds none of the
// publisher's variables (Env) and no environment. Source is the content of
// the file Spec.Source.Path names, SourceName its file name; both empty for
// a job that runs a command with no file.
type WorkflowVersion struct {
	WorkflowID  string
	Version     int64
	Spec        JobSpec
	SourceName  string
	Source      []byte
	Notes       string
	PublishedAt time.Time
}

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

// Validate checks what every stored version satisfies: a valid spec with no
// variables and no environment, and a source file name with no folder and
// a source of at most MaxWorkflowSource bytes, given together.
func (wv *WorkflowVersion) Validate() error {
	var v validator
	if len(wv.Spec.Env) > 0 {
		v.add("spec.env", "a published version holds no variables")
	}
	if wv.Spec.Environment != nil {
		v.add("spec.environment", "a published version holds no environment")
	}
	if wv.SourceName != "" && (path.Base(wv.SourceName) != wv.SourceName || wv.SourceName == "." || wv.SourceName == "..") {
		v.add("sourceName", "sourceName is a file name, with no folder")
	}
	v.maxLen("sourceName", wv.SourceName, 255)
	if len(wv.Source) > MaxWorkflowSource {
		v.add("source", fmt.Sprintf("source must be at most %d bytes", MaxWorkflowSource))
	}
	if (wv.SourceName == "") != (wv.Spec.Source.Path == "") {
		v.add("sourceName", "sourceName is set exactly when spec.source.path is")
	}
	v.maxLen("notes", wv.Notes, 2000)
	return v.merge(wv.Spec.Validate())
}
