-- +goose Up
-- slack_threads: the channel threads in which a Slack account mentioned the
-- app, so that its replies there are taken without a mention. told is the
-- event whose sender was told there that the app does not know them.
-- slack_events.message is the channel and ts of a message sent in a channel,
-- which Slack may deliver as two events: it is taken once.
CREATE TABLE slack_threads (
    team    TEXT NOT NULL,
    channel TEXT NOT NULL,
    thread  TEXT NOT NULL,
    sender  TEXT NOT NULL,
    told    TEXT NOT NULL DEFAULT '',
    used_at BIGINT NOT NULL, -- Unix milliseconds
    PRIMARY KEY (team, channel, thread, sender)
);
CREATE INDEX slack_threads_used ON slack_threads (used_at);
ALTER TABLE slack_events ADD COLUMN message TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX slack_events_message ON slack_events (message) WHERE message <> '';

-- +goose Down
DROP INDEX slack_events_message;
ALTER TABLE slack_events DROP COLUMN message;
DROP INDEX slack_threads_used;
DROP TABLE slack_threads;
