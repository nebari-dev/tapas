package tapas.rules.email_test

import data.tapas.rules.email

send := {
	"checkpoint": "tool_call",
	"phase": "propose",
	"who": {"person": "alice@example.com", "groups": []},
	"where": {"connector": "gmail", "tool": "send_message", "mode": "write"},
	"what": {"arguments": {"to": ["bob@example.com"], "subject": "Hi"}},
	"findings": [],
}

# tool(name, args) is a person's call of the Gmail tool name with args (in
# place of send's, not merged into them).
tool(name, args) := object.union(json.remove(send, ["what"]), {"where": {"connector": "gmail", "tool": name, "mode": "write"}, "what": {"arguments": args}})

# job(name, args) is a job's call of the Gmail tool name with args, as the
# broker asks it: phase apply, no approval, the grant with the owner's email
# as it was copied at approval, the job and the run.
job(name, args) := object.union(tool(name, args), {
	"phase": "apply",
	"who": {"person": "alice@example.com", "email": "alice@example.com", "groups": []},
	"agent": {"name": "helper", "app": "helper-1", "token": "t-job"},
	"grant": {"plan": "p-1", "by": "alice@example.com"},
	"job": {"name": "digest", "id": "j-1"},
	"run": {"id": "r-1", "trigger": "schedule", "calls": 0},
})

owner := ["alice@example.com"]

# denied(call) holds when the job rule denies call and nothing asks for
# approval, so the job is told why.
denied(call) if {
	some d in email.deny with input as call
	d.title == "A job's mail goes only to its owner"
	count(email.require_approval) == 0 with input as call
}

# allowed(call) holds when no rule in the file objects to call.
allowed(call) if {
	count(email.deny) == 0 with input as call
	count(email.require_approval) == 0 with input as call
}

test_a_send_needs_approval if {
	some d in email.require_approval with input as send
	d.title == "Email sends need approval"
}

test_a_reply_and_a_forward_need_approval if {
	every name in ["reply", "forward"] {
		count(email.require_approval) == 1 with input as tool(name, {"messageId": "m-1", "to": ["bob@example.com"]})
	}
}

test_an_approved_send_goes_ahead if {
	count(email.require_approval) == 0 with input as object.union(send, {"phase": "apply", "approval": {"plan": "p-1", "by": "alice@example.com"}})
}

test_reading_mail_needs_no_approval if {
	count(email.require_approval) == 0 with input as object.union(send, {"where": {"connector": "gmail", "tool": "search_threads", "mode": "read"}})
}

test_a_persons_draft_is_left_alone if {
	every name in ["create_draft", "update_draft"] {
		allowed(tool(name, {"draftId": "d-1", "to": ["bob@example.com"]}))
	}
}

test_a_persons_send_is_not_held_to_the_owner if {
	count(email.deny) == 0 with input as send
}

test_a_jobs_send_to_its_owner_goes_ahead if {
	allowed(job("send_message", {"to": owner, "cc": owner, "bcc": owner, "subject": "Digest"}))
}

test_a_jobs_reply_to_its_owner_goes_ahead if {
	allowed(job("reply", {"messageId": "m-1", "to": owner, "cc": owner, "replyAll": false}))
}

test_a_jobs_forward_to_its_owner_goes_ahead if {
	allowed(job("forward", {"messageId": "m-1", "to": owner}))
}

test_a_jobs_drafts_to_its_owner_go_ahead if {
	allowed(job("create_draft", {"to": owner}))
	allowed(job("update_draft", {"draftId": "d-1", "to": owner, "cc": owner}))
}

test_a_jobs_draft_may_leave_recipients_out if {
	allowed(job("update_draft", {"draftId": "d-1", "body": "New text"}))
}

# addressed is the tools the job rule covers, and ok(name) a call of each
# that the rule lets through: owner-only, with the arguments the tool needs.
addressed := ["send_message", "reply", "forward", "create_draft", "update_draft"]

ok("send_message") := {"to": owner}

ok("reply") := {"messageId": "m-1", "to": owner, "cc": owner}

ok("forward") := {"messageId": "m-1", "to": owner}

ok("create_draft") := {"to": owner}

ok("update_draft") := {"draftId": "d-1", "to": owner}

test_each_tools_owner_only_call_goes_ahead if {
	every name in addressed {
		allowed(job(name, ok(name)))
	}
}

test_a_job_may_not_address_someone_else_in_to if {
	every name in addressed {
		denied(job(name, object.union(ok(name), {"to": ["alice@example.com", "bob@example.com"]})))
	}
}

test_a_job_may_not_address_someone_else_in_cc if {
	every name in addressed {
		denied(job(name, object.union(ok(name), {"cc": ["bob@example.com"]})))
	}
}

test_a_job_may_not_address_someone_else_in_bcc if {
	every name in addressed {
		denied(job(name, object.union(ok(name), {"bcc": ["bob@example.com"]})))
	}
}

test_a_job_may_not_name_a_recipient_under_replyTo if {
	every name in addressed {
		denied(job(name, object.union(ok(name), {"replyTo": ["bob@example.com"]})))
	}
}

test_a_job_may_not_name_a_recipient_under_To if {
	every name in addressed {
		denied(job(name, object.union(ok(name), {"To": ["bob@example.com"]})))
	}
}

# unknown(name) is an argument the tool does not take, though a name like
# it is real elsewhere: an alias, or another tool's argument.
unknown("send_message") := {"draft_id": "d-1"}

unknown("reply") := {"reply_all": true}

unknown("forward") := {"body": "FYI"}

unknown("create_draft") := {"draftId": "d-1"}

unknown("update_draft") := {"includeSignature": true}

test_a_job_may_not_pass_an_argument_the_tool_does_not_take if {
	every name in addressed {
		denied(job(name, object.union(ok(name), unknown(name))))
	}
}

test_a_persons_call_may_pass_any_argument if {
	every name in addressed {
		count(email.deny) == 0 with input as tool(name, object.union(ok(name), unknown(name)))
	}
}

test_a_job_may_not_send_a_draft if {
	denied(job("send_message", {"draftId": "d-1"}))
	denied(job("send_message", {"draftId": "d-1", "to": owner}))
}

test_a_jobs_reply_and_forward_need_a_to if {
	every name in ["reply", "forward"] {
		denied(job(name, {"messageId": "m-1", "cc": owner}))
		denied(job(name, {"messageId": "m-1", "to": [], "cc": owner}))
	}
}

test_a_jobs_reply_needs_a_cc if {
	denied(job("reply", {"messageId": "m-1", "to": owner}))
	denied(job("reply", {"messageId": "m-1", "to": owner, "cc": []}))
}

test_a_jobs_reply_may_not_reply_to_all if {
	denied(job("reply", {"messageId": "m-1", "to": owner, "cc": owner, "replyAll": true}))
}

test_a_job_whose_owner_has_no_email_sends_nothing if {
	denied(json.remove(job("send_message", {}), ["who/email"]))
	denied(json.remove(job("send_message", {"to": [""]}), ["who/email"]))
}

test_a_recipient_that_is_not_a_list_denies if {
	denied(job("send_message", {"to": "alice@example.com"}))
}

test_an_owners_address_in_other_case_goes_ahead if {
	allowed(job("send_message", {"to": ["Alice@Example.com"], "cc": ["ALICE@example.com"]}))
}

test_an_address_with_a_display_name_denies if {
	denied(job("send_message", {"to": ["Alice <alice@example.com>"]}))
}

test_an_address_that_is_not_a_string_denies if {
	denied(job("send_message", {"to": ["alice@example.com", null]}))
}

test_a_jobs_other_gmail_calls_are_left_alone if {
	allowed(job("trash_message", {"messageId": "m-1"}))
}
