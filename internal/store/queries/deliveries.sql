-- name: AddDelivery :exec
INSERT INTO deliveries (kind, item, person, origin, words, link, due_at, send_at, held_until, slack_only, state, channel)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 0, $9, 'pending', '')
ON CONFLICT (item, kind) DO NOTHING;

-- The pending notices due to go, held by nobody, not waiting to be tried by
-- channel $5 again, not past their due date and whose question, if they are
-- about one, is open (whatever version of the platform ended it), for people
-- with an active connection to a connector made with a Slack account of a
-- team; the oldest first.
-- name: ListDeliveriesForSlack :many
SELECT d.kind, d.item, d.person, d.origin, d.words, d.link, d.due_at, COALESCE(t.tries, 0) AS tries, c.account_user AS address FROM deliveries d
JOIN connector_connections c ON c.subject = d.person AND c.connector_id = $1 AND c.account_team = $2
    AND c.status = $3 AND c.resource = $4 AND c.account_team <> '' AND c.account_user <> ''
LEFT JOIN delivery_tries t ON t.item = d.item AND t.kind = d.kind AND t.channel = $5
WHERE d.state = 'pending' AND d.send_at <= $6 AND d.held_until < $7 AND (t.held_until IS NULL OR t.held_until < $8)
    AND (d.due_at IS NULL OR d.due_at > $9)
    AND (d.item NOT LIKE 'question/%' OR EXISTS (SELECT 1 FROM workflow_questions q WHERE q.id = substr(d.item, 10) AND q.state = 'open'))
ORDER BY d.send_at, d.item LIMIT $10;

-- The same, for people with a verified email address whose last sign-in
-- is after $1 (a sign-in their provider revoked is at the epoch) and who did
-- not switch these mails off, but for what goes by Slack only; each person's
-- together.
-- name: ListDeliveriesForEmail :many
SELECT d.kind, d.item, d.person, d.origin, d.words, d.link, d.due_at, COALESCE(t.tries, 0) AS tries, p.email AS address FROM deliveries d
JOIN people p ON p.name = d.person AND p.email <> '' AND p.last_login_at > $1 AND p.mail_off = 0
LEFT JOIN delivery_tries t ON t.item = d.item AND t.kind = d.kind AND t.channel = $2
WHERE d.state = 'pending' AND d.slack_only = 0 AND d.send_at <= $3 AND d.held_until < $4 AND (t.held_until IS NULL OR t.held_until < $5)
    AND (d.due_at IS NULL OR d.due_at > $6)
    AND (d.item NOT LIKE 'question/%' OR EXISTS (SELECT 1 FROM workflow_questions q WHERE q.id = substr(d.item, 10) AND q.state = 'open'))
ORDER BY d.person, d.send_at, d.item LIMIT $7;

-- name: ClaimDelivery :execrows
UPDATE deliveries SET held_until = $1 WHERE item = $2 AND kind = $3 AND state = 'pending' AND held_until < $4;

-- name: TriedDelivery :exec
INSERT INTO delivery_tries (item, kind, channel, held_until, tries) VALUES ($1, $2, $3, $4, 1)
ON CONFLICT (item, kind, channel) DO UPDATE SET held_until = excluded.held_until, tries = delivery_tries.tries + 1;

-- name: SentDelivery :exec
UPDATE deliveries SET state = 'sent', channel = $1 WHERE item = $2 AND kind = $3;

-- The open questions that are in no outbox and not shown in Slack yet, whose
-- person's connection says which Slack account they have: asked before the
-- outbox, or by a version without it that serves beside this one.
-- name: ListUnqueuedQuestionsForSlack :many
SELECT q.* FROM workflow_questions q
JOIN connector_connections c ON c.subject = q.person AND c.connector_id = $1 AND c.account_team = $2
    AND c.status = $3 AND c.resource = $4 AND c.account_team <> '' AND c.account_user <> ''
WHERE q.state = 'open'
    AND NOT EXISTS (SELECT 1 FROM deliveries d WHERE d.item = 'question/' || q.id AND d.kind = 'waiting')
    AND NOT EXISTS (SELECT 1 FROM slack_questions s WHERE s.question_id = q.id AND (s.ts <> '' OR s.ended = 1))
ORDER BY q.created_at, q.id LIMIT $5;

-- What was due to go before $1, but what is about a question still open.
-- name: PruneDeliveries :execrows
DELETE FROM deliveries WHERE send_at < $1
    AND (item NOT LIKE 'question/%' OR NOT EXISTS (SELECT 1 FROM workflow_questions q WHERE q.id = substr(item, 10) AND q.state = 'open'));

-- How many notices of kind $2 about a job's runs were due to go between $3
-- and $4.
-- name: CountRunDeliveriesBetween :one
SELECT COUNT(*) FROM deliveries d JOIN job_runs r ON d.item = 'run/' || r.id
WHERE r.job_id = $1 AND d.kind = $2 AND d.send_at > $3 AND d.send_at < $4;
