-- +goose Up
-- A scheduled job's connector calls, counted per run, connector, tool and
-- how the call ended (the outcome of its connector.call audit row).
-- last_at is the newest such call, in Unix milliseconds.
CREATE TABLE job_run_tool_calls (
    run_id    TEXT NOT NULL REFERENCES job_runs (id) ON DELETE CASCADE,
    connector TEXT NOT NULL,
    tool      TEXT NOT NULL,
    outcome   TEXT NOT NULL,
    calls     BIGINT NOT NULL,
    last_at   BIGINT NOT NULL,
    PRIMARY KEY (run_id, connector, tool, outcome)
);

-- +goose Down
DROP TABLE job_run_tool_calls;
