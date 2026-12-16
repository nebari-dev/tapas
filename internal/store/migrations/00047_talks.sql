-- +goose Up
-- Talks: a conversation between two people, the person who started it and
-- the one they invited. Every read and write names one of the two (see
-- queries/talks.sql), so no query reads a talk for anyone else. starter and
-- invitee are people's names, without a foreign key, as person_models.
-- updated_at is the time of the last message (or the start).
CREATE TABLE talks (
    id         TEXT PRIMARY KEY,
    topic      TEXT NOT NULL,
    starter    TEXT NOT NULL,
    invitee    TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL
);
CREATE INDEX talks_starter ON talks (starter, updated_at);
CREATE INDEX talks_invitee ON talks (invitee, updated_at);

-- A talk's messages in order: seq counts from 1 in each talk. author is the
-- person's name, or '' for the facilitator's reply.
CREATE TABLE talk_messages (
    talk_id    TEXT NOT NULL REFERENCES talks (id) ON DELETE CASCADE,
    seq        BIGINT NOT NULL,
    author     TEXT NOT NULL,
    body       TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    PRIMARY KEY (talk_id, seq)
);
-- +goose Down
DROP TABLE talk_messages;
DROP TABLE talks;
