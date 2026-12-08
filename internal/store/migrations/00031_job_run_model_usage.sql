-- +goose Up
-- A scheduled job's agent run's use of the platform model, summed per run:
-- the requests the gateway forwarded for it and the input and output tokens
-- the provider reported. updated_at is the newest request, in Unix
-- milliseconds.
CREATE TABLE job_run_model_usage (
    run_id     TEXT NOT NULL PRIMARY KEY REFERENCES job_runs (id) ON DELETE CASCADE,
    requests   BIGINT NOT NULL,
    tokens_in  BIGINT NOT NULL,
    tokens_out BIGINT NOT NULL,
    updated_at BIGINT NOT NULL
);

-- +goose Down
DROP TABLE job_run_model_usage;
