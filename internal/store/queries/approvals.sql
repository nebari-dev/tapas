-- name: InsertApprovalRequest :exec
INSERT INTO approval_requests (id, app_namespace, app_name, app_short, app_owner, app_display, app_owner_name,
    requester, requester_name, title, details, external_ref, callback_path, state, step, steps, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18);

-- name: InsertApprovalApprover :exec
INSERT INTO approval_approvers (request_id, step, kind, name) VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING;

-- name: CountPendingApprovalRequests :one
SELECT COUNT(*) FROM approval_requests WHERE app_namespace = $1 AND app_name = $2 AND state = $3;

-- name: CountPendingApprovalRequestsByOwner :one
SELECT COUNT(*) FROM approval_requests WHERE app_owner = $1 AND state = $2;

-- name: GetApprovalRequest :one
SELECT * FROM approval_requests WHERE id = $1;

-- The pending requests whose current step names this approver, oldest
-- first, leaving out those person asked for or decided a step of, and at
-- most per_owner of the requests of one app owner, so no owner's apps can
-- crowd the others out.
-- name: ListWaitingApprovalRequests :many
WITH waiting AS (
    SELECT r.id, ROW_NUMBER() OVER (PARTITION BY r.app_owner ORDER BY r.created_at, r.id) AS place
    FROM approval_requests r
    JOIN approval_approvers a ON a.request_id = r.id AND a.step = r.step
    WHERE r.state = $1 AND a.kind = $2 AND a.name = $3 AND r.requester <> $4
        AND NOT EXISTS (SELECT 1 FROM approval_deciders d WHERE d.request_id = r.id AND d.person = $5)
)
SELECT approval_requests.* FROM approval_requests
JOIN waiting ON waiting.id = approval_requests.id
WHERE waiting.place <= CAST($6 AS BIGINT)
ORDER BY approval_requests.created_at, approval_requests.id
LIMIT CAST($7 AS BIGINT);

-- name: InsertApprovalDecider :exec
INSERT INTO approval_deciders (request_id, person) VALUES ($1, $2)
ON CONFLICT DO NOTHING;

-- Moves a pending request on from step from_step; no row means another
-- decision moved it first.
-- name: MoveApprovalRequest :execrows
UPDATE approval_requests SET state = sqlc.arg(state), step = sqlc.arg(step), steps = sqlc.arg(steps),
    decided_at = sqlc.narg(decided_at),
    callback_due = sqlc.narg(callback_due), callback_attempts = 0
WHERE id = sqlc.arg(id) AND state = sqlc.arg(from_state) AND step = sqlc.arg(from_step);

-- name: ListApprovalRequestsPastExpiry :many
SELECT * FROM approval_requests WHERE state = $1 AND expires_at <= $2
ORDER BY expires_at, id LIMIT $3;

-- The apps owed a callback due by $1, the longest waiting first.
-- name: ListAppsDueApprovalCallbacks :many
SELECT app_namespace, app_name FROM approval_requests WHERE callback_due <= $1
GROUP BY app_namespace, app_name
ORDER BY MIN(callback_due), app_namespace, app_name LIMIT $2;

-- name: ListDueApprovalCallbacksOfApp :many
SELECT * FROM approval_requests WHERE callback_due <= $1 AND app_namespace = $2 AND app_name = $3
ORDER BY callback_due, id LIMIT $4;

-- Takes a due callback for one sender: moves when it is next due, once.
-- name: ClaimApprovalCallback :execrows
UPDATE approval_requests SET callback_due = $1, callback_attempts = callback_attempts + 1
WHERE id = $2 AND callback_due = $3;

-- Clears a callback that was sent, unless a newer change made it due again.
-- name: ClearApprovalCallback :exec
UPDATE approval_requests SET callback_due = NULL WHERE id = $1 AND callback_due = $2;

-- name: DeleteApprovalDecidersEndedBefore :exec
DELETE FROM approval_deciders WHERE request_id IN (
    SELECT id FROM approval_requests WHERE decided_at < $1);

-- name: DeleteApprovalApproversEndedBefore :exec
DELETE FROM approval_approvers WHERE request_id IN (
    SELECT id FROM approval_requests WHERE decided_at < $1);

-- name: DeleteApprovalRequestsEndedBefore :execrows
DELETE FROM approval_requests WHERE decided_at < $1;
