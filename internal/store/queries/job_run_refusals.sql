-- name: CountRunRefusals :one
SELECT COUNT(*) FROM job_run_refusals WHERE run_id = $1 AND attempt = $2;

-- name: InsertRunRefusal :exec
INSERT INTO job_run_refusals (id, job_id, run_id, attempt, at, reason, tool, message)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- Oldest first; the id (a UUID v7) orders refusals made in one millisecond.
-- name: ListRunRefusals :many
SELECT * FROM job_run_refusals WHERE run_id = $1 AND attempt = $2 ORDER BY at, id;

-- name: DeleteRunRefusalsByRun :exec
DELETE FROM job_run_refusals WHERE run_id = $1;

-- name: DeleteRunRefusalsByJob :exec
DELETE FROM job_run_refusals WHERE job_id = $1;
