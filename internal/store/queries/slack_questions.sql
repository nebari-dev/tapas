-- A card posted for a question.
-- name: PostSlackQuestion :exec
INSERT INTO slack_questions (question_id, channel, ts, held_until, tries, ended) VALUES ($1, $2, $3, 0, 0, 0)
ON CONFLICT (question_id) DO UPDATE SET channel = excluded.channel, ts = excluded.ts, held_until = 0, tries = 0;

-- The cards of questions no longer open that do not say so yet.
-- name: ListEndedSlackQuestions :many
SELECT s.question_id, s.channel, s.ts, s.tries FROM slack_questions s
JOIN workflow_questions q ON q.id = s.question_id
WHERE q.state <> 'open' AND s.ts <> '' AND s.ended = 0 AND s.held_until < $1 ORDER BY s.question_id LIMIT $2;

-- name: ClaimEndedSlackQuestion :execrows
UPDATE slack_questions SET held_until = $1, tries = tries + 1 WHERE question_id = $2 AND ended = 0 AND held_until < $3;

-- name: EndSlackQuestion :execrows
UPDATE slack_questions SET ended = 1 WHERE question_id = $1;
