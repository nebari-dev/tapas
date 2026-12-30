-- name: UpsertEventHook :exec
INSERT INTO workflow_event_hooks (job_id, hook_id, secret, approved, created_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (job_id) DO UPDATE SET hook_id = excluded.hook_id, secret = excluded.secret,
    approved = excluded.approved, created_at = excluded.created_at;

-- name: GetEventHook :one
SELECT * FROM workflow_event_hooks WHERE job_id = $1;

-- name: GetEventHookByID :one
SELECT * FROM workflow_event_hooks WHERE hook_id = $1;

-- name: ApproveEventHook :execrows
UPDATE workflow_event_hooks SET approved = 1 WHERE job_id = $1 AND hook_id = $2 AND approved = 0;

-- name: DeleteEventHook :execrows
DELETE FROM workflow_event_hooks WHERE job_id = $1;
