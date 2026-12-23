-- +goose Up
-- Chats attached to gap reports: a copy of the messages the reporter chose
-- from one of their conversations, taken when the report was sent, so the
-- team reads what was shared and nothing more. messages is a JSON array of
-- chat messages as the gateway's chat API answers them; count is their
-- number; position is its place among the report's chats, as sent.
-- created_at is Unix milliseconds.
CREATE TABLE gap_report_chats (
    id           TEXT PRIMARY KEY,
    report_id    TEXT NOT NULL REFERENCES gap_reports (id) ON DELETE CASCADE,
    conversation TEXT NOT NULL,
    title        TEXT NOT NULL,
    messages     TEXT NOT NULL,
    count        BIGINT NOT NULL,
    position     BIGINT NOT NULL,
    created_at   BIGINT NOT NULL
);
CREATE INDEX gap_report_chats_report ON gap_report_chats (report_id);
-- +goose Down
DROP TABLE gap_report_chats;
