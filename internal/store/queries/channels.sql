-- name: InsertChannel :execrows
INSERT INTO channels (id, namespace, owner, place, status, created_at, used_at)
VALUES ($1, $2, $3, $4, '{}', $5, $6) ON CONFLICT DO NOTHING;

-- name: GetChannel :one
SELECT * FROM channels WHERE id = $1;

-- name: GetOpenChannel :one
SELECT * FROM channels WHERE owner = $1 AND place = $2 AND closed_at IS NULL;

-- name: ListChannels :many
SELECT * FROM channels ORDER BY created_at, id;

-- name: UseChannel :execrows
UPDATE channels SET used_at = $1 WHERE id = $2;

-- name: SetChannelStatus :execrows
UPDATE channels SET status = $1 WHERE id = $2;

-- name: CloseChannel :execrows
UPDATE channels SET closed_at = $1 WHERE id = $2 AND closed_at IS NULL;

-- name: DeleteChannel :execrows
DELETE FROM channels WHERE id = $1;

-- name: DeleteChannelsOf :execrows
DELETE FROM channels WHERE owner = $1;
