-- name: AddDelivery :exec
INSERT INTO deliveries (kind, item, person, origin, words, link, due_at, send_at, held_until, slack_only, state, channel, job_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 0, $9, 'pending', '', $10)
ON CONFLICT (item, kind) DO NOTHING;

-- The pending notices due to go, held by nobody, not waiting to be tried by
-- channel $5 again, not past their due date and whose question, if they are
-- about one, is open (whatever version of the platform ended it); one about
-- a run only when it was due after $10 and its person did not switch those
-- off in Slack. For people with an active connection to a connector made with
-- a Slack account of a team; what is about a question first, as it waits for
-- an answer, then the oldest.
-- name: ListDeliveriesForSlack :many
SELECT d.kind, d.item, d.person, d.origin, d.words, d.link, d.due_at, COALESCE(t.tries, 0) AS tries, c.account_user AS address FROM deliveries d
JOIN connector_connections c ON c.subject = d.person AND c.connector_id = $1 AND c.account_team = $2
    AND c.status = $3 AND c.resource = $4 AND c.account_team <> '' AND c.account_user <> ''
LEFT JOIN delivery_tries t ON t.item = d.item AND t.kind = d.kind AND t.channel = $5
WHERE d.state = 'pending' AND d.send_at <= $6 AND d.held_until < $7 AND (t.held_until IS NULL OR t.held_until < $8)
    AND (d.due_at IS NULL OR d.due_at > $9)
    AND ((d.item NOT LIKE 'question/%' AND d.send_at > $10
        AND NOT EXISTS (SELECT 1 FROM people p WHERE p.name = d.person AND p.slack_runs_off = 1)) OR EXISTS (SELECT 1 FROM workflow_questions q WHERE q.id = substr(d.item, 10) AND q.state = 'open'))
ORDER BY CASE WHEN d.item LIKE 'question/%' THEN 0 ELSE 1 END, d.send_at, d.item LIMIT $11;

-- The same, for people with a verified email address whose last sign-in
-- is after $1 (a sign-in their provider revoked is at the epoch) and who did
-- not switch these mails off, but for what goes by Slack only; each person's
-- questions together.
-- name: ListDeliveriesForEmail :many
SELECT d.kind, d.item, d.person, d.origin, d.words, d.link, d.due_at, COALESCE(t.tries, 0) AS tries, p.email AS address FROM deliveries d
JOIN people p ON p.name = d.person AND p.email <> '' AND p.last_login_at > $1 AND p.mail_off = 0
LEFT JOIN delivery_tries t ON t.item = d.item AND t.kind = d.kind AND t.channel = $2
WHERE d.state = 'pending' AND d.slack_only = 0 AND d.send_at <= $3 AND d.held_until < $4 AND (t.held_until IS NULL OR t.held_until < $5)
    AND (d.due_at IS NULL OR d.due_at > $6)
    AND ((d.item NOT LIKE 'question/%' AND d.send_at > $7) OR EXISTS (SELECT 1 FROM workflow_questions q WHERE q.id = substr(d.item, 10) AND q.state = 'open'))
ORDER BY CASE WHEN d.item LIKE 'question/%' THEN 0 ELSE 1 END, d.person, d.send_at, d.item LIMIT $8;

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

-- Takes back a notice that no channel has sent or is sending at $3.
-- name: CancelDelivery :execrows
DELETE FROM deliveries WHERE item = $1 AND kind = $2 AND state = 'pending' AND held_until < $3;

-- The notices about a deleted job's runs that no channel delivered.
-- name: DeleteRunDeliveriesByJob :exec
DELETE FROM deliveries WHERE job_id = $1 AND state = 'pending' AND item LIKE 'run/%';

-- What a job's owner was told of its runs; the row is the caller's until its
-- transaction ends.
-- name: LockJobNotices :one
INSERT INTO job_notices (job_id, failing, told_item, told_runs, missed) VALUES ($1, 0, '', 0, 0)
ON CONFLICT (job_id) DO UPDATE SET job_id = excluded.job_id
RETURNING *;

-- name: SetJobNotices :exec
UPDATE job_notices SET failing = $1, told_at = $2, told_item = $3, told_runs = $4, missed = $5, succeeded_at = $6 WHERE job_id = $7;
