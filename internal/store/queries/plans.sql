-- name: InsertPlan :exec
INSERT INTO plans (id, owner, source, state, body, created_at, app_id)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: GetPlan :one
SELECT * FROM plans WHERE id = $1;

-- Moves a plan from one state to another; no row means it was not in that
-- state (another request decided it first).
-- name: TransitionPlan :execrows
UPDATE plans SET state = $1, error = $2, decided_at = $3
WHERE id = $4 AND state = $5;

-- Ends a pending plan as failed and withdrawn: nobody decided it. No row
-- means it was no longer pending.
-- name: WithdrawPlan :execrows
UPDATE plans SET state = $1, error = $2, decided_at = $3, withdrawn = TRUE
WHERE id = $4 AND state = $5;

-- Deletes plans decided before $1. A pending plan is never deleted.
-- name: DeleteDecidedPlans :execrows
DELETE FROM plans WHERE decided_at < $1;

-- Adds tokens to the person's count for the day, only while the result stays
-- within the limit; no row means the allowance is used up.
-- name: ReserveAIUsage :one
INSERT INTO ai_usage (person, day, tokens) VALUES ($1, $2, $3)
ON CONFLICT (person, day) DO UPDATE SET tokens = ai_usage.tokens + excluded.tokens
WHERE ai_usage.tokens + excluded.tokens <= sqlc.arg(max_tokens)
RETURNING tokens;

-- name: ReleaseAIUsage :exec
UPDATE ai_usage SET tokens = CASE WHEN tokens > $1 THEN tokens - $1 ELSE 0 END
WHERE person = $2 AND day = $3;

-- name: ChargeAIUsage :exec
INSERT INTO ai_usage (person, day, tokens) VALUES ($1, $2, $3)
ON CONFLICT (person, day) DO UPDATE SET tokens = ai_usage.tokens + excluded.tokens;

-- name: GetAIUsage :one
SELECT tokens FROM ai_usage WHERE person = $1 AND day = $2;

-- A person's plans still waiting for a decision, oldest first.
-- name: ListPendingPlans :many
SELECT * FROM plans WHERE owner = $1 AND state = $2
ORDER BY created_at, id;

-- A person's plans decided since $2, the newest decision first, at most $3.
-- name: ListDecidedPlans :many
SELECT * FROM plans WHERE owner = $1 AND decided_at >= $2 AND NOT withdrawn
ORDER BY decided_at DESC, id
LIMIT $3;

-- name: InsertPlanFiles :exec
INSERT INTO plan_files (plan_id, digest, files) VALUES ($1, $2, $3);

-- name: GetPlanFiles :one
SELECT digest, files FROM plan_files WHERE plan_id = $1;

-- Deletes the files of plans no longer kept.
-- name: DeleteOrphanPlanFiles :exec
DELETE FROM plan_files WHERE plan_id NOT IN (SELECT id FROM plans);
