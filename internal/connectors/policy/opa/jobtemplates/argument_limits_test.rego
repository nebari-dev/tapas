package tapas.job.argument_limits_test

import data.tapas.job.argument_limits

params := {
	"tool": "slack__post",
	"arguments": ["channel", "to", "text"],
	"limits": [
		{"argument": "channel", "oneOf": ["C1", "C2"]},
		{"argument": "to", "isOwner": true, "list": true},
	],
}

call(arguments) := {
	"who": {"person": "alice", "email": "alice@example.com", "groups": []},
	"where": {"connector": "slack", "tool": "post", "mode": "write"},
	"what": {"arguments": arguments},
}

denied(arguments) if {
	count(argument_limits.deny) > 0 with input as call(arguments) with data.params as params
}

test_inside_the_limits_is_allowed if {
	not denied({"channel": "C2", "to": ["alice@example.com"], "text": "hi"})
}

test_outside_a_limit_is_denied if {
	denied({"channel": "C3", "to": ["alice@example.com"]})
	denied({"channel": "C1", "to": ["bob@example.com"]})
	denied({"channel": "c1", "to": ["alice@example.com"]})
}

test_a_left_out_argument_is_denied if {
	denied({"to": ["alice@example.com"]})
	denied({"channel": "C1"})
}

test_a_shape_other_than_approved_is_denied if {
	denied({"channel": ["C1"], "to": ["alice@example.com"]})
	denied({"channel": "C1", "to": "alice@example.com"})
	denied({"channel": "C1", "to": []})
}

test_an_unknown_argument_is_denied if {
	denied({"channel": "C1", "to": ["alice@example.com"], "cc": ["bob@example.com"]})
}

test_another_tool_is_not_guarded if {
	count(argument_limits.deny) == 0 with input as call({"channel": "C9"}) with data.params as object.union(params, {"tool": "slack__other"})
}
