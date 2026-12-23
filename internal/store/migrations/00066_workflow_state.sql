-- +goose Up
-- workflow_state: a small key-value store of each job's runs, for what one
-- run keeps for the next (a workflow's own memory). value is a JSON value as
-- text; rev counts the key's writes, from 1. The rows go with their job:
-- deleted when it is deleted (Jobs.MarkDeleted), and ON DELETE CASCADE when
-- it is purged.
CREATE TABLE workflow_state (
    job_id     TEXT NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    key        TEXT NOT NULL,
    value      TEXT NOT NULL,
    rev        BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,
    PRIMARY KEY (job_id, key)
);

-- +goose Down
DROP TABLE workflow_state;
