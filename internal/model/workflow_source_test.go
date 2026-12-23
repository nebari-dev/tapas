package model_test

import (
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
)

// An imported workflow names where it comes from, and each version the
// commit or digest it was taken at; one published from a home names none.
func TestWorkflowSourceAndRevision(t *testing.T) {
	sha := strings.Repeat("a", 40)
	digest := "sha256:" + strings.Repeat("b", 64)
	for _, c := range []struct {
		name   string
		source model.WorkflowSource
		rev    string
		ok     bool
	}{
		{"home", model.WorkflowSource{}, "", true},
		{"home with a revision", model.WorkflowSource{}, sha, false},
		{"git", model.WorkflowSource{Kind: model.WorkflowSourceGit, URL: "https://code.example.com/a/b", Path: "flows/x"}, sha, true},
		{"git short sha", model.WorkflowSource{Kind: model.WorkflowSourceGit, URL: "https://code.example.com/a/b"}, "abc123", false},
		{"git over http", model.WorkflowSource{Kind: model.WorkflowSourceGit, URL: "http://code.example.com/a/b"}, sha, false},
		{"oci", model.WorkflowSource{Kind: model.WorkflowSourceOCI, URL: "registry.example.com/flows/report"}, digest, true},
		{"oci by sha", model.WorkflowSource{Kind: model.WorkflowSourceOCI, URL: "registry.example.com/flows/report"}, sha, false},
		{"other kind", model.WorkflowSource{Kind: "svn", URL: "https://code.example.com/a"}, "", false},
	} {
		w := model.Workflow{Publisher: "alice", Name: "report", Description: "Reports.", Source: c.source}
		err := w.Validate()
		if err == nil {
			err = c.source.ValidateRevision(c.rev)
		}
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
