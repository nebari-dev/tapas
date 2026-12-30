-- +goose Up
-- What several gateways must agree on about Slack messages, which one kept
-- in memory before. conversation is the thread a message is part of, and
-- sender the Slack account that sent it, '' for a message taken by a
-- version before this and once it is done. turn is 1 from when its turn
-- came: of one conversation's messages only one has it at a time.
ALTER TABLE slack_events ADD COLUMN conversation TEXT NOT NULL DEFAULT '';
ALTER TABLE slack_events ADD COLUMN sender TEXT NOT NULL DEFAULT '';
ALTER TABLE slack_events ADD COLUMN turn BIGINT NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX slack_events_turn ON slack_events (conversation) WHERE turn = 1 AND done_at IS NULL AND conversation <> '';
-- The changes that have a card in Slack, by the stored id of the plan, and
-- the event whose answer posted it.
CREATE TABLE slack_plan_cards (
    plan_id   TEXT PRIMARY KEY,
    event_id  TEXT NOT NULL,
    carded_at BIGINT NOT NULL -- Unix milliseconds
);

-- +goose Down
DROP TABLE slack_plan_cards;
DROP INDEX slack_events_turn;
ALTER TABLE slack_events DROP COLUMN turn;
ALTER TABLE slack_events DROP COLUMN sender;
ALTER TABLE slack_events DROP COLUMN conversation;
