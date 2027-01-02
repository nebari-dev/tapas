-- +goose Up
-- The event that started a run (trigger event): its source ('address': the
-- copy's signed web address), the sender's id for it and when the sender
-- says it happened. '' and NULL for every other run.
ALTER TABLE job_runs ADD COLUMN event_source TEXT NOT NULL DEFAULT '';
ALTER TABLE job_runs ADD COLUMN event_id TEXT NOT NULL DEFAULT '';
ALTER TABLE job_runs ADD COLUMN event_at BIGINT;

-- workflow_event_deliveries: the events a job took, by source and id, and
-- the run each requested. Pruning a job's runs leaves them, so the same
-- event starts no second run and the job's event limit counts runs already
-- pruned. Store.Events.Deliver drops a job's rows once they are older than
-- both store.RememberEvents and the limit's time.
CREATE TABLE workflow_event_deliveries (
    job_id     TEXT NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    source     TEXT NOT NULL,
    event_id   TEXT NOT NULL,
    run_id     TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    PRIMARY KEY (job_id, source, event_id)
);
CREATE INDEX workflow_event_deliveries_time ON workflow_event_deliveries (job_id, created_at);

-- workflow_event_hooks: the signed web address of an installed copy, one
-- per job at most. hook_id is the random path segment; secret the signing
-- secret, sealed with the gateway's key (as app_previews.hook_secret).
-- old_secret is the one before it, sealed too, which works as well until
-- old_until; '' and NULL before the first change of secret.
-- approved is 0 while the address waits for the copy's owner to turn it on
-- (an API token made it), 1 once it works. The row goes with its job.
CREATE TABLE workflow_event_hooks (
    job_id     TEXT PRIMARY KEY REFERENCES jobs (id) ON DELETE CASCADE,
    hook_id    TEXT NOT NULL UNIQUE,
    secret     TEXT NOT NULL,
    old_secret TEXT NOT NULL DEFAULT '',
    old_until  BIGINT,
    approved   BIGINT NOT NULL,
    created_at BIGINT NOT NULL
);

-- +goose Down
DROP TABLE workflow_event_hooks;
DROP TABLE workflow_event_deliveries;
ALTER TABLE job_runs DROP COLUMN event_at;
ALTER TABLE job_runs DROP COLUMN event_id;
ALTER TABLE job_runs DROP COLUMN event_source;
