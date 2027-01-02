-- A new address, in place of one that waits. One that works is left alone,
-- even when it was turned on a moment ago.
-- name: UpsertEventHook :execrows
INSERT INTO workflow_event_hooks (job_id, hook_id, secret, approved, created_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (job_id) DO UPDATE SET hook_id = excluded.hook_id, secret = excluded.secret,
    approved = excluded.approved, created_at = excluded.created_at
WHERE workflow_event_hooks.approved = 0;

-- name: InsertOldEventSecret :exec
INSERT INTO workflow_event_old_secrets (hook_id, secret, works_until) VALUES ($1, $2, $3);

-- name: SetEventSecret :exec
UPDATE workflow_event_hooks SET secret = $1 WHERE hook_id = $2;

-- name: DeleteOldEventSecretsBefore :exec
DELETE FROM workflow_event_old_secrets WHERE hook_id = $1 AND works_until <= $2;

-- name: DeleteOldEventSecrets :execrows
DELETE FROM workflow_event_old_secrets WHERE hook_id = $1;

-- Until when each old secret of an address works, the last first.
-- name: ListOldEventSecretTimes :many
SELECT works_until FROM workflow_event_old_secrets WHERE hook_id = $1 AND works_until > $2 ORDER BY works_until DESC;

-- name: GetEventHook :one
SELECT * FROM workflow_event_hooks WHERE job_id = $1;

-- The secrets of address hook_id that work at a time while it takes events:
-- turned on, of a job not deleted. One query whether or not it exists, so
-- the receiver does the same work for an address that does not.
-- name: ListLiveEventSecrets :many
SELECT h.job_id, h.secret FROM workflow_event_hooks h JOIN jobs j ON j.id = h.job_id
WHERE h.hook_id = $1 AND h.approved = 1 AND j.deleted_at IS NULL
UNION ALL
SELECT h.job_id, o.secret FROM workflow_event_old_secrets o JOIN workflow_event_hooks h ON h.hook_id = o.hook_id JOIN jobs j ON j.id = h.job_id
WHERE o.hook_id = $1 AND o.works_until > $2 AND h.approved = 1 AND j.deleted_at IS NULL;

-- name: ApproveEventHook :execrows
UPDATE workflow_event_hooks SET approved = 1 WHERE job_id = $1 AND hook_id = $2 AND approved = 0;

-- The address of a job while it waits; one that works is left alone.
-- name: DeleteWaitingEventHook :execrows
DELETE FROM workflow_event_hooks WHERE job_id = $1 AND approved = 0;

-- name: DeleteEventHook :execrows
DELETE FROM workflow_event_hooks WHERE job_id = $1;
