# The job rule template max-calls-per-run (Q54): one run of the job may
# make at most n calls of the guarded tool, over all its attempts. It reads
# no argument, so it may guard any tool. A call with no run, or n that is
# not a number, is denied.
#
# Parameters, in data.params: tool, the guarded tool's full call name; n,
# the most calls per run.
package tapas.job.max_calls_per_run

# applies holds for a call of the guarded tool.
applies if data.params.tool == concat("__", [input.where.connector, input.where.tool])

# METADATA
# title: At most n calls per run
# description: This run already made as many calls of the tool as the job's rule allows
deny contains rego.metadata.rule() if {
	applies
	not under_cap
}

under_cap if {
	is_number(data.params.n)
	input.run.calls < data.params.n
}
