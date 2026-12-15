-- +goose Up
-- What happened on each gap report's GitHub issue, for its reporter: a
-- comment, the issue closed or reopened, its labels changed. issue_state
-- and issue_labels (a JSON array) are the issue as last seen, to tell a
-- change. source names what an update came from (comment:<id>, or the
-- state or labels seen), so reading GitHub again adds nothing twice.
-- at and seen_at are Unix milliseconds; seen_at is NULL until the reporter
-- opens the report.
ALTER TABLE gap_reports ADD COLUMN issue_state TEXT NOT NULL DEFAULT 'open';
ALTER TABLE gap_reports ADD COLUMN issue_labels TEXT NOT NULL DEFAULT '[]';
CREATE TABLE gap_report_updates (
    id        TEXT PRIMARY KEY,
    report_id TEXT NOT NULL REFERENCES gap_reports (id) ON DELETE CASCADE,
    source    TEXT NOT NULL,
    kind      TEXT NOT NULL,
    author    TEXT NOT NULL,
    text      TEXT NOT NULL,
    at        BIGINT NOT NULL,
    seen_at   BIGINT,
    UNIQUE (report_id, source)
);
CREATE INDEX gap_report_updates_report ON gap_report_updates (report_id, at);
-- An issue is one report's: matched on its repository and number.
CREATE UNIQUE INDEX gap_reports_issue ON gap_reports (issue_repository, issue_number) WHERE issue_number > 0;
-- +goose Down
DROP INDEX gap_reports_issue;
DROP TABLE gap_report_updates;
ALTER TABLE gap_reports DROP COLUMN issue_labels;
ALTER TABLE gap_reports DROP COLUMN issue_state;
