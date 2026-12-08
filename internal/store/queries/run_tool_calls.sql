-- A run's call of a connector tool that ended with an outcome: the first
-- adds the row, the next ones count it up.
-- name: CountRunToolCall :exec
INSERT INTO job_run_tool_calls (run_id, connector, tool, outcome, calls, last_at)
VALUES ($1, $2, $3, $4, 1, $5)
ON CONFLICT (run_id, connector, tool, outcome)
DO UPDATE SET calls = job_run_tool_calls.calls + 1, last_at = excluded.last_at;

-- name: ListRunToolCalls :many
SELECT * FROM job_run_tool_calls WHERE run_id = $1 ORDER BY connector, tool, outcome;

-- name: ListJobRunToolCalls :many
SELECT c.* FROM job_run_tool_calls c JOIN job_runs r ON r.id = c.run_id
WHERE r.job_id = $1 ORDER BY c.run_id, c.connector, c.tool, c.outcome;
