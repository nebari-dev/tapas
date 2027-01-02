-- name: InsertSlackEvent :execrows
INSERT INTO slack_events (event_id, taken_at, payload, held_until, holder, conversation, sender, message) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT DO NOTHING;

-- name: SweepSlackEvents :execrows
DELETE FROM slack_events WHERE taken_at < $1;

-- name: HoldSlackEvent :execrows
UPDATE slack_events SET held_until = $1 WHERE event_id = $2 AND holder = $3 AND done_at IS NULL;

-- name: AskSlackEvent :execrows
UPDATE slack_events SET asked_at = $1 WHERE event_id = $2 AND holder = $3 AND done_at IS NULL;

-- name: FinishSlackEvent :execrows
UPDATE slack_events SET done_at = $1, payload = '', progress = '', conversation = '', sender = '' WHERE event_id = $2 AND holder = $3 AND done_at IS NULL;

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

-- An event's turn, which it keeps once it has it: no message of its
-- conversation has it, or came before it and is not done, and fewer than
-- the limit of its sender's have it. Two that try at once are kept apart by
-- the index slack_events_turn.
-- name: BeginSlackEvent :execrows
UPDATE slack_events SET turn = 1 WHERE slack_events.event_id = $1 AND slack_events.holder = $2 AND slack_events.done_at IS NULL AND (slack_events.turn = 1 OR (
    NOT EXISTS (SELECT 1 FROM slack_events o WHERE o.conversation = slack_events.conversation AND o.conversation <> ''
        AND o.done_at IS NULL AND o.event_id <> slack_events.event_id
        AND (o.turn = 1 OR o.taken_at < slack_events.taken_at OR (o.taken_at = slack_events.taken_at AND o.event_id < slack_events.event_id)))
    AND (SELECT COUNT(*) FROM slack_events p WHERE p.sender = slack_events.sender AND p.sender <> '' AND p.turn = 1 AND p.done_at IS NULL) < CAST($3 AS BIGINT)));

-- name: CardSlackPlan :execrows
INSERT INTO slack_plan_cards (plan_id, event_id, carded_at) VALUES ($1, $2, $3)
ON CONFLICT (plan_id) DO UPDATE SET carded_at = excluded.carded_at WHERE slack_plan_cards.event_id = excluded.event_id;

-- name: SweepSlackPlanCards :execrows
DELETE FROM slack_plan_cards WHERE carded_at < $1;

-- name: MoveSlackEvent :execrows
UPDATE slack_events SET conversation = $1 WHERE event_id = $2 AND holder = $3 AND done_at IS NULL AND conversation <> $1;

-- name: CountWaitingSlackEvents :one
SELECT COUNT(*) FROM slack_events WHERE conversation = $1 AND turn = 0 AND done_at IS NULL;
