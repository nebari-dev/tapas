-- name: AddDelivery :exec
INSERT INTO deliveries (kind, item, person, words, link, due_at, send_at, held_until, tries, state, channel)
VALUES ($1, $2, $3, $4, $5, $6, $7, 0, 0, 'pending', '')
ON CONFLICT (item, kind) DO NOTHING;

-- The pending notices due to go, not held and not past their due date,
-- whose person has an active connection to a connector made with a Slack
-- account of a team; the oldest first.
-- name: ListDeliveriesForSlack :many
SELECT d.kind, d.item, d.person, d.words, d.link, d.due_at, d.tries, c.account_user AS address FROM deliveries d
JOIN connector_connections c ON c.subject = d.person AND c.connector_id = $1 AND c.account_team = $2
    AND c.status = $3 AND c.resource = $4 AND c.account_team <> '' AND c.account_user <> ''
WHERE d.state = 'pending' AND d.send_at <= $5 AND d.held_until < $6 AND (d.due_at IS NULL OR d.due_at > $7)
ORDER BY d.send_at, d.item LIMIT $8;

-- The same, for people with a verified email address.
-- name: ListDeliveriesForEmail :many
SELECT d.kind, d.item, d.person, d.words, d.link, d.due_at, d.tries, p.email AS address FROM deliveries d
JOIN people p ON p.name = d.person AND p.email <> ''
WHERE d.state = 'pending' AND d.send_at <= $1 AND d.held_until < $2 AND (d.due_at IS NULL OR d.due_at > $3)
ORDER BY d.send_at, d.item LIMIT $4;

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

-- name: PruneDeliveries :execrows
DELETE FROM deliveries WHERE send_at < $1;
