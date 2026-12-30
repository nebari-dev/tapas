-- name: AddDelivery :exec
INSERT INTO deliveries (kind, item, person, origin, words, link, due_at, send_at, held_until, tries, state, channel)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 0, 0, 'pending', '')
ON CONFLICT (item, kind) DO NOTHING;

-- The pending notices due to go, not held and not past their due date,
-- whose person has an active connection to a connector made with a Slack
-- account of a team; the oldest first.
-- name: ListDeliveriesForSlack :many
SELECT d.kind, d.item, d.person, d.origin, d.words, d.link, d.due_at, d.tries, c.account_user AS address FROM deliveries d
JOIN connector_connections c ON c.subject = d.person AND c.connector_id = $1 AND c.account_team = $2
    AND c.status = $3 AND c.resource = $4 AND c.account_team <> '' AND c.account_user <> ''
WHERE d.state = 'pending' AND d.send_at <= $5 AND d.held_until < $6 AND (d.due_at IS NULL OR d.due_at > $7)
ORDER BY d.send_at, d.item LIMIT $8;

-- The same, for people with a verified email address whose last sign-in
-- is after $1 (a sign-in their provider revoked is at the epoch).
-- name: ListDeliveriesForEmail :many
SELECT d.kind, d.item, d.person, d.origin, d.words, d.link, d.due_at, d.tries, p.email AS address FROM deliveries d
JOIN people p ON p.name = d.person AND p.email <> '' AND p.last_login_at > $1
WHERE d.state = 'pending' AND d.send_at <= $2 AND d.held_until < $3 AND (d.due_at IS NULL OR d.due_at > $4)
ORDER BY d.send_at, d.item LIMIT $5;

-- name: ClaimDelivery :execrows
UPDATE deliveries SET held_until = $1, tries = tries + 1
WHERE item = $2 AND kind = $3 AND state = 'pending' AND held_until < $4;

-- name: SentDelivery :execrows
UPDATE deliveries SET state = 'sent', channel = $1 WHERE item = $2 AND kind = $3;

-- name: EndDeliveries :exec
UPDATE deliveries SET state = 'ended' WHERE item = $1 AND state = 'pending';

-- The notices of a job's open questions, as it is deleted.
-- name: EndQuestionDeliveriesByJob :exec
UPDATE deliveries SET state = 'ended' WHERE state = 'pending'
    AND item IN (SELECT 'question/' || q.id FROM workflow_questions q WHERE q.job_id = $1 AND q.state = 'open');

-- What was due to go before $1, but a pending notice whose item still
-- waits (any kind but $2): its item ending ends it first.
-- name: PruneDeliveries :execrows
DELETE FROM deliveries WHERE send_at < $1 AND (state <> 'pending' OR kind = $2);

-- How many notices of kind $2 about a job's runs were due to go between $3
-- and $4.
-- name: CountRunDeliveriesBetween :one
SELECT COUNT(*) FROM deliveries d JOIN job_runs r ON d.item = 'run/' || r.id
WHERE r.job_id = $1 AND d.kind = $2 AND d.send_at > $3 AND d.send_at < $4;
