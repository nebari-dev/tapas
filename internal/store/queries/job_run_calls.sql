-- name: GetRunCalls :one
SELECT calls FROM job_run_calls WHERE run_id = $1 AND tool = $2;

-- A run's first call of a tool: inserts nothing when another writer's row
-- is there already.
-- name: InsertRunCall :execrows
INSERT INTO job_run_calls (job_id, run_id, tool, calls) VALUES ($1, $2, $3, 1)
ON CONFLICT (run_id, tool) DO NOTHING;

-- Adds one only when the count is still the one the caller read.
-- name: IncrementRunCall :execrows
UPDATE job_run_calls SET calls = calls + 1 WHERE run_id = $1 AND tool = $2 AND calls = $3;

-- name: DeleteRunCallsByRun :exec
DELETE FROM job_run_calls WHERE run_id = $1;

-- name: DeleteRunCallsByJob :exec
DELETE FROM job_run_calls WHERE job_id = $1;
