-- +goose Up
-- Pictures attached to gap reports (screenshots). A file is uploaded before
-- its report is sent and waits with report_id NULL until its owner's report
-- takes it. data is a PNG or JPEG the gateway decoded and encoded again;
-- created_at is Unix milliseconds.
CREATE TABLE gap_report_files (
    id           TEXT PRIMARY KEY,
    owner        TEXT NOT NULL,
    report_id    TEXT REFERENCES gap_reports (id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    content_type TEXT NOT NULL,
    data         BYTEA NOT NULL,
    created_at   BIGINT NOT NULL
);
CREATE INDEX gap_report_files_owner ON gap_report_files (owner, report_id);
CREATE INDEX gap_report_files_report ON gap_report_files (report_id);
-- +goose Down
DROP TABLE gap_report_files;
