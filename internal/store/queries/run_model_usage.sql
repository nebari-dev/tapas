-- A run's first model request makes its row, holding nothing yet.
-- name: EnsureRunModelUsage :exec
INSERT INTO job_run_model_usage (run_id, requests, tokens_in, tokens_out, reserved, updated_at)
VALUES ($1, 0, 0, 0, 0, $2)
ON CONFLICT (run_id) DO NOTHING;

-- A request holds amount tokens of the run's cap, only while used and
-- held tokens stay at most the cap with it.
-- name: ReserveRunModelTokens :execrows
UPDATE job_run_model_usage SET reserved = reserved + sqlc.arg(amount)
WHERE run_id = sqlc.arg(run_id) AND tokens_in + tokens_out + reserved + sqlc.arg(amount) <= sqlc.arg(max_tokens);

-- A request ends: it is counted with the tokens it used, and its hold goes.
-- name: SettleRunModelUsage :execrows
UPDATE job_run_model_usage SET requests = requests + 1,
    tokens_in = tokens_in + sqlc.arg(tokens_in),
    tokens_out = tokens_out + sqlc.arg(tokens_out),
    reserved = reserved - sqlc.arg(amount),
    updated_at = sqlc.arg(updated_at)
WHERE run_id = sqlc.arg(run_id);

-- name: GetRunModelUsage :one
SELECT * FROM job_run_model_usage WHERE run_id = $1;

-- name: ListJobRunModelUsage :many
SELECT u.* FROM job_run_model_usage u JOIN job_runs r ON r.id = u.run_id
WHERE r.job_id = $1 ORDER BY u.run_id;
