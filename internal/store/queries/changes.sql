-- name: InsertAppChange :exec
INSERT INTO app_changes (id, app_id, author, branch, title, body, state, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: GetAppChange :one
SELECT * FROM app_changes WHERE id = $1;

-- Newest first, at most $2.
-- name: ListAppChanges :many
SELECT * FROM app_changes WHERE app_id = $1 ORDER BY created_at DESC, id DESC LIMIT $2;

-- The controller's work for one app: changes in one state, oldest first.
-- name: ListAppChangesInState :many
SELECT * FROM app_changes WHERE app_id = $1 AND state = $2 ORDER BY created_at, id;

-- A change still in progress on the branch: at most one per branch.
-- name: CountLiveAppChanges :one
SELECT COUNT(*) FROM app_changes
WHERE app_id = $1 AND branch = $2 AND state IN ('Requested', 'Open', 'Merging', 'Conflict');

-- The controller records the pull request it opened.
-- name: SetAppChangeOpened :execrows
UPDATE app_changes SET state = 'Open', pull_number = $1, head_sha = $2, message = '', updated_at = $3
WHERE id = $4 AND state = 'Requested';

-- The controller records why it could not go on; only from state $3.
-- name: SetAppChangeFailed :execrows
UPDATE app_changes SET state = 'Failed', message = $1, updated_at = $2
WHERE id = $3 AND state = $4;
