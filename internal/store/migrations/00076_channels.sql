-- +goose Up
-- channels: where a person's agent works for one Slack channel (place), apart
-- from their home: a volume, the app that answers there and the apps it
-- made, which name this row in their spec. closed_at is when something
-- private could have got in, after which nothing of it is shown in the
-- channel again; a person has one open row for a place. status is JSON, as
-- a home's: the claim and whether it is ready.
CREATE TABLE channels (
    id         TEXT PRIMARY KEY,
    namespace  TEXT NOT NULL,
    owner      TEXT NOT NULL,
    place      TEXT NOT NULL,
    status     TEXT NOT NULL,
    created_at BIGINT NOT NULL, -- Unix milliseconds
    used_at    BIGINT NOT NULL, -- Unix milliseconds
    closed_at  BIGINT -- Unix milliseconds
);
CREATE UNIQUE INDEX channels_open ON channels (owner, place) WHERE closed_at IS NULL;

-- +goose Down
DROP INDEX channels_open;
DROP TABLE channels;
