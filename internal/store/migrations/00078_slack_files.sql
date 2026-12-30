-- +goose Up
-- slack_files: the files of Slack messages that could not be saved for a
-- person's conversation, tried again with their next message there. channel
-- is where Slack said the file was found, and sharer who shared it: the
-- Slack account, 'app', or '' for the person.
CREATE TABLE slack_files (
    conversation TEXT NOT NULL,
    file         TEXT NOT NULL,
    person       TEXT NOT NULL,
    channel      TEXT NOT NULL,
    sharer       TEXT NOT NULL,
    created_at   BIGINT NOT NULL, -- Unix milliseconds
    PRIMARY KEY (conversation, file)
);
CREATE INDEX slack_files_created ON slack_files (created_at);

-- +goose Down
DROP INDEX slack_files_created;
DROP TABLE slack_files;
