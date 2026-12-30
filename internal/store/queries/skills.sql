-- name: InsertSkillOff :exec
INSERT INTO skill_off (owner, path, updated_at) VALUES ($1, $2, $3)
ON CONFLICT (owner, path) DO NOTHING;

-- name: DeleteSkillOff :execrows
DELETE FROM skill_off WHERE owner = $1 AND path = $2;

-- name: ListSkillOff :many
SELECT path FROM skill_off WHERE owner = $1 ORDER BY path;

-- name: InsertSkillVersion :exec
INSERT INTO skill_versions (owner, path, version, kind, digest, files, runnable, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: MaxSkillVersion :one
SELECT CAST(COALESCE(MAX(version), 0) AS BIGINT) FROM skill_versions WHERE owner = $1 AND path = $2;

-- name: PruneSkillVersions :exec
DELETE FROM skill_versions WHERE owner = $1 AND path = $2 AND version <= $3;

-- name: GetSkillVersion :one
SELECT * FROM skill_versions WHERE owner = $1 AND path = $2 AND version = $3;

-- name: ListSkillHistory :many
SELECT owner, path, version, kind, digest, created_at FROM skill_versions
WHERE owner = $1 AND path = $2 ORDER BY version DESC;

-- name: ListLatestSkillVersions :many
SELECT v.owner, v.path, v.version, v.kind, v.digest, v.created_at FROM skill_versions v
WHERE v.owner = $1 AND v.version = (SELECT MAX(w.version) FROM skill_versions w WHERE w.owner = v.owner AND w.path = v.path);
