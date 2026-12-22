-- +goose Up
-- The audit log is read in pages, newest first by (at, id), each page starting
-- after the last row of the one before (AuditPage in queries/audit.sql). This
-- index holds that order, so a later page costs what the first one does.
CREATE INDEX audit_events_at_id ON audit_events (at, id);

-- +goose Down
DROP INDEX audit_events_at_id;
