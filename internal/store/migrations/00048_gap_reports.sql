-- +goose Up
-- Gaps people reported from inside Tapas (config gapReports.enabled): a bug
-- or a feature request. reporter is the person's identity name. kind is bug
-- or feature; details is a JSON object of that kind's fields, as the gateway
-- checked them. created_at is Unix milliseconds.
CREATE TABLE gap_reports (
    id         TEXT PRIMARY KEY,
    reporter   TEXT NOT NULL,
    kind       TEXT NOT NULL,
    title      TEXT NOT NULL,
    details    TEXT NOT NULL,
    created_at BIGINT NOT NULL
);
CREATE INDEX gap_reports_reporter ON gap_reports (reporter, created_at);
-- +goose Down
DROP TABLE gap_reports;
