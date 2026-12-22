-- +goose Up
-- The newest row of the export switch (AuditExportSwitchNewest, read by
-- AuditExport.Switch at every gateway start) without a scan of
-- audit_events. The query repeats this predicate exactly, so both engines
-- use the index; the switch writes a row only when export changes, so the
-- index stays a few rows.
CREATE INDEX audit_events_switch ON audit_events (at, id)
    WHERE action IN ('audit.export.enabled', 'audit.export.disabled');

-- +goose Down
DROP INDEX audit_events_switch;
