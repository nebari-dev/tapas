-- +goose Up
-- How far the work on a Slack event came (JSON of the gateway's: the thread
-- it is answered in, the note and cards posted, what was asked), so a
-- gateway that takes the event up goes on from there. Forgotten with the
-- payload once the event is done.
ALTER TABLE slack_events ADD COLUMN progress TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE slack_events DROP COLUMN progress;
