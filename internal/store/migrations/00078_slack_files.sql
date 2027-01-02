-- +goose Up
-- slack_files: the files of Slack messages that could not be saved for a
-- person's conversation, tried again with their next message there. channel
-- is where Slack said the file was found, and sharer who shared it: the
-- Slack account, 'app', or '' for the person. It is tried until expires_at,
-- and not before next_at. slow is how many tries took too long, and too_large is set
-- once its agent was told that it is.
CREATE TABLE slack_files (
    conversation TEXT NOT NULL,
    file         TEXT NOT NULL,
    person       TEXT NOT NULL,
    channel      TEXT NOT NULL,
    sharer       TEXT NOT NULL,
    expires_at   BIGINT NOT NULL, -- Unix milliseconds
    next_at      BIGINT NOT NULL, -- Unix milliseconds
    slow         BIGINT NOT NULL,
    too_large    BOOLEAN NOT NULL,
    PRIMARY KEY (conversation, file)
);
CREATE INDEX slack_files_expires ON slack_files (expires_at);

-- +goose Down
DROP INDEX slack_files_expires;
DROP TABLE slack_files;
