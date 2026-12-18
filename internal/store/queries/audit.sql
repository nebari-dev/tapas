-- name: InsertAudit :exec
INSERT INTO audit_events (id, at, actor, via, action, object_kind, object_name, object_id, object_namespace, object_owner, allowed, detail)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12);

-- A trusted agent's row records the ID of its app, found by the object name
-- the actor carries (model.Actor.App), so the row still names the agent once
-- the app is purged. A statement of its own, run only for such a row, so
-- InsertAudit still runs on a schema from before migration 00041.
-- name: SetAuditActorApp :exec
UPDATE audit_events SET actor_app_id = COALESCE((SELECT apps.id FROM apps WHERE apps.object_name = $1), '')
WHERE audit_events.id = $2;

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
