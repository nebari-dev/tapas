-- A request of a run's agent to the platform model: the first adds the row,
-- the next ones add to it.
-- name: AddRunModelUsage :exec
INSERT INTO job_run_model_usage (run_id, requests, tokens_in, tokens_out, updated_at)
VALUES ($1, 1, $2, $3, $4)
ON CONFLICT (run_id)
DO UPDATE SET requests = job_run_model_usage.requests + 1,
    tokens_in = job_run_model_usage.tokens_in + excluded.tokens_in,
    tokens_out = job_run_model_usage.tokens_out + excluded.tokens_out,
    updated_at = excluded.updated_at;

-- name: GetRunModelUsage :one
SELECT * FROM job_run_model_usage WHERE run_id = $1;

-- name: ListJobRunModelUsage :many
SELECT u.* FROM job_run_model_usage u JOIN job_runs r ON r.id = u.run_id
WHERE r.job_id = $1 ORDER BY u.run_id;
