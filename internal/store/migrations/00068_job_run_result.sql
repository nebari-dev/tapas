-- +goose Up
-- result: the one line a workflow's run set for people to see as the run's
-- line ('' until it sets one); the last write wins.
ALTER TABLE job_runs ADD COLUMN result TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE job_runs DROP COLUMN result;
