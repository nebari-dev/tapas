package policy

import "slices"

// The built-in job rule templates' ids.
const (
	TemplateRecipientIsOwner = "recipient-is-owner"
	TemplateRepoInOrgs       = "repo-in-orgs"
	TemplateMaxCallsPerRun   = "max-calls-per-run"
	TemplateArgumentLimits   = "argument-limits"
)

// JobTemplates is the built-in job rule templates (Q54, Q62), in a fixed
// order. argument-limits reads the arguments its use names, of any tool,
// so it covers none by name: Describe checks them against the tool's listed
// input schema. The tools each covers, with every argument of each, are the live
// connectors' as checked on 2026-12-08 (spec checks file, C1); an argument
// added upstream is unknown, so it fails closed until Tapas ships the new
// shape. Each call returns its own copy.
func JobTemplates() []JobTemplate {
	out := slices.Clone(jobTemplates)
	for i, t := range out {
		out[i].Params = slices.Clone(t.Params)
		out[i].Covers = slices.Clone(t.Covers)
		for j, c := range out[i].Covers {
			out[i].Covers[j].Arguments = slices.Clone(c.Arguments)
		}
	}
	return out
}

const toolDoc = "The tool the rule guards, by its full call name <slug>__<tool>, as on the job's call list."

var jobTemplates = []JobTemplate{
	{
		ID:     TemplateRecipientIsOwner,
		Params: []TemplateParam{{Name: "tool", Doc: toolDoc}},
		// Q68 as amended by Q71: the Gmail tools that send mail or set a
		// draft's recipients.
		Covers: []TemplateTool{
			{"google-gmail", "send_message", []string{"attachments", "bcc", "body", "cc", "draftId", "htmlBody", "includeSignature", "replyThreadId", "replyToMessageId", "subject", "to"}},
			{"google-gmail", "reply", []string{"attachments", "bcc", "body", "cc", "htmlBody", "includeSignature", "messageId", "replyAll", "to"}},
			{"google-gmail", "forward", []string{"attachments", "bcc", "cc", "forwardText", "htmlBody", "includeSignature", "messageId", "to"}},
			{"google-gmail", "create_draft", []string{"attachments", "bcc", "body", "cc", "htmlBody", "includeSignature", "replyToMessageId", "subject", "to"}},
			{"google-gmail", "update_draft", []string{"attachments", "bcc", "body", "cc", "draftId", "htmlBody", "subject", "to"}},
		},
	},
	{
		ID: TemplateRepoInOrgs,
		Params: []TemplateParam{
			{Name: "tool", Doc: toolDoc},
			{Name: "orgs", Doc: "The GitHub organisations or accounts the tool may name, by login; at least one."},
		},
		// The GitHub tools that take a repository as separate owner and
		// repo (C1 Table A, 37 tools), then the three whose repo is
		// optional (Table B, Q73). Search tools are left out: their query
		// can name any repository.
		Covers: []TemplateTool{
			{"github", "add_comment_to_pending_review", []string{"body", "line", "owner", "path", "pullNumber", "repo", "side", "startLine", "startSide", "subjectType"}},
			{"github", "add_issue_comment", []string{"body", "comment_id", "issue_number", "owner", "reaction", "repo"}},
			{"github", "add_reply_to_pull_request_comment", []string{"body", "commentId", "owner", "pullNumber", "reaction", "repo"}},
			{"github", "assign_copilot_to_issue", []string{"base_ref", "custom_instructions", "issue_number", "owner", "repo"}},
			{"github", "create_branch", []string{"branch", "from_branch", "owner", "repo"}},
			{"github", "create_or_update_file", []string{"allow_symlink_write", "branch", "content", "message", "owner", "path", "repo", "sha"}},
			{"github", "create_pull_request", []string{"base", "body", "draft", "head", "maintainer_can_modify", "owner", "repo", "reviewers", "title"}},
			{"github", "create_pull_request_with_copilot", []string{"base_ref", "owner", "problem_statement", "repo", "title"}},
			{"github", "delete_file", []string{"branch", "message", "owner", "path", "repo"}},
			{"github", "delete_repository", []string{"owner", "repo"}},
			{"github", "fork_repository", []string{"organization", "owner", "repo"}},
			{"github", "get_commit", []string{"detail", "owner", "page", "perPage", "repo", "sha"}},
			{"github", "get_copilot_job_status", []string{"id", "owner", "repo"}},
			{"github", "get_file_contents", []string{"fields", "owner", "path", "ref", "repo", "sha"}},
			{"github", "get_label", []string{"name", "owner", "repo"}},
			{"github", "get_latest_release", []string{"owner", "repo"}},
			{"github", "get_release_by_tag", []string{"owner", "repo", "tag"}},
			{"github", "get_tag", []string{"owner", "repo", "tag"}},
			{"github", "issue_read", []string{"issue_number", "method", "owner", "page", "perPage", "repo"}},
			{"github", "issue_write", []string{"assignees", "body", "duplicate_of", "issue_fields", "issue_number", "labels", "method", "milestone", "owner", "parent_issue_number", "parent_owner", "parent_repo", "repo", "state", "state_reason", "title", "type"}},
			{"github", "list_branches", []string{"owner", "page", "perPage", "repo"}},
			{"github", "list_commits", []string{"author", "fields", "owner", "page", "path", "perPage", "repo", "sha", "since", "until"}},
			{"github", "list_issues", []string{"after", "direction", "field_filters", "fields", "labels", "orderBy", "owner", "perPage", "repo", "since", "state"}},
			{"github", "list_pull_requests", []string{"base", "direction", "fields", "head", "owner", "page", "perPage", "repo", "sort", "state"}},
			{"github", "list_releases", []string{"fields", "owner", "page", "perPage", "repo"}},
			{"github", "list_repository_collaborators", []string{"affiliation", "owner", "page", "perPage", "repo"}},
			{"github", "list_tags", []string{"owner", "page", "perPage", "repo"}},
			{"github", "merge_pull_request", []string{"commit_message", "commit_title", "expectedHeadSha", "merge_method", "owner", "pullNumber", "repo"}},
			{"github", "pull_request_read", []string{"after", "method", "owner", "page", "perPage", "pullNumber", "repo"}},
			{"github", "pull_request_review_write", []string{"body", "commitID", "event", "method", "owner", "pullNumber", "repo", "resolutionReason", "threadId"}},
			{"github", "push_files", []string{"branch", "files", "message", "owner", "repo"}},
			{"github", "request_copilot_review", []string{"owner", "pullNumber", "repo"}},
			{"github", "run_secret_scanning", []string{"files", "owner", "repo"}},
			{"github", "sub_issue_write", []string{"after_id", "before_id", "issue_number", "method", "owner", "replace_parent", "repo", "sub_issue_id"}},
			{"github", "update_issue_comment", []string{"body", "comment_id", "owner", "repo"}},
			{"github", "update_pull_request", []string{"base", "body", "draft", "maintainer_can_modify", "owner", "pullNumber", "repo", "reviewers", "state", "title"}},
			{"github", "update_pull_request_branch", []string{"expectedHeadSha", "owner", "pullNumber", "repo"}},
			{"github", "list_issue_fields", []string{"owner", "repo"}},
			{"github", "list_issue_types", []string{"owner", "repo"}},
			{"github", "ui_get", []string{"method", "owner", "repo"}},
		},
	},
	{
		ID: TemplateMaxCallsPerRun,
		Params: []TemplateParam{
			{Name: "tool", Doc: toolDoc},
			{Name: "n", Doc: "How many calls of the tool one run may make, over all its attempts; at least 1."},
		},
	},
	{
		ID: TemplateArgumentLimits,
		Params: []TemplateParam{
			{Name: "tool", Doc: toolDoc},
			{Name: "arguments", Doc: "Every argument the tool takes, by name, exactly as its input schema lists them; a call with any other is refused."},
			{Name: "limits", Doc: `One to eight limits, each on another argument: {"argument": name, then one of "equals": value, ` +
				`"oneOf": [values], or "isOwner": true}, with "list": true when the tool takes a list there (every item must then meet the limit). ` +
				`A value is a string, a whole number or true or false, of the argument's type; isOwner is the job owner's verified email address. ` +
				`Values are compared exactly; a call that leaves a limited argument out is refused.`},
		},
	},
}
