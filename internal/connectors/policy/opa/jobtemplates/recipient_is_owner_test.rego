package tapas.job.recipient_is_owner_test

import data.tapas.job.recipient_is_owner

params(tool) := {"tool": concat("__", ["gmail", tool])}

call(tool, arguments) := {
	"who": {"person": "alice", "email": "alice@example.com", "groups": []},
	"where": {"connector": "gmail", "tool": tool, "mode": "write"},
	"what": {"arguments": arguments},
}

denied(tool, arguments) if {
	count(recipient_is_owner.deny) > 0 with input as call(tool, arguments) with data.params as params(tool)
}

test_mail_to_the_owner_is_allowed if {
	not denied("send_message", {"to": ["alice@example.com"], "subject": "hi"})
}

test_to_someone_else_is_denied if {
	denied("send_message", {"to": ["bob@example.com"]})
}

test_cc_someone_else_is_denied if {
	denied("send_message", {"to": ["alice@example.com"], "cc": ["bob@example.com"]})
}

test_bcc_someone_else_is_denied if {
	denied("create_draft", {"to": ["alice@example.com"], "bcc": ["bob@example.com"]})
}

test_display_names_case_and_lists_are_read if {
	not denied("send_message", {"to": ["Alice <ALICE@example.com>, alice@Example.COM"]})
}

test_a_plain_display_name_and_a_bare_address_are_allowed if {
	not denied("send_message", {"to": ["Alice Smith <alice@example.com>"]})
	not denied("send_message", {"to": ["alice@example.com"]})
}

test_a_header_line_in_a_display_name_is_denied if {
	denied("send_message", {"to": ["X\r\nBcc: evil@evil.com\r\nX-A: <alice@example.com>"]})
}

test_a_group_in_a_display_name_is_denied if {
	denied("send_message", {"to": ["g: evil@evil.com; <alice@example.com>"]})
}

test_an_address_as_a_display_name_is_denied if {
	denied("send_message", {"to": ["evil@evil.com <alice@example.com>"]})
}

test_a_comment_in_a_display_name_is_denied if {
	denied("send_message", {"to": ["(evil@evil.com) <alice@example.com>"]})
}

test_a_quoted_display_name_is_denied if {
	denied("send_message", {"to": ["\"Alice\" <alice@example.com>"]})
}

test_only_ascii_spaces_are_trimmed if {
	not denied("send_message", {"to": [" alice@example.com"]})
	denied("send_message", {"to": ["alice@example.com\n"]})
	denied("send_message", {"to": ["alice@example.com\r\n"]})
	denied("send_message", {"to": ["A <alice@example.com\r\n>"]})
	denied("send_message", {"to": ["alice@example.com,\r\n alice@example.com"]})
	denied("send_message", {"to": ["\talice@example.com"]})
}

test_a_control_character_in_the_subject_is_denied if {
	not denied("send_message", {"to": ["alice@example.com"], "subject": "hi"})
	denied("send_message", {"to": ["alice@example.com"], "subject": "hi\r\nBcc: evil@x.org"})
	denied("send_message", {"to": ["alice@example.com"], "subject": "a\u007fb"})
}

test_a_subject_that_is_not_a_string_is_denied if {
	denied("send_message", {"to": ["alice@example.com"], "subject": ["hi\r\nBcc: evil@x.org"]})
	denied("send_message", {"to": ["alice@example.com"], "subject": null})
}

test_a_second_address_in_one_string_is_denied if {
	denied("send_message", {"to": ["alice@example.com, bob@example.com"]})
}

test_a_kelvin_sign_is_not_k if {
	count(recipient_is_owner.deny) > 0 with input as object.union(call("send_message", {"to": ["Kim@example.com"]}), {"who": {"person": "kim", "email": "kim@example.com", "groups": []}})
		with data.params as params("send_message")
}

test_an_unknown_argument_is_denied if {
	denied("send_message", {"to": ["alice@example.com"], "replyTo": ["bob@example.com"]})
}

test_a_sent_draft_is_denied if {
	denied("send_message", {"draftId": "d-1"})
}

test_a_reply_needs_to_and_cc_and_not_all if {
	not denied("reply", {"messageId": "m", "to": ["alice@example.com"], "cc": ["alice@example.com"]})
	denied("reply", {"messageId": "m", "cc": ["alice@example.com"]})
	denied("reply", {"messageId": "m", "to": ["alice@example.com"], "cc": []})
	denied("reply", {"messageId": "m", "to": ["alice@example.com"], "cc": ["alice@example.com"], "replyAll": true})
}

test_a_forward_needs_to if {
	not denied("forward", {"messageId": "m", "to": ["alice@example.com"]})
	denied("forward", {"messageId": "m", "to": []})
}

test_another_tool_is_not_guarded if {
	count(recipient_is_owner.deny) == 0 with input as call("send_message", {"to": ["bob@example.com"]}) with data.params as params("reply")
}
