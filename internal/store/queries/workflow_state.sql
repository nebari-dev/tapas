-- name: GetState :one
SELECT * FROM workflow_state WHERE job_id = $1 AND key = $2;

-- name: ListState :many
SELECT * FROM workflow_state WHERE job_id = $1 ORDER BY key;

-- A key written meanwhile inserts nothing: the caller reads it as a conflict.
-- name: InsertState :execrows
INSERT INTO workflow_state (job_id, key, value, rev, updated_at) VALUES ($1, $2, $3, 1, $4)
ON CONFLICT DO NOTHING;

-- name: UpdateState :execrows
UPDATE workflow_state SET value = $1, rev = rev + 1, updated_at = $2 WHERE job_id = $3 AND key = $4 AND rev = $5;

-- name: DeleteState :execrows
DELETE FROM workflow_state WHERE job_id = $1 AND key = $2;

-- name: DeleteStateByJob :exec
DELETE FROM workflow_state WHERE job_id = $1;
