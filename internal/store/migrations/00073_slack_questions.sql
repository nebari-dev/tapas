-- +goose Up
-- The card that shows a workflow's question to its person in Slack. ts is
-- '' until it is posted; held_until and tries space out what failed; ended
-- is 1 once the card says how the question ended. The questions asked
-- before this count as ended: nobody is sent old ones.
CREATE TABLE slack_questions (
    question_id TEXT PRIMARY KEY REFERENCES workflow_questions (id) ON DELETE CASCADE,
    channel     TEXT NOT NULL,
    ts          TEXT NOT NULL,
    held_until  BIGINT NOT NULL, -- Unix milliseconds
    tries       BIGINT NOT NULL,
    ended       BIGINT NOT NULL
);
CREATE INDEX slack_questions_open ON slack_questions (held_until) WHERE ended = 0;
INSERT INTO slack_questions (question_id, channel, ts, held_until, tries, ended)
SELECT id, '', '', 0, 0, 1 FROM workflow_questions;

-- +goose Down
DROP INDEX slack_questions_open;
DROP TABLE slack_questions;
