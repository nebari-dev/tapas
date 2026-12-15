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

-- Open items due before $1 (a YYYY-MM-DD date) not looked at for a nudge
-- since $2, soonest due first.
-- name: ListOverdueFollowUps :many
SELECT * FROM follow_ups
WHERE state = 'open' AND due < $1 AND (nudged_at IS NULL OR nudged_at < $2)
ORDER BY due, id
LIMIT $3;

-- Takes the item for a nudge at $1, only while it is open and was not
-- looked at since $2; no row means another replica took it first.
-- name: ClaimFollowUpNudge :execrows
UPDATE follow_ups SET nudged_at = $1
WHERE id = $2 AND state = 'open' AND (nudged_at IS NULL OR nudged_at < $3);

-- name: SetFollowUpNudgePlan :exec
UPDATE follow_ups SET nudge_plan = $1 WHERE id = $2;

-- name: PruneDoneFollowUps :execrows
DELETE FROM follow_ups WHERE state = 'done' AND done_at < $1;
