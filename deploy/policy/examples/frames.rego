package tapas.rules.frames

# write is the Frames tools that change context the whole organisation
# reads.
write := {"create_frame", "update_frame"}

# METADATA
# title: Frames changes need approval
# description: A Frame is shared context the whole organisation reads, so a person approves each change to one in the browser.
require_approval contains rego.metadata.rule() if {
	input.where.connector == "frames"
	input.where.tool in write
	not input.approval
}

# A job's call carries a grant in place of an approval, so the rule above
# asks for approval on every job's change to a Frame, and a job's call that
# asks for approval is refused: nobody is there to approve it. So no job
# changes Frames.
#
# To let jobs change Frames, replace the rule above with the one below. It
# adds "not input.grant": a job's create_frame or update_frame then goes
# ahead under its owner's one approval of the job's calls, for any Frame,
# with any content, on every run, without anyone seeing each change. Only
# the job's own rules (such as a cap on calls per run) and other org rules
# still limit it. A person's changes are still approved one by one.
#
# # METADATA
# # title: Frames changes need approval
# # description: A Frame is shared context the whole organisation reads, so a person approves each change to one in the browser.
# require_approval contains rego.metadata.rule() if {
# 	input.where.connector == "frames"
# 	input.where.tool in write
# 	not input.approval
# 	not input.grant
# }
