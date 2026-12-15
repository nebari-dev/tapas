-- name: InsertFollowUp :exec
INSERT INTO follow_ups (id, person, title, owner, due, meeting, meeting_id, added_by, state, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- A person's items: open ones first, soonest due first.
-- name: ListFollowUps :many
SELECT * FROM follow_ups WHERE person = $1
ORDER BY CASE WHEN state = 'open' THEN 0 ELSE 1 END, due, created_at, id;

-- name: CountOpenFollowUps :one
SELECT COUNT(*) FROM follow_ups WHERE person = $1 AND state = 'open';

-- No row means the item is not the person's, or is not there.
-- name: FinishFollowUp :execrows
UPDATE follow_ups SET state = 'done', done_at = $1
WHERE person = $2 AND id = $3 AND state = 'open';

-- name: GetFollowUp :one
SELECT * FROM follow_ups WHERE person = $1 AND id = $2;

-- No row means the item is not the person's, or is not there.
-- name: DeleteFollowUp :execrows
DELETE FROM follow_ups WHERE person = $1 AND id = $2;

-- name: DeleteFollowUpsFor :exec
DELETE FROM follow_ups WHERE person = $1;
