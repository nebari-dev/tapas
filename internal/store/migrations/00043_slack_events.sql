-- +goose Up
-- The Slack events already taken, by Slack's event_id, so a retry or a
-- replay of one is ignored on every replica. Rows older than a day are
-- deleted as new ones come.
CREATE TABLE slack_events (
    event_id TEXT PRIMARY KEY,
    taken_at BIGINT NOT NULL -- Unix milliseconds
);
CREATE INDEX slack_events_taken_at ON slack_events (taken_at);

-- +goose Down
DROP TABLE slack_events;
