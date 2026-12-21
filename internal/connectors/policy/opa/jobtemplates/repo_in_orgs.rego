# The job rule template repo-in-orgs (Q54, Q68, Q72, Q73): every
# repository and owner the guarded GitHub tool names is in one of the
# given organisations. Logins are compared without case, ASCII only, and
# by whole name. It fails closed: anything it cannot read as such a name
# is denied.
#
# Parameters, in data.params: tool, the guarded tool's full call name;
# orgs, the logins the tool may name.
package tapas.job.repo_in_orgs

# arguments is every argument each covered tool takes, as the live GitHub
# connector lists it (spec checks file, C1, Tables A and B).
# policy.JobTemplates lists the same; a test keeps them equal.
arguments := {
	"add_comment_to_pending_review": {"body", "line", "owner", "path", "pullNumber", "repo", "side", "startLine", "startSide", "subjectType"},
	"add_issue_comment": {"body", "comment_id", "issue_number", "owner", "reaction", "repo"},
	"add_reply_to_pull_request_comment": {"body", "commentId", "owner", "pullNumber", "reaction", "repo"},
	"assign_copilot_to_issue": {"base_ref", "custom_instructions", "issue_number", "owner", "repo"},
	"create_branch": {"branch", "from_branch", "owner", "repo"},
	"create_or_update_file": {"allow_symlink_write", "branch", "content", "message", "owner", "path", "repo", "sha"},
	"create_pull_request": {"base", "body", "draft", "head", "maintainer_can_modify", "owner", "repo", "reviewers", "title"},
	"create_pull_request_with_copilot": {"base_ref", "owner", "problem_statement", "repo", "title"},
	"delete_file": {"branch", "message", "owner", "path", "repo"},
	"delete_repository": {"owner", "repo"},
	"fork_repository": {"organization", "owner", "repo"},
	"get_commit": {"detail", "owner", "page", "perPage", "repo", "sha"},
	"get_copilot_job_status": {"id", "owner", "repo"},
	"get_file_contents": {"fields", "owner", "path", "ref", "repo", "sha"},
	"get_label": {"name", "owner", "repo"},
	"get_latest_release": {"owner", "repo"},
	"get_release_by_tag": {"owner", "repo", "tag"},
	"get_tag": {"owner", "repo", "tag"},
	"issue_read": {"issue_number", "method", "owner", "page", "perPage", "repo"},
	"issue_write": {"assignees", "body", "duplicate_of", "issue_fields", "issue_number", "labels", "method", "milestone", "owner", "parent_issue_number", "parent_owner", "parent_repo", "repo", "state", "state_reason", "title", "type"},
	"list_branches": {"owner", "page", "perPage", "repo"},
	"list_commits": {"author", "fields", "owner", "page", "path", "perPage", "repo", "sha", "since", "until"},
	"list_issues": {"after", "direction", "field_filters", "fields", "labels", "orderBy", "owner", "perPage", "repo", "since", "state"},
	"list_pull_requests": {"base", "direction", "fields", "head", "owner", "page", "perPage", "repo", "sort", "state"},
	"list_releases": {"fields", "owner", "page", "perPage", "repo"},
	"list_repository_collaborators": {"affiliation", "owner", "page", "perPage", "repo"},
	"list_tags": {"owner", "page", "perPage", "repo"},
	"merge_pull_request": {"commit_message", "commit_title", "expectedHeadSha", "merge_method", "owner", "pullNumber", "repo"},
	"pull_request_read": {"after", "method", "owner", "page", "perPage", "pullNumber", "repo"},
	"pull_request_review_write": {"body", "commitID", "event", "method", "owner", "pullNumber", "repo", "resolutionReason", "threadId"},
	"push_files": {"branch", "files", "message", "owner", "repo"},
	"request_copilot_review": {"owner", "pullNumber", "repo"},
	"run_secret_scanning": {"files", "owner", "repo"},
	"sub_issue_write": {"after_id", "before_id", "issue_number", "method", "owner", "replace_parent", "repo", "sub_issue_id"},
	"update_issue_comment": {"body", "comment_id", "owner", "repo"},
	"update_pull_request": {"base", "body", "draft", "maintainer_can_modify", "owner", "pullNumber", "repo", "reviewers", "state", "title"},
	"update_pull_request_branch": {"expectedHeadSha", "owner", "pullNumber", "repo"},
	"list_issue_fields": {"owner", "repo"},
	"list_issue_types": {"owner", "repo"},
	"ui_get": {"method", "owner", "repo"},
}

# applies holds for a call of the guarded tool.
applies if data.params.tool == concat("__", [input.where.connector, input.where.tool])

args := input.what.arguments

# orgs is the logins of the parameter, lower-cased.
orgs := {lower(o) | some o in data.params.orgs; login(o)}

# METADATA
# title: Only arguments the rule knows
# description: The call passed an argument this job rule does not know for the tool, so it cannot tell which repository it names
deny contains rego.metadata.rule() if {
	applies
	some key, _ in args
	not known(key)
}

known(key) if key in arguments[input.where.tool]

# METADATA
# title: The owner is one of the organisations
# description: The call names a repository owner outside the organisations this job may use
deny contains rego.metadata.rule() if {
	applies
	not in_orgs(object.get(args, "owner", null))
}

# METADATA
# title: The repository is named plainly
# description: The call names a repository that could not be read as one plain repository name
deny contains rego.metadata.rule() if {
	applies
	some field in ["repo", "parent_repo"]
	field in object.keys(args)
	not repo_name(args[field])
}

# Every Table A tool requires repo; only the Table B ones may leave it out.

# METADATA
# title: The repository is named
# description: The call names no repository
deny contains rego.metadata.rule() if {
	applies
	not input.where.tool in {"list_issue_fields", "list_issue_types", "ui_get"}
	not "repo" in object.keys(args)
}

# METADATA
# title: The parent issue is in one of the organisations
# description: The call names a parent issue's owner outside the organisations this job may use
deny contains rego.metadata.rule() if {
	applies
	"parent_owner" in object.keys(args)
	not in_orgs(args.parent_owner)
}

# METADATA
# title: A fork goes to one of the organisations
# description: A fork without an organization goes to a personal account, so a job's fork must name one of the organisations it may use
deny contains rego.metadata.rule() if {
	applies
	input.where.tool == "fork_repository"
	not in_orgs(object.get(args, "organization", null))
}

# METADATA
# title: A head branch from a fork is in one of the organisations
# description: The call names a head of the form owner:branch whose owner is outside the organisations this job may use
deny contains rego.metadata.rule() if {
	applies
	"head" in object.keys(args)
	not head_inside(args.head)
}

# METADATA
# title: A base branch from another repository is in one of the organisations
# description: The call names a base of the form owner:branch whose owner is outside the organisations this job may use
deny contains rego.metadata.rule() if {
	applies
	input.where.tool in {"create_pull_request", "update_pull_request"}
	"base" in object.keys(args)
	not head_inside(args.base)
}

# sub_issue_id is a global issue id the rule cannot resolve to a
# repository, so adding a sub-issue is refused (Q78). Only remove and
# reprioritize, which act on the parent's own sub-issues, are allowed:
# any other method, a missing one or one that is not a string denies.

# METADATA
# title: A job does not add sub-issues
# description: Adding a sub-issue names it by a global id, which may belong to a repository outside the organisations this job may use, so a job may only remove or reprioritize sub-issues
deny contains rego.metadata.rule() if {
	applies
	input.where.tool == "sub_issue_write"
	not sub_issue_method_allowed
}

sub_issue_method_allowed if {
	is_string(args.method)
	lower(args.method) in {"remove", "reprioritize"}
}

# head_inside holds for a branch, or for owner:branch with the owner in
# orgs. It reads a head, and a pull request's base, the same way.
head_inside(head) if {
	is_string(head)
	not contains(head, ":")
}

head_inside(head) if {
	is_string(head)
	in_orgs(split(head, ":")[0])
}

in_orgs(name) if {
	login(name)
	lower(name) in orgs
}

# login holds for a GitHub login: ASCII letters, digits and inner hyphens,
# at most 39 characters.
login(name) if {
	is_string(name)
	regex.match(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`, name)
}

# repo_name holds for one repository name: ASCII letters, digits, ., - and
# _, and not . or .. alone.
repo_name(name) if {
	is_string(name)
	regex.match(`^[A-Za-z0-9._-]{1,100}$`, name)
	not name in {".", ".."}
}
