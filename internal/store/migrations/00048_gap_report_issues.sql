-- +goose Up
-- The GitHub issue each gap report became (gapReports.github).
-- issue_repository is the repository the form named when the report was
-- sent (empty: none); the report is filed there only. issue_number
-- is 0 until the controller files it; issue_error is the last failure, and
-- issue_tried_at (Unix milliseconds) when it was, so a failure is retried
-- later rather than at once.
ALTER TABLE gap_reports ADD COLUMN issue_repository TEXT NOT NULL DEFAULT '';
ALTER TABLE gap_reports ADD COLUMN issue_number BIGINT NOT NULL DEFAULT 0;
ALTER TABLE gap_reports ADD COLUMN issue_url TEXT NOT NULL DEFAULT '';
ALTER TABLE gap_reports ADD COLUMN issue_error TEXT NOT NULL DEFAULT '';
ALTER TABLE gap_reports ADD COLUMN issue_tried_at BIGINT;
-- +goose Down
ALTER TABLE gap_reports DROP COLUMN issue_tried_at;
ALTER TABLE gap_reports DROP COLUMN issue_error;
ALTER TABLE gap_reports DROP COLUMN issue_url;
ALTER TABLE gap_reports DROP COLUMN issue_number;
ALTER TABLE gap_reports DROP COLUMN issue_repository;
