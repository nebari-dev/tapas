package tapas.job.repo_in_orgs_test

import data.tapas.job.repo_in_orgs

call(tool, arguments) := {
	"where": {"connector": "github", "tool": tool, "mode": "write"},
	"what": {"arguments": arguments},
}

denied(tool, arguments) if {
	count(repo_in_orgs.deny) > 0 with input as call(tool, arguments)
		with data.params as {"tool": concat("__", ["github", tool]), "orgs": ["nebari-dev", "openteams-ai"]}
}

test_a_repo_in_an_org_is_allowed if {
	not denied("create_branch", {"owner": "nebari-dev", "repo": "tapas", "branch": "b"})
	not denied("create_branch", {"owner": "Nebari-Dev", "repo": "tapas", "branch": "b"})
}

test_names_match_whole if {
	denied("create_branch", {"owner": "nebari-dev-evil", "repo": "tapas", "branch": "b"})
	denied("create_branch", {"owner": "nebari-dev/../x", "repo": "tapas", "branch": "b"})
	denied("create_branch", {"owner": "nebari-dev", "repo": "../x", "branch": "b"})
}

test_a_fork_needs_an_org if {
	denied("fork_repository", {"owner": "nebari-dev", "repo": "tapas"})
	denied("fork_repository", {"owner": "nebari-dev", "repo": "tapas", "organization": "someone"})
	not denied("fork_repository", {"owner": "nebari-dev", "repo": "tapas", "organization": "openteams-ai"})
}

test_a_head_from_a_fork_outside_is_denied if {
	denied("create_pull_request", {"owner": "nebari-dev", "repo": "tapas", "base": "main", "head": "someone:fix", "title": "t"})
	not denied("create_pull_request", {"owner": "nebari-dev", "repo": "tapas", "base": "main", "head": "fix", "title": "t", "reviewers": ["someone"]})
}

test_a_parent_outside_is_denied if {
	denied("issue_write", {"owner": "nebari-dev", "repo": "tapas", "method": "create", "parent_owner": "someone", "parent_repo": "x"})
}

test_an_optional_repo if {
	not denied("list_issue_types", {"owner": "nebari-dev"})
	denied("list_issue_types", {"owner": "someone"})
}

test_an_unknown_argument_is_denied if {
	denied("create_branch", {"owner": "nebari-dev", "repo": "tapas", "branch": "b", "org": "someone"})
}

test_adding_a_sub_issue_is_denied if {
	denied("sub_issue_write", {"owner": "nebari-dev", "repo": "tapas", "issue_number": 1, "sub_issue_id": 9, "method": "add"})
	denied("sub_issue_write", {"owner": "nebari-dev", "repo": "tapas", "issue_number": 1, "sub_issue_id": 9, "method": "ADD"})
	not denied("sub_issue_write", {"owner": "nebari-dev", "repo": "tapas", "issue_number": 1, "sub_issue_id": 9, "method": "remove"})
	not denied("sub_issue_write", {"owner": "nebari-dev", "repo": "tapas", "issue_number": 1, "sub_issue_id": 9, "method": "reprioritize"})
}

sub_issue(method) := {"owner": "nebari-dev", "repo": "tapas", "issue_number": 1, "sub_issue_id": 9, "method": method}

test_sub_issue_methods_are_an_allow_list if {
	denied("sub_issue_write", sub_issue(" add"))
	denied("sub_issue_write", sub_issue("add "))
	denied("sub_issue_write", sub_issue(null))
	denied("sub_issue_write", sub_issue(1))
	denied("sub_issue_write", sub_issue(["add"]))
	denied("sub_issue_write", sub_issue(" remove"))
	denied("sub_issue_write", {"owner": "nebari-dev", "repo": "tapas", "issue_number": 1, "sub_issue_id": 9})
	not denied("sub_issue_write", sub_issue("Remove"))
	not denied("sub_issue_write", sub_issue("REPRIORITIZE"))
}

test_a_base_from_another_owner_is_denied if {
	denied("create_pull_request", {"owner": "nebari-dev", "repo": "tapas", "base": "evil:main", "head": "fix", "title": "t"})
	not denied("create_pull_request", {"owner": "nebari-dev", "repo": "tapas", "base": "openteams-ai:main", "head": "fix", "title": "t"})
	denied("create_pull_request", {"owner": "nebari-dev", "repo": "tapas", "base": ":main", "head": "fix", "title": "t"})
	not denied("create_pull_request", {"owner": "nebari-dev", "repo": "tapas", "base": "main", "head": "fix", "title": "t"})
	denied("update_pull_request", {"owner": "nebari-dev", "repo": "tapas", "pullNumber": 1, "base": "evil:main"})
	not denied("update_pull_request", {"owner": "nebari-dev", "repo": "tapas", "pullNumber": 1, "base": "nebari-dev:main"})
}
