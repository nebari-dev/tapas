-- name: InsertSlackEvent :execrows
INSERT INTO slack_events (event_id, taken_at, payload, held_until, holder) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (event_id) DO NOTHING;

-- name: SweepSlackEvents :execrows
DELETE FROM slack_events WHERE taken_at < $1;

-- name: HoldSlackEvent :execrows
UPDATE slack_events SET held_until = $1 WHERE event_id = $2 AND holder = $3 AND done_at IS NULL;

-- name: AskSlackEvent :execrows
UPDATE slack_events SET asked_at = $1 WHERE event_id = $2 AND holder = $3 AND done_at IS NULL;

-- name: FinishSlackEvent :execrows
UPDATE slack_events SET done_at = $1, payload = '', progress = '' WHERE event_id = $2 AND holder = $3 AND done_at IS NULL;

-- name: UnheldSlackEvents :many
SELECT event_id, payload, held_until, holder, tries, asked_at, progress FROM slack_events
WHERE done_at IS NULL AND held_until < $1 ORDER BY taken_at LIMIT $2;

-- name: ClaimSlackEvent :execrows
UPDATE slack_events SET held_until = $1, holder = $2, tries = tries + 1
WHERE event_id = $3 AND held_until = $4 AND holder = $5 AND done_at IS NULL;

-- name: KeepSlackEvent :execrows
UPDATE slack_events SET progress = $1 WHERE event_id = $2 AND holder = $3 AND done_at IS NULL;

-- name: ReleaseSlackEvent :execrows
UPDATE slack_events SET held_until = $1, tries = tries - 1 WHERE event_id = $2 AND holder = $3 AND done_at IS NULL;
