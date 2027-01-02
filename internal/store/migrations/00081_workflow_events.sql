-- +goose Up
-- The event that started a run (trigger event): its source ('address': the
-- copy's signed web address), the sender's id for it, when the sender says
-- it happened and the workflow version the copy was at when it took it, the
-- only one the run may start at. '', 0 and NULL for every other run.
ALTER TABLE job_runs ADD COLUMN event_source TEXT NOT NULL DEFAULT '';
ALTER TABLE job_runs ADD COLUMN event_id TEXT NOT NULL DEFAULT '';
ALTER TABLE job_runs ADD COLUMN event_at BIGINT;
ALTER TABLE job_runs ADD COLUMN event_version BIGINT NOT NULL DEFAULT 0;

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
-- approved is 0 while the address waits for the copy's owner to turn it on
-- (an API token made it), 1 once it works. The row goes with its job.
CREATE TABLE workflow_event_hooks (
    job_id     TEXT PRIMARY KEY REFERENCES jobs (id) ON DELETE CASCADE,
    hook_id    TEXT NOT NULL UNIQUE,
    secret     TEXT NOT NULL,
    approved   BIGINT NOT NULL,
    created_at BIGINT NOT NULL
);

-- workflow_event_old_secrets: the secrets an address had before its current
-- one, sealed as it is, each working until works_until. At most
-- store.MaxOldEventSecrets work at once; the owner may end them all.
CREATE TABLE workflow_event_old_secrets (
    hook_id     TEXT NOT NULL REFERENCES workflow_event_hooks (hook_id) ON DELETE CASCADE,
    secret      TEXT NOT NULL,
    works_until BIGINT NOT NULL,
    PRIMARY KEY (hook_id, secret)
);

-- +goose Down
DROP TABLE workflow_event_old_secrets;
DROP TABLE workflow_event_hooks;
DROP TABLE workflow_event_deliveries;
ALTER TABLE job_runs DROP COLUMN event_version;
ALTER TABLE job_runs DROP COLUMN event_at;
ALTER TABLE job_runs DROP COLUMN event_id;
ALTER TABLE job_runs DROP COLUMN event_source;
