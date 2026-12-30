-- name: AddSlackPost :execrows
INSERT INTO slack_posts (id, person, post, card, state, held_until, pressed_at, created_at) VALUES ($1, $2, $3, '', 0, 0, 0, $4) ON CONFLICT (id) DO NOTHING;

-- name: SweepSlackPosts :execrows
DELETE FROM slack_posts WHERE state = 0 AND created_at < $1;

-- name: ForgetSlackPost :execrows
DELETE FROM slack_posts WHERE id = $1 AND person = $2 AND state = 0;

-- name: GetSlackPost :one
SELECT * FROM slack_posts WHERE id = $1 AND person = $2;

-- name: PressSlackPost :execrows
UPDATE slack_posts SET state = 1, card = $1, pressed_at = $2, held_until = $3 WHERE id = $4 AND person = $5 AND state = 0 AND created_at >= $6;

-- name: SendSlackPost :execrows
UPDATE slack_posts SET state = 2 WHERE id = $1 AND state = 1;

-- name: ReleaseSlackPost :execrows
UPDATE slack_posts SET held_until = 0 WHERE id = $1 AND state = 1;

-- name: ReopenSlackPost :execrows
UPDATE slack_posts SET state = 0 WHERE id = $1 AND person = $2 AND state IN (1, 2);

-- name: EndSlackPost :execrows
UPDATE slack_posts SET state = 3, post = '' WHERE id = $1 AND person = $2 AND state = $3;

-- name: UnheldSlackPosts :many
SELECT * FROM slack_posts WHERE state IN (1, 2) AND held_until < $1 ORDER BY created_at, id LIMIT $2;

-- name: ClaimSlackPost :execrows
UPDATE slack_posts SET held_until = $1 WHERE id = $2 AND state = $3 AND held_until = $4;
