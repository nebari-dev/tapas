-- name: InsertSlackEvent :execrows
INSERT INTO slack_events (event_id, taken_at) VALUES ($1, $2) ON CONFLICT (event_id) DO NOTHING;

-- name: SweepSlackEvents :execrows
DELETE FROM slack_events WHERE taken_at < $1;
