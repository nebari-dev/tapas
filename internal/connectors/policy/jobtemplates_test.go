package policy_test

import (
	"slices"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors/policy"
)

func template(t *testing.T, id string) policy.JobTemplate {
	t.Helper()
	for _, tpl := range policy.JobTemplates() {
		if tpl.ID == id {
			return tpl
		}
	}
	t.Fatalf("no template %q", id)
	return policy.JobTemplate{}
}

func covered(tpl policy.JobTemplate, catalog, tool string) (policy.TemplateTool, bool) {
	for _, c := range tpl.Covers {
		if c.Catalog == catalog && c.Tool == tool {
			return c, true
		}
	}
	return policy.TemplateTool{}, false
}

// Tapas ships exactly the four templates, each with its parameters
// documented, in a fixed order: the three it shipped first keep their ids.
func TestJobTemplatesAreTheBuiltIns(t *testing.T) {
	for _, tc := range []struct {
		id     string
		params []string
		covers int
	}{
		{policy.TemplateRecipientIsOwner, []string{"tool"}, 5},
		{policy.TemplateRepoInOrgs, []string{"tool", "orgs"}, 40},
		{policy.TemplateMaxCallsPerRun, []string{"tool", "n"}, 0},
		{policy.TemplateArgumentLimits, []string{"tool", "arguments", "limits"}, 0},
	} {
		t.Run(tc.id, func(t *testing.T) {
			tpl := template(t, tc.id)
			var names []string
			for _, p := range tpl.Params {
				if p.Doc == "" {
					t.Errorf("parameter %s has no doc", p.Name)
				}
				names = append(names, p.Name)
			}
			if !slices.Equal(names, tc.params) {
				t.Errorf("params %v, want %v", names, tc.params)
			}
			if len(tpl.Covers) != tc.covers {
				t.Errorf("covers %d tools, want %d", len(tpl.Covers), tc.covers)
			}
		})
	}
	var ids []string
	for _, tpl := range policy.JobTemplates() {
		ids = append(ids, tpl.ID)
	}
	if want := []string{"recipient-is-owner", "repo-in-orgs", "max-calls-per-run", "argument-limits"}; !slices.Equal(ids, want) {
		t.Fatalf("ids %v, want %v", ids, want)
	}
}

// The tools a template covers and the arguments it knows are the live
// connectors' (checks file C1), copied exactly: these rows pin a sample of
// them, the Gmail ones whole.
func TestJobTemplatesKnowTheLiveToolShapes(t *testing.T) {
	for _, tc := range []struct {
		template, catalog, tool string
		want                    []string // nil: not covered
	}{
		{policy.TemplateRecipientIsOwner, "google-gmail", "send_message", []string{"attachments", "bcc", "body", "cc", "draftId", "htmlBody", "includeSignature", "replyThreadId", "replyToMessageId", "subject", "to"}},
		{policy.TemplateRecipientIsOwner, "google-gmail", "reply", []string{"attachments", "bcc", "body", "cc", "htmlBody", "includeSignature", "messageId", "replyAll", "to"}},
		{policy.TemplateRecipientIsOwner, "google-gmail", "forward", []string{"attachments", "bcc", "cc", "forwardText", "htmlBody", "includeSignature", "messageId", "to"}},
		{policy.TemplateRecipientIsOwner, "google-gmail", "create_draft", []string{"attachments", "bcc", "body", "cc", "htmlBody", "includeSignature", "replyToMessageId", "subject", "to"}},
		{policy.TemplateRecipientIsOwner, "google-gmail", "update_draft", []string{"attachments", "bcc", "body", "cc", "draftId", "htmlBody", "subject", "to"}},
		{policy.TemplateRecipientIsOwner, "google-gmail", "get_message", nil},
		{policy.TemplateRecipientIsOwner, "github", "send_message", nil},
		{policy.TemplateRepoInOrgs, "github", "create_pull_request", []string{"base", "body", "draft", "head", "maintainer_can_modify", "owner", "repo", "reviewers", "title"}},
		{policy.TemplateRepoInOrgs, "github", "issue_write", []string{"assignees", "body", "duplicate_of", "issue_fields", "issue_number", "labels", "method", "milestone", "owner", "parent_issue_number", "parent_owner", "parent_repo", "repo", "state", "state_reason", "title", "type"}},
		{policy.TemplateRepoInOrgs, "github", "fork_repository", []string{"organization", "owner", "repo"}},
		{policy.TemplateRepoInOrgs, "github", "list_pull_requests", []string{"base", "direction", "fields", "head", "owner", "page", "perPage", "repo", "sort", "state"}},
		{policy.TemplateRepoInOrgs, "github", "list_issue_fields", []string{"owner", "repo"}},
		{policy.TemplateRepoInOrgs, "github", "list_issue_types", []string{"owner", "repo"}},
		{policy.TemplateRepoInOrgs, "github", "ui_get", []string{"method", "owner", "repo"}},
		{policy.TemplateRepoInOrgs, "github", "search_issues", nil},
		{policy.TemplateRepoInOrgs, "github", "search_code", nil},
		{policy.TemplateRepoInOrgs, "github", "create_repository", nil},
		{policy.TemplateRepoInOrgs, "github", "get_me", nil},
		{policy.TemplateRepoInOrgs, "google-gmail", "create_pull_request", nil},
	} {
		t.Run(tc.template+" "+tc.catalog+" "+tc.tool, func(t *testing.T) {
			got, ok := covered(template(t, tc.template), tc.catalog, tc.tool)
			switch {
			case tc.want == nil && ok:
				t.Fatalf("covers it with %v", got.Arguments)
			case tc.want != nil && !ok:
				t.Fatal("not covered")
			case tc.want != nil && !slices.Equal(got.Arguments, tc.want):
				t.Fatalf("arguments %v, want %v", got.Arguments, tc.want)
			}
		})
	}
}

// Every tool repo-in-orgs covers takes owner and repo; every covered
// tool's arguments are sorted and listed once; no tool is covered twice.
func TestJobTemplatesCoversAreWellFormed(t *testing.T) {
	for _, tpl := range policy.JobTemplates() {
		seen := map[string]bool{}
		for _, c := range tpl.Covers {
			k := c.Catalog + "/" + c.Tool
			if seen[k] {
				t.Errorf("%s covers %s twice", tpl.ID, k)
			}
			seen[k] = true
			if !slices.IsSorted(c.Arguments) || len(slices.Compact(slices.Clone(c.Arguments))) != len(c.Arguments) {
				t.Errorf("%s %s: arguments not sorted and unique: %v", tpl.ID, k, c.Arguments)
			}
			if tpl.ID == policy.TemplateRepoInOrgs && (!slices.Contains(c.Arguments, "owner") || !slices.Contains(c.Arguments, "repo")) {
				t.Errorf("%s %s lacks owner or repo", tpl.ID, k)
			}
		}
	}
}

// A caller that changes what JobTemplates returned changes nothing for the
// next caller.
func TestJobTemplatesReturnsACopy(t *testing.T) {
	first := policy.JobTemplates()
	first[0].ID = "changed"
	first[1].Covers[0].Arguments[0] = "changed"
	first[1].Params[0].Name = "changed"
	again := policy.JobTemplates()
	if again[0].ID != policy.TemplateRecipientIsOwner || again[1].Covers[0].Arguments[0] == "changed" || again[1].Params[0].Name != "tool" {
		t.Fatalf("a change leaked: %+v", again[:2])
	}
}
