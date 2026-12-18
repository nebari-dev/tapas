-- The oldest waiting rows by (at, id), with each person resolved now: by
-- people.name to their subject, or to people.id when their issuer is $1, the
-- local accounts' (model.LocalIssuer), whose subject is a username; an
-- account object to the people.id of that local account.
-- name: AuditExportPending :many
SELECT e.id, e.at, e.actor, e.via, e.action, e.object_kind, e.object_name, e.object_id, e.allowed, e.detail, e.actor_app_id,
    CAST(CASE WHEN a.issuer = $1 THEN a.id ELSE COALESCE(a.subject, '') END AS TEXT) AS actor_subject,
    CAST(CASE WHEN o.issuer = $1 THEN o.id ELSE COALESCE(o.subject, '') END AS TEXT) AS owner_subject,
    CAST(CASE WHEN p.issuer = $1 THEN p.id ELSE COALESCE(p.subject, '') END AS TEXT) AS person_subject,
    CAST(COALESCE(l.id, '') AS TEXT) AS account_person_id
FROM audit_events e
LEFT JOIN people a ON a.name = e.actor
LEFT JOIN people o ON o.name = e.object_owner
LEFT JOIN people p ON e.object_kind = 'person' AND p.name = e.object_name
LEFT JOIN people l ON e.object_kind = 'account' AND l.issuer = $1 AND l.subject = e.object_name
WHERE e.export_state = 0
ORDER BY e.at, e.id
LIMIT $2;

-- The newest waiting row, resolved as AuditExportPending's are.
-- name: AuditExportNewest :many
SELECT e.id, e.at, e.actor, e.via, e.action, e.object_kind, e.object_name, e.object_id, e.allowed, e.detail, e.actor_app_id,
    CAST(CASE WHEN a.issuer = $1 THEN a.id ELSE COALESCE(a.subject, '') END AS TEXT) AS actor_subject,
    CAST(CASE WHEN o.issuer = $1 THEN o.id ELSE COALESCE(o.subject, '') END AS TEXT) AS owner_subject,
    CAST(CASE WHEN p.issuer = $1 THEN p.id ELSE COALESCE(p.subject, '') END AS TEXT) AS person_subject,
    CAST(COALESCE(l.id, '') AS TEXT) AS account_person_id
FROM audit_events e
LEFT JOIN people a ON a.name = e.actor
LEFT JOIN people o ON o.name = e.object_owner
LEFT JOIN people p ON e.object_kind = 'person' AND p.name = e.object_name
LEFT JOIN people l ON e.object_kind = 'account' AND l.issuer = $1 AND l.subject = e.object_name
WHERE e.export_state = 0
ORDER BY e.at DESC, e.id DESC
LIMIT 1;

-- Sets a waiting row aside; a row no longer waiting is left as it is.
-- name: SetAsideAuditEvent :execrows
UPDATE audit_events SET export_state = 1, export_failed_at = $1, export_failure = $2
WHERE id = $3 AND export_state = 0;

-- name: AddAuditExportRefused :exec
INSERT INTO audit_export_lease (name, holder, until, refused) VALUES ('export', '', 0, 1)
ON CONFLICT (name) DO UPDATE SET refused = audit_export_lease.refused + 1;

-- name: ResetAuditExportRefused :exec
UPDATE audit_export_lease SET refused = 0 WHERE name = 'export';

-- name: AuditExportWaitingStats :one
SELECT COUNT(*) AS waiting, CAST(COALESCE(MIN(at), 0) AS BIGINT) AS oldest
FROM audit_events WHERE export_state = 0;

-- name: AuditExportSetAsideCount :one
SELECT COUNT(*) FROM audit_events WHERE export_state = 1;

-- The set-aside rows in the order they were set aside, by the partial
-- index audit_events_set_aside on (export_failed_at, id).
-- name: AuditExportSetAsideList :many
SELECT id, at, action, export_failed_at, export_failure FROM audit_events
WHERE export_state = 1
ORDER BY export_failed_at, id
LIMIT $1;

-- Makes a set-aside row wait again, without its failure.
-- name: RetryAuditEvent :execrows
UPDATE audit_events SET export_state = 0, export_failed_at = 0, export_failure = ''
WHERE id = $1 AND export_state = 1;

-- Marks a set-aside row not for export; its failure stays.
-- name: DiscardAuditEvent :execrows
UPDATE audit_events SET export_state = 3
WHERE id = $1 AND export_state = 1;

-- How many rows DiscardWaitingAuditEvents would mark, by the same index.
-- name: CountWaitingAuditEventsBefore :one
SELECT COUNT(*) FROM audit_events WHERE export_state = 0 AND at < $1;

-- Marks the rows waiting from before $1 not for export, by the partial
-- index audit_events_waiting on (at, id).
-- name: DiscardWaitingAuditEvents :execrows
UPDATE audit_events SET export_state = 3
WHERE export_state = 0 AND at < $1;

-- name: AuditExportRefused :one
SELECT CAST(COALESCE(MAX(refused), 0) AS BIGINT) FROM audit_export_lease WHERE name = 'export';

-- The action of the newest row of the switch (AuditExport.Switch); none
-- when export was never switched. The WHERE repeats the predicate of the
-- partial index audit_events_switch (00042) exactly, so both engines use it.
-- name: AuditExportSwitchNewest :many
SELECT action FROM audit_events
WHERE action IN ('audit.export.enabled', 'audit.export.disabled')
ORDER BY at DESC, id DESC
LIMIT 1;
