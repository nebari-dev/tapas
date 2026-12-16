-- +goose Up
-- The Slack message announcing each gap report (gapReports.slack).
-- slack_posted_at (Unix milliseconds) is NULL until the controller posts
-- it; slack_error is the last failure and slack_tried_at when it was, so a
-- failure is retried later rather than at once.
ALTER TABLE gap_reports ADD COLUMN slack_posted_at BIGINT;
ALTER TABLE gap_reports ADD COLUMN slack_error TEXT NOT NULL DEFAULT '';
ALTER TABLE gap_reports ADD COLUMN slack_tried_at BIGINT;
-- +goose Down
ALTER TABLE gap_reports DROP COLUMN slack_tried_at;
ALTER TABLE gap_reports DROP COLUMN slack_error;
ALTER TABLE gap_reports DROP COLUMN slack_posted_at;
