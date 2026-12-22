-- name: UpsertHomeLayout :one
INSERT INTO home_layouts (owner, layout, rev, updated_at) VALUES ($1, $2, 1, $3)
ON CONFLICT (owner) DO UPDATE SET layout = excluded.layout, rev = home_layouts.rev + 1, updated_at = excluded.updated_at
RETURNING *;

-- name: GetHomeLayout :one
SELECT * FROM home_layouts WHERE owner = $1;

-- name: DeleteHomeLayout :execrows
DELETE FROM home_layouts WHERE owner = $1;
