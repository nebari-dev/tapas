-- To post its card: one caller only, and never where one is posted.
-- name: ClaimSlackQuestion :execrows
INSERT INTO slack_questions (question_id, channel, ts, held_until, tries, ended) VALUES ($1, '', '', $2, 1, 0)
ON CONFLICT (question_id) DO UPDATE SET held_until = excluded.held_until, tries = slack_questions.tries + 1
WHERE slack_questions.ts = '' AND slack_questions.ended = 0 AND slack_questions.held_until < $3;

-- The first card posted stays the recorded one.
-- name: PostSlackQuestion :execrows
UPDATE slack_questions SET channel = $1, ts = $2, held_until = 0, tries = 0 WHERE question_id = $3 AND ts = '';

-- Whether the question has a card, or ended without one.
-- name: HasSlackCard :one
SELECT COUNT(*) FROM slack_questions WHERE question_id = $1 AND (ts <> '' OR ended = 1);

-- The cards of questions no longer open that do not say so yet.
-- name: ListEndedSlackQuestions :many
SELECT s.question_id, s.channel, s.ts, s.tries FROM slack_questions s
JOIN workflow_questions q ON q.id = s.question_id
WHERE q.state <> 'open' AND s.ts <> '' AND s.ended = 0 AND s.held_until < $1 ORDER BY s.question_id LIMIT $2;

-- name: ClaimEndedSlackQuestion :execrows
UPDATE slack_questions SET held_until = $1, tries = tries + 1 WHERE question_id = $2 AND ended = 0 AND held_until < $3;

-- name: EndSlackQuestion :execrows
UPDATE slack_questions SET ended = 1 WHERE question_id = $1;
