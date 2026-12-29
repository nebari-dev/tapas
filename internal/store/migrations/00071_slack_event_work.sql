-- +goose Up
-- A Slack event is now worked on durably: its body is kept until its answer
-- is posted, and a gateway that stops before then leaves it to be taken
-- again (by any replica) once its hold runs out. Rows taken before this
-- were answered or lost already: they count as done.
ALTER TABLE slack_events ADD COLUMN payload TEXT NOT NULL DEFAULT '';
ALTER TABLE slack_events ADD COLUMN held_until BIGINT NOT NULL DEFAULT 0; -- Unix milliseconds
ALTER TABLE slack_events ADD COLUMN tries BIGINT NOT NULL DEFAULT 1;
ALTER TABLE slack_events ADD COLUMN done_at BIGINT; -- Unix milliseconds
UPDATE slack_events SET done_at = taken_at;
CREATE INDEX slack_events_waiting ON slack_events (held_until) WHERE done_at IS NULL;

-- +goose Down
DROP INDEX slack_events_waiting;
ALTER TABLE slack_events DROP COLUMN done_at;
ALTER TABLE slack_events DROP COLUMN tries;
ALTER TABLE slack_events DROP COLUMN held_until;
ALTER TABLE slack_events DROP COLUMN payload;
