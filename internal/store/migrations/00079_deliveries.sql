-- +goose Up
-- What a person is to be told about something that waits for them
-- (internal/deliver), until a channel delivers it. kind is waiting,
-- reminder, info or failed; item names what it is about (question/<id>,
-- run/<id>); origin says who asks it (deliver.Asker) and words are the
-- item's text, both written by someone else; link is a path inside the
-- platform. Nothing is sent before send_at, after due_at (NULL: no due
-- date), once its question is no longer open, nor about a run the platform
-- learned of too long ago (deliver.RepeatEvery). job_id is the job it is
-- about. held_until is until when the channel sending it now has it for itself. state is pending until a
-- channel delivered it (sent, with that channel's name). slack_only is 1 for
-- a question asked before this table, or by a version without it: nobody is
-- mailed old ones.
CREATE TABLE deliveries (
    kind       TEXT NOT NULL,
    item       TEXT NOT NULL,
    person     TEXT NOT NULL,
    origin     TEXT NOT NULL,
    words      TEXT NOT NULL,
    link       TEXT NOT NULL,
    due_at     BIGINT, -- Unix milliseconds
    send_at    BIGINT NOT NULL,
    held_until BIGINT NOT NULL,
    slack_only BIGINT NOT NULL,
    state      TEXT NOT NULL,
    channel    TEXT NOT NULL,
    job_id     TEXT NOT NULL,
    PRIMARY KEY (item, kind)
);
CREATE INDEX deliveries_pending ON deliveries (send_at) WHERE state = 'pending';
-- How often a channel tried a notice, and until when it waits to try again:
-- each channel has its own wait, so one that fails does not hold up another.
CREATE TABLE delivery_tries (
    item       TEXT NOT NULL,
    kind       TEXT NOT NULL,
    channel    TEXT NOT NULL,
    held_until BIGINT NOT NULL, -- Unix milliseconds
    tries      BIGINT NOT NULL,
    PRIMARY KEY (item, kind, channel),
    FOREIGN KEY (item, kind) REFERENCES deliveries (item, kind) ON DELETE CASCADE
);
-- What a job's owner was told of its runs, kept by job as runs are deleted.
-- failing is 1 from a failed run until one succeeds. told_at is when they
-- were last told that it fails (or are to be: a notice may wait for its
-- time), by the delivery told_item, which speaks of told_runs failed runs;
-- missed is how many failed since. succeeded_at is when they were last told
-- that a run succeeded.
CREATE TABLE job_notices (
    job_id       TEXT PRIMARY KEY REFERENCES jobs (id) ON DELETE CASCADE,
    failing      BIGINT NOT NULL,
    told_at      BIGINT, -- Unix milliseconds
    told_item    TEXT NOT NULL,
    told_runs    BIGINT NOT NULL,
    missed       BIGINT NOT NULL,
    succeeded_at BIGINT -- Unix milliseconds
);
-- 1 once the person switched off the mails about what waits for them, and
-- the Slack messages about how their job runs ended.
ALTER TABLE people ADD COLUMN mail_off BIGINT NOT NULL DEFAULT 0;
ALTER TABLE people ADD COLUMN slack_runs_off BIGINT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE people DROP COLUMN slack_runs_off;
ALTER TABLE people DROP COLUMN mail_off;
DROP TABLE job_notices;
DROP TABLE delivery_tries;
DROP INDEX deliveries_pending;
DROP TABLE deliveries;
