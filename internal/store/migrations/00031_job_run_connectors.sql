-- +goose Up
-- job_run_refusals: the connector calls Tapas refused for a run, at most 20
-- per run and attempt (the store counts before it inserts). job_run_calls:
-- how many calls of each tool a run has had forwarded, over all its
-- attempts, moved only by compare-and-set. Not audited; both go with their
-- run (Jobs.PruneRuns, Jobs.Purge).
CREATE TABLE job_run_refusals (
    id      TEXT PRIMARY KEY,
    job_id  TEXT NOT NULL,
    run_id  TEXT NOT NULL,
    attempt TEXT NOT NULL,
    at      BIGINT NOT NULL,
    reason  TEXT NOT NULL,
    tool    TEXT NOT NULL,
    message TEXT NOT NULL
);
CREATE INDEX job_run_refusals_run ON job_run_refusals (run_id, at);

CREATE TABLE job_run_calls (
    job_id TEXT NOT NULL,
    run_id TEXT NOT NULL,
    tool   TEXT NOT NULL,
    calls  BIGINT NOT NULL,
    PRIMARY KEY (run_id, tool)
);

-- +goose Down
DROP TABLE job_run_calls;
DROP INDEX job_run_refusals_run;
DROP TABLE job_run_refusals;
