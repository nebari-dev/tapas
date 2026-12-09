package tapas.job.max_calls_per_run_test

import data.tapas.job.max_calls_per_run

call(calls) := {
	"where": {"connector": "slack", "tool": "post", "mode": "write"},
	"what": {"arguments": {}},
	"run": {"id": "r-1", "trigger": "schedule", "calls": calls},
}

denied(calls) if {
	count(max_calls_per_run.deny) > 0 with input as call(calls) with data.params as {"tool": "slack__post", "n": 3}
}

test_below_n_is_allowed if {
	not denied(0)
	not denied(2)
}

test_n_is_denied if {
	denied(3)
	denied(4)
}

test_another_tool_is_not_capped if {
	count(max_calls_per_run.deny) == 0 with input as call(9) with data.params as {"tool": "slack__other", "n": 3}
}
