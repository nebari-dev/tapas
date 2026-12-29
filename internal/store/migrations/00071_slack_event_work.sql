-- +goose Up
-- A Slack event is now worked on durably: its body is kept until its answer
-- is posted, and a gateway that stops before then leaves it to be taken
-- again (by any replica) once its hold runs out. holder is a random token
-- of the one that holds it now: only it renews the hold or finishes the
-- event. asked_at is when its question went to the person's chat, so a
-- gateway that takes it up after that does not ask again. Rows taken before
-- this were answered or lost already: they count as done.
ALTER TABLE slack_events ADD COLUMN payload TEXT NOT NULL DEFAULT '';
ALTER TABLE slack_events ADD COLUMN held_until BIGINT NOT NULL DEFAULT 0; -- Unix milliseconds
ALTER TABLE slack_events ADD COLUMN holder TEXT NOT NULL DEFAULT '';
ALTER TABLE slack_events ADD COLUMN tries BIGINT NOT NULL DEFAULT 1;
ALTER TABLE slack_events ADD COLUMN asked_at BIGINT; -- Unix milliseconds
ALTER TABLE slack_events ADD COLUMN done_at BIGINT; -- Unix milliseconds
UPDATE slack_events SET done_at = taken_at;
CREATE INDEX slack_events_waiting ON slack_events (held_until) WHERE done_at IS NULL;

-- +goose Down
DROP INDEX slack_events_waiting;
ALTER TABLE slack_events DROP COLUMN done_at;
ALTER TABLE slack_events DROP COLUMN asked_at;
ALTER TABLE slack_events DROP COLUMN tries;
ALTER TABLE slack_events DROP COLUMN holder;
ALTER TABLE slack_events DROP COLUMN held_until;
ALTER TABLE slack_events DROP COLUMN payload;
