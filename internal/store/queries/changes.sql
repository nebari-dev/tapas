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

-- Someone allowed to merge asked to, at the head they saw; only an open
-- change or one whose merge was refused.
-- name: RequestAppChangeMerge :execrows
UPDATE app_changes SET state = 'Merging', merge_requested_by = $1, merge_via = $2, merge_head = $3, message = '', updated_at = $4
WHERE id = $5 AND state IN ('Open', 'Conflict');

-- The controller merged it: who asked is who merged.
-- name: SetAppChangeMerged :execrows
UPDATE app_changes SET state = 'Merged', merged_by = merge_requested_by, merge_commit = $1, updated_at = $2
WHERE id = $3 AND state = 'Merging';

-- The code host refused the merge; it may be asked again.
-- name: SetAppChangeConflict :execrows
UPDATE app_changes SET state = 'Conflict', message = $1, updated_at = $2
WHERE id = $3 AND state = 'Merging';

-- The pull request's head moved (new commits pushed to the branch).
-- name: SetAppChangeHead :execrows
UPDATE app_changes SET head_sha = $1, updated_at = $2
WHERE id = $3 AND state IN ('Open', 'Conflict') AND head_sha <> $1;

-- The pull request is no longer open on the code host: closed or merged there.
-- name: SetAppChangeClosed :execrows
UPDATE app_changes SET state = 'Closed', updated_at = $1
WHERE id = $2 AND state IN ('Open', 'Conflict');
