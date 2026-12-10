package tapas.rules.frames_test

import data.tapas.rules.frames

update := {
	"checkpoint": "tool_call",
	"phase": "propose",
	"who": {"person": "alice@example.com", "groups": []},
	"agent": {"name": "helper", "app": "helper-1", "token": "t-1"},
	"where": {"connector": "frames", "tool": "update_frame", "mode": "write"},
	"what": {"arguments": {"id": "f-1", "body": "Use the Oxford comma."}},
	"findings": [],
}

approved(by) := object.union(update, {"phase": "apply", "approval": {"plan": "p-1", "by": by}})

test_a_change_needs_approval if {
	count(frames.require_approval) == 1 with input as update
}

test_a_create_needs_approval if {
	count(frames.require_approval) == 1 with input as object.union(update, {"where": {"connector": "frames", "tool": "create_frame", "mode": "write"}})
}

test_an_approved_change_goes_ahead if {
	count(frames.require_approval) == 0 with input as approved("alice@example.com")
}

test_reads_pass if {
	read := object.union(update, {"where": {"connector": "frames", "tool": "get_frame", "mode": "read"}})
	count(frames.require_approval) == 0 with input as read
}

# job(tool) is a job's call of a Frames tool under its grant, as the broker
# asks it: phase apply, no approval, the grant, the job and the run.
job(tool) := object.union(update, {
	"phase": "apply",
	"who": {"person": "alice@example.com", "email": "alice@example.com", "groups": []},
	"where": {"connector": "frames", "tool": tool, "mode": "write"},
	"grant": {"plan": "p-1", "by": "alice@example.com"},
	"job": {"name": "digest", "id": "j-1"},
	"run": {"id": "r-1", "trigger": "schedule", "calls": 0},
})

test_a_jobs_change_is_held_for_approval if {
	every tool in ["create_frame", "update_frame"] {
		count(frames.require_approval) == 1 with input as job(tool)
	}
}

test_a_jobs_read_passes if {
	read := object.union(job("get_frame"), {"phase": "read", "where": {"connector": "frames", "tool": "get_frame", "mode": "read"}})
	count(frames.require_approval) == 0 with input as read
}

test_a_change_with_neither_approval_nor_grant_needs_approval if {
	call := object.union(update, {"phase": "apply", "job": {"name": "digest", "id": "j-1"}})
	count(frames.require_approval) == 1 with input as call
}
