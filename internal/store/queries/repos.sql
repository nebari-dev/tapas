-- name: InsertRepoObject :exec
INSERT INTO app_repo_objects (app_id, hash, type, data) VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING;

-- name: ListRepoObjects :many
SELECT hash, type, data FROM app_repo_objects WHERE app_id = $1 ORDER BY hash;

-- name: RepoSize :one
SELECT CAST(COALESCE(SUM(LENGTH(data)), 0) AS BIGINT) FROM app_repo_objects WHERE app_id = $1;

-- name: ListRepoRefs :many
SELECT name, hash FROM app_repo_refs WHERE app_id = $1 ORDER BY name;

-- A new branch: nothing when one of that name exists.
-- name: InsertRepoRef :execrows
INSERT INTO app_repo_refs (app_id, name, hash) VALUES ($1, $2, $3)
ON CONFLICT DO NOTHING;

-- name: MoveRepoRef :execrows
UPDATE app_repo_refs SET hash = $1 WHERE app_id = $2 AND name = $3 AND hash = $4;

-- name: DeleteRepoRef :execrows
DELETE FROM app_repo_refs WHERE app_id = $1 AND name = $2 AND hash = $3;

-- name: UpsertRepoToken :one
INSERT INTO app_repo_tokens (app_id, token_hash, generation) VALUES ($1, $2, 1)
ON CONFLICT (app_id) DO UPDATE SET token_hash = excluded.token_hash, generation = app_repo_tokens.generation + 1
RETURNING generation;

-- name: GetRepoToken :one
SELECT token_hash, generation FROM app_repo_tokens WHERE app_id = $1;

-- name: InsertAppVersion :exec
INSERT INTO app_versions (id, app_id, commit_hash, kind, by_person, author, draft, title, restored_from, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- Newest first, at most $2.
-- name: ListAppVersions :many
SELECT * FROM app_versions WHERE app_id = $1 ORDER BY created_at DESC, id DESC LIMIT $2;

-- A draft pushed for the first time takes the next number; one pushed again
-- after removal keeps its own.
-- name: NextDraftNumber :one
SELECT CAST(COALESCE(MAX(number), 0) + 1 AS BIGINT) FROM app_drafts WHERE app_id = $1;

-- name: UpsertDraft :exec
INSERT INTO app_drafts (app_id, ref, author, number, gone) VALUES ($1, $2, $3, $4, FALSE)
ON CONFLICT (app_id, ref) DO UPDATE SET gone = FALSE;

-- name: MarkDraftGone :exec
UPDATE app_drafts SET gone = TRUE WHERE app_id = $1 AND ref = $2;

-- name: ListDrafts :many
SELECT d.ref, d.author, d.number, r.hash FROM app_drafts d
JOIN app_repo_refs r ON r.app_id = d.app_id AND r.name = d.ref
WHERE d.app_id = $1 AND NOT d.gone
ORDER BY d.number;

-- name: DeleteRepoObject :exec
DELETE FROM app_repo_objects WHERE app_id = $1 AND hash = $2;
