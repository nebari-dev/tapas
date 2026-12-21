-- +goose Up
-- job_run_call_log: each connector call a run made, allowed or refused, at
-- most 200 per run (the store counts before it inserts), for the run's
-- activity. asked is a JSON list of {name, value}: a short summary of the
-- call's arguments, never a body or a credential. Not audited (the call's
-- connector.call row is the record); it goes with its run (Jobs.PruneRuns,
-- Jobs.Purge).
CREATE TABLE job_run_call_log (
    id      TEXT PRIMARY KEY,
    job_id  TEXT NOT NULL,
    run_id  TEXT NOT NULL,
    attempt TEXT NOT NULL,
    at      BIGINT NOT NULL,
    tool    TEXT NOT NULL,
    outcome TEXT NOT NULL,
    allowed BOOLEAN NOT NULL,
    message TEXT NOT NULL,
    asked   TEXT NOT NULL
);
CREATE INDEX job_run_call_log_run ON job_run_call_log (run_id, at);

-- +goose Down
DROP INDEX job_run_call_log_run;
DROP TABLE job_run_call_log;
