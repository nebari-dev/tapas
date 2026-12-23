-- name: InsertQuestion :exec
INSERT INTO workflow_questions (id, job_id, run_id, owner, person, asked_as, text, context, choices, correlation,
                                due_at, state, answer, answered_at, woke_run, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16);

-- name: GetQuestion :one
SELECT * FROM workflow_questions WHERE id = $1;

-- name: CountOpenQuestionsByJob :one
SELECT COUNT(*) FROM workflow_questions WHERE job_id = $1 AND state = 'open';

-- name: CountOpenQuestionsByJobPerson :one
SELECT COUNT(*) FROM workflow_questions WHERE job_id = $1 AND person = $2 AND state = 'open';

-- The questions waiting on a person, oldest first.
-- name: ListOpenQuestionsByPerson :many
SELECT * FROM workflow_questions WHERE person = $1 AND state = 'open' ORDER BY created_at, id LIMIT $2;

-- The questions one job asked one person, newest first.
-- name: ListQuestionThread :many
SELECT * FROM workflow_questions WHERE job_id = $1 AND person = $2 ORDER BY created_at DESC, id DESC LIMIT $3;

-- Ends an open question; a question that is no longer open is left alone.
-- name: CloseQuestion :execrows
UPDATE workflow_questions SET state = $1, answer = $2, answered_at = $3, woke_run = $4
WHERE id = $5 AND state = 'open';

-- Open questions whose due date has passed, the earliest first.
-- name: ListDueQuestions :many
SELECT * FROM workflow_questions
WHERE state = 'open' AND due_at IS NOT NULL AND due_at <= $1
ORDER BY due_at, id LIMIT $2;

-- name: WithdrawQuestionsByJob :exec
UPDATE workflow_questions SET state = 'withdrawn', answered_at = $1 WHERE job_id = $2 AND state = 'open';

-- name: GetQuestionByWokeRun :one
SELECT * FROM workflow_questions WHERE woke_run = $1 AND woke_run <> '' LIMIT 1;

-- name: CountOpenQuestionsByPerson :one
SELECT COUNT(*) FROM workflow_questions WHERE person = $1 AND state = 'open';
