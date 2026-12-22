-- name: InsertNotice :exec
INSERT INTO workflow_notices (id, job_id, run_id, owner, person, asked_as, text, link, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: GetNotice :one
SELECT * FROM workflow_notices WHERE id = $1;

-- A person's notices since a time, newest first.
-- name: ListRecentNotices :many
SELECT * FROM workflow_notices WHERE person = $1 AND created_at >= $2 ORDER BY created_at DESC, id DESC LIMIT $3;
