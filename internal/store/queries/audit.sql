-- name: InsertAudit :exec
INSERT INTO audit_events (id, at, actor, via, action, object_kind, object_name, object_id, object_namespace, object_owner, allowed, detail)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12);

-- name: ListAudit :many
SELECT * FROM audit_events ORDER BY at DESC, id DESC LIMIT $1;

-- One page, newest first: the rows at from_at or later that sort before
-- (before_at, before_id), matching every filter that is set (an empty text or
-- NULL is not set). The two range bounds are always given, outside any OR, so
-- either engine can read the page as one range of an index on at.
-- name: AuditPage :many
SELECT * FROM audit_events
WHERE at >= sqlc.arg(from_at)
  AND (at, id) < (CAST(sqlc.arg(before_at) AS BIGINT), CAST(sqlc.arg(before_id) AS TEXT))
  AND (CAST(sqlc.arg(action) AS TEXT) = '' OR action = sqlc.arg(action))
  AND (CAST(sqlc.arg(actor) AS TEXT) = '' OR actor = sqlc.arg(actor))
  AND (CAST(sqlc.arg(object_kind) AS TEXT) = '' OR object_kind = sqlc.arg(object_kind))
  AND (CAST(sqlc.arg(object_id) AS TEXT) = '' OR object_id = sqlc.arg(object_id))
  AND (CAST(sqlc.narg(allowed) AS BOOLEAN) IS NULL OR allowed = sqlc.narg(allowed))
ORDER BY at DESC, id DESC
LIMIT sqlc.arg(max_rows);
