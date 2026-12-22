-- +goose Up
-- Each audit row's export to the audit store (AuditExport in audit_export.go).
-- There is no queue table: a row waits for export by the default of
-- export_state, so a row inserted by a statement that does not name the
-- column, from a javo command or from a replica of the previous version
-- during an upgrade, still waits.
ALTER TABLE audit_events ADD COLUMN export_state SMALLINT NOT NULL DEFAULT 0;
    -- 0 waiting, 1 set aside, 2 sent, 3 not for export
ALTER TABLE audit_events ADD COLUMN export_failed_at BIGINT NOT NULL DEFAULT 0;
ALTER TABLE audit_events ADD COLUMN export_failure TEXT NOT NULL DEFAULT '';
    -- the status or the rule it was set aside for
ALTER TABLE audit_events ADD COLUMN actor_app_id TEXT NOT NULL DEFAULT '';
    -- a trusted agent's app ID, written with the row
-- No backfill: the rows from before this migration are never sent.
UPDATE audit_events SET export_state = 3;
-- The queries of waiting and set-aside rows write export_state = 0 and = 1
-- as literals, so both engines use these.
CREATE INDEX audit_events_waiting ON audit_events (at, id) WHERE export_state = 0;
CREATE INDEX audit_events_set_aside ON audit_events (export_failed_at, id) WHERE export_state = 1;
CREATE TABLE audit_export_lease (
    name TEXT PRIMARY KEY,    -- one row, 'export'
    holder TEXT NOT NULL,
    until BIGINT NOT NULL,    -- database clock, Unix milliseconds
    refused INTEGER NOT NULL DEFAULT 0 -- refused by the pipeline in a row since the last event accepted
);

-- +goose Down
DROP TABLE audit_export_lease;
DROP INDEX audit_events_set_aside;
DROP INDEX audit_events_waiting;
ALTER TABLE audit_events DROP COLUMN actor_app_id;
ALTER TABLE audit_events DROP COLUMN export_failure;
ALTER TABLE audit_events DROP COLUMN export_failed_at;
ALTER TABLE audit_events DROP COLUMN export_state;
