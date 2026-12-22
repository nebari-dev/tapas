-- name: CountRunCallLog :one
SELECT COUNT(*) FROM job_run_call_log WHERE run_id = $1;

-- name: InsertRunCallLog :exec
INSERT INTO job_run_call_log (id, job_id, run_id, attempt, at, tool, outcome, allowed, message, asked)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- Oldest first; the id (a UUID v7) orders calls made in one millisecond.
-- name: ListRunCallLog :many
SELECT * FROM job_run_call_log WHERE run_id = $1 ORDER BY at, id;

-- name: DeleteRunCallLogByRun :exec
DELETE FROM job_run_call_log WHERE run_id = $1;

-- name: DeleteRunCallLogByJob :exec
DELETE FROM job_run_call_log WHERE job_id = $1;
