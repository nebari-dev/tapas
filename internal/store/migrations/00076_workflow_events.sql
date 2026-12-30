-- +goose Up
-- The event that started a run (trigger event): its source ('address': the
-- copy's signed web address), the sender's id for it and when the sender
-- says it happened. '' and NULL for every other run. One event, by source
-- and id, starts at most one run of a job.
ALTER TABLE job_runs ADD COLUMN event_source TEXT NOT NULL DEFAULT '';
ALTER TABLE job_runs ADD COLUMN event_id TEXT NOT NULL DEFAULT '';
ALTER TABLE job_runs ADD COLUMN event_at BIGINT;
CREATE UNIQUE INDEX job_runs_event ON job_runs (job_id, event_source, event_id) WHERE event_id <> '';

-- workflow_event_hooks: the signed web address of an installed copy, one
-- per job at most. hook_id is the random path segment; secret the signing
-- secret, sealed with the gateway's key (as app_previews.hook_secret).
-- approved is 0 while the address waits for the copy's owner to turn it on
-- (an API token made it), 1 once it works. The row goes with its job.
CREATE TABLE workflow_event_hooks (
    job_id     TEXT PRIMARY KEY REFERENCES jobs (id) ON DELETE CASCADE,
    hook_id    TEXT NOT NULL UNIQUE,
    secret     TEXT NOT NULL,
    approved   BIGINT NOT NULL,
    created_at BIGINT NOT NULL
);

-- +goose Down
DROP TABLE workflow_event_hooks;
DROP INDEX job_runs_event;
ALTER TABLE job_runs DROP COLUMN event_at;
ALTER TABLE job_runs DROP COLUMN event_id;
ALTER TABLE job_runs DROP COLUMN event_source;
